package gofile

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Manager struct {
	sess     *session
	cfg      *Config
	outputMu sync.Mutex
	stdout   io.Writer
	stderr   io.Writer
	stdin    io.Reader
}

type session struct {
	client *http.Client
	cfg    *Config
}

type downloadFile struct {
	Path     string
	Filename string
	Link     string
}

type contentResponse struct {
	Status string          `json:"status"`
	Data   json.RawMessage `json:"data"`
}

type contentData struct {
	Type           string                     `json:"type"`
	Name           string                     `json:"name"`
	ID             string                     `json:"id"`
	Link           string                     `json:"link"`
	PasswordStatus string                     `json:"passwordStatus"`
	Children       map[string]contentChild    `json:"children"`
	ChildOrder     []string                   `json:"childOrder"`
	OtherChildren  map[string]json.RawMessage `json:"-"`
}

type contentChild struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
	Link string `json:"link"`
}

type accountResponse struct {
	Status string `json:"status"`
	Data   struct {
		Token string `json:"token"`
	} `json:"data"`
}

func NewManager(cfg Config) (*Manager, error) {
	cfg = applyDefaults(cfg)
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}

	return &Manager{
		sess:   newSession(&cfg),
		cfg:    &cfg,
		stdout: cfg.Stdout,
		stderr: cfg.Stderr,
		stdin:  cfg.Stdin,
	}, nil
}

func newSession(cfg *Config) *session {
	return &session{
		client: &http.Client{
			Timeout: cfg.Timeout,
		},
		cfg: cfg,
	}
}

// Run executes the download flow for a single URL or a list from a text file.
func (m *Manager) Run(ctx context.Context, urlOrFile, password string) error {
	if err := m.ensureToken(ctx); err != nil {
		return fmt.Errorf("failed to set account token: %w", err)
	}

	info, err := os.Stat(urlOrFile)
	if err == nil && !info.IsDir() {
		return m.processFile(ctx, urlOrFile, password)
	}

	return m.processSingle(ctx, urlOrFile, password, true)
}

func (m *Manager) processFile(ctx context.Context, path, password string) error {
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open %s: %w", path, err)
	}
	defer file.Close()

	type entry struct {
		url      string
		password string
	}

	scanner := bufio.NewScanner(file)
	entries := make([]entry, 0)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		parts := strings.Fields(line)
		link := parts[0]
		pw := password
		if password == "" && len(parts) > 1 {
			pw = parts[1]
		}
		entries = append(entries, entry{url: link, password: pw})
	}

	if err := scanner.Err(); err != nil {
		return fmt.Errorf("failed to read %s: %w", path, err)
	}

	limit := m.cfg.MaxConcurrent
	if limit > 10 {
		limit = 10
	}
	if limit < 1 {
		limit = 1
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	sem := make(chan struct{}, limit)
	var wg sync.WaitGroup
	errCh := make(chan error, 1)

	for _, e := range entries {
		entry := e
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case <-ctx.Done():
				return
			case sem <- struct{}{}:
			}
			defer func() { <-sem }()

			if err := m.processSingle(ctx, entry.url, entry.password, false); err != nil {
				select {
				case errCh <- err:
				default:
				}
				cancel()
			}
		}()
	}

	wg.Wait()

	select {
	case err := <-errCh:
		return err
	default:
		return nil
	}
}

func (m *Manager) processSingle(ctx context.Context, url, password string, allowInteractive bool) error {
	contentID, err := extractContentID(url)
	if err != nil {
		return err
	}

	passwordHash := ""
	if password != "" {
		hash := sha256.Sum256([]byte(password))
		passwordHash = fmt.Sprintf("%x", hash)
	}

	contentDir := filepath.Join(m.cfg.DownloadDir, contentID)
	builder := treeBuilder{sess: m.sess}

	files, err := builder.build(ctx, contentDir, contentID, passwordHash)
	if err != nil {
		removeIfEmpty(contentDir)
		return err
	}

	if len(files) == 0 {
		removeIfEmpty(contentDir)
		return nil
	}

	if allowInteractive && m.cfg.Interactive {
		selected, err := m.promptSelection(files)
		if err != nil {
			removeIfEmpty(contentDir)
			return err
		}
		files = selected
	}

	if len(files) == 0 {
		removeIfEmpty(contentDir)
		return nil
	}

	return m.downloadFiles(ctx, files)
}

func extractContentID(url string) (string, error) {
	parts := strings.Split(strings.TrimRight(url, "/"), "/")
	if len(parts) < 2 || parts[len(parts)-2] != "d" {
		return "", fmt.Errorf("url %q does not look like a gofile link", url)
	}

	contentID := parts[len(parts)-1]
	if contentID == "" {
		return "", fmt.Errorf("url %q does not contain a content id", url)
	}
	return contentID, nil
}

type treeBuilder struct {
	sess *session
}

func (tb treeBuilder) build(ctx context.Context, parentDir, contentID, passwordHash string) ([]downloadFile, error) {
	pathing := make(map[string]int)
	return tb.walk(ctx, parentDir, contentID, passwordHash, pathing)
}

func (tb treeBuilder) walk(
	ctx context.Context,
	parentDir string,
	contentID string,
	passwordHash string,
	pathing map[string]int,
) ([]downloadFile, error) {
	url := fmt.Sprintf("%s/contents/%s?%s", apiBaseURL, contentID, contentQuery)
	if passwordHash != "" {
		url = fmt.Sprintf("%s&password=%s", url, passwordHash)
	}

	var resp contentResponse
	if err := tb.sess.getJSON(ctx, url, &resp); err != nil {
		return nil, fmt.Errorf("failed to fetch %s: %w", url, err)
	}

	if strings.ToLower(resp.Status) != "ok" {
		return nil, fmt.Errorf("unexpected status from gofile api: %s", resp.Status)
	}

	var data contentData
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		return nil, fmt.Errorf("failed to parse content response: %w", err)
	}

	if data.PasswordStatus != "" && data.PasswordStatus != "passwordOk" {
		return nil, errors.New("password protected link; provide the password")
	}

	if data.Children == nil {
		data.Children = map[string]contentChild{}
	}

	switch data.Type {
	case "folder":
		folderPath := resolveCollision(pathing, parentDir, data.Name, true)

		if filepath.Base(parentDir) == contentID {
			folderPath = parentDir
		}

		if err := os.MkdirAll(folderPath, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create directory %s: %w", folderPath, err)
		}

		files := make([]downloadFile, 0)

		for _, child := range data.Children {
			if child.Type == "folder" {
				childFiles, err := tb.walk(ctx, folderPath, child.ID, passwordHash, pathing)
				if err != nil {
					return nil, err
				}
				files = append(files, childFiles...)
				continue
			}

			filePath := resolveCollision(pathing, folderPath, child.Name, false)
			files = append(files, downloadFile{
				Path:     filepath.Dir(filePath),
				Filename: filepath.Base(filePath),
				Link:     child.Link,
			})
		}

		return files, nil

	default:
		filePath := resolveCollision(pathing, parentDir, data.Name, false)
		if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create directory for %s: %w", filePath, err)
		}

		return []downloadFile{{
			Path:     filepath.Dir(filePath),
			Filename: filepath.Base(filePath),
			Link:     data.Link,
		}}, nil
	}
}

func resolveCollision(pathing map[string]int, parentDir, childName string, isDir bool) string {
	filePath := filepath.Join(parentDir, childName)
	pathing[filePath]++

	count := pathing[filePath] - 1
	if count <= 0 {
		return filePath
	}

	if isDir {
		return fmt.Sprintf("%s(%d)", filePath, count)
	}

	ext := filepath.Ext(filePath)
	root := strings.TrimSuffix(filePath, ext)
	return fmt.Sprintf("%s(%d)%s", root, count, ext)
}

func (m *Manager) downloadFiles(ctx context.Context, files []downloadFile) error {
	if len(files) == 0 {
		return nil
	}

	jobs := make(chan downloadFile)
	errCh := make(chan error, 1)
	var wg sync.WaitGroup

	workerCount := m.cfg.MaxConcurrent
	if workerCount < 1 {
		workerCount = 1
	}

	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for file := range jobs {
				if err := m.downloadFile(ctx, file); err != nil {
					select {
					case errCh <- err:
					default:
					}
					return
				}
			}
		}()
	}

	go func() {
		for _, f := range files {
			select {
			case <-ctx.Done():
				close(jobs)
				return
			case jobs <- f:
			}
		}
		close(jobs)
	}()

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case err := <-errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}

	return nil
}

func (m *Manager) downloadFile(ctx context.Context, file downloadFile) error {
	destPath := filepath.Join(file.Path, file.Filename)
	if info, err := os.Stat(destPath); err == nil && info.Size() > 0 {
		m.println(fmt.Sprintf("%s already exists, skipping.", destPath))
		return nil
	}

	if err := os.MkdirAll(file.Path, 0o755); err != nil {
		return fmt.Errorf("failed to create directory for %s: %w", destPath, err)
	}

	tmpPath := destPath + ".part"
	partSize := int64(0)
	if info, err := os.Stat(tmpPath); err == nil {
		partSize = info.Size()
	}

	headers := map[string]string{}
	if partSize > 0 {
		headers["Range"] = fmt.Sprintf("bytes=%d-", partSize)
	}

	var lastErr error
	for attempt := 0; attempt < m.cfg.MaxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		resp, err := m.sess.do(ctx, http.MethodGet, file.Link, headers, nil)
		if err != nil {
			lastErr = err
			continue
		}

		if !validDownloadStatus(resp.StatusCode, partSize) {
			resp.Body.Close()
			lastErr = fmt.Errorf("unexpected status code %d for %s", resp.StatusCode, file.Link)
			time.Sleep(300 * time.Millisecond)
			continue
		}

		expectedSize, err := extractExpectedSize(resp, partSize)
		if err != nil {
			resp.Body.Close()
			lastErr = err
			time.Sleep(300 * time.Millisecond)
			continue
		}

		if err := m.writeFile(ctx, resp.Body, tmpPath, partSize, expectedSize, file.Filename); err != nil {
			resp.Body.Close()
			lastErr = err
			time.Sleep(300 * time.Millisecond)
			continue
		}
		resp.Body.Close()

		finalInfo, err := os.Stat(tmpPath)
		if err != nil {
			return err
		}
		if expectedSize > 0 && finalInfo.Size() != expectedSize {
			lastErr = fmt.Errorf("size mismatch for %s (have %d, want %d)", tmpPath, finalInfo.Size(), expectedSize)
			continue
		}

		if err := os.Rename(tmpPath, destPath); err != nil {
			return fmt.Errorf("failed to finalize %s: %w", destPath, err)
		}

		m.println(fmt.Sprintf("Downloaded %s (%d bytes).", destPath, finalInfo.Size()))
		return nil
	}

	if lastErr != nil {
		return lastErr
	}
	return errors.New("failed to download file for unknown reason")
}

func (m *Manager) writeFile(
	ctx context.Context,
	body io.Reader,
	tmpPath string,
	offset int64,
	expected int64,
	name string,
) error {
	flags := os.O_CREATE | os.O_WRONLY
	if offset > 0 {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}

	file, err := os.OpenFile(tmpPath, flags, 0o644)
	if err != nil {
		return err
	}
	defer file.Close()

	buf := make([]byte, m.cfg.ChunkSize)
	var written int64 = offset
	start := time.Now()
	lastReport := time.Now()

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		n, err := body.Read(buf)
		if n > 0 {
			if _, writeErr := file.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			written += int64(n)
		}

		now := time.Now()
		if now.Sub(lastReport) >= time.Second || err == io.EOF {
			m.reportProgress(name, written, expected, start, err == io.EOF)
			lastReport = now
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return err
		}
	}

	return nil
}

func (m *Manager) reportProgress(name string, written, expected int64, start time.Time, done bool) {
	if expected <= 0 {
		m.println(fmt.Sprintf("Downloading %s: %d bytes...", name, written))
		return
	}

	percent := float64(written) / float64(expected) * 100
	rate := float64(written) / time.Since(start).Seconds()
	humanRate, unit := humanizeRate(rate)

	msg := fmt.Sprintf("Downloading %s: %d of %d (%.1f%%) %.1f%s",
		name, written, expected, percent, humanRate, unit)
	if done {
		msg += " Done."
	}
	m.println(msg)
}

func humanizeRate(rate float64) (float64, string) {
	unit := "B/s"
	if rate < 1024 {
		return rate, unit
	}
	rate /= 1024
	unit = "KB/s"
	if rate < 1024 {
		return rate, unit
	}
	rate /= 1024
	unit = "MB/s"
	if rate < 1024 {
		return rate, unit
	}
	rate /= 1024
	unit = "GB/s"
	return rate, unit
}

func validDownloadStatus(code int, partSize int64) bool {
	if partSize == 0 {
		return code == http.StatusOK || code == http.StatusPartialContent
	}
	return code == http.StatusPartialContent
}

func extractExpectedSize(resp *http.Response, partSize int64) (int64, error) {
	if partSize == 0 {
		if cl := resp.Header.Get("Content-Length"); cl != "" {
			val, err := strconv.ParseInt(cl, 10, 64)
			if err != nil {
				return 0, fmt.Errorf("invalid Content-Length: %s", cl)
			}
			return val, nil
		}
	}

	if cr := resp.Header.Get("Content-Range"); cr != "" {
		parts := strings.Split(cr, "/")
		if len(parts) == 2 {
			val, err := strconv.ParseInt(parts[1], 10, 64)
			if err != nil {
				return 0, fmt.Errorf("invalid Content-Range: %s", cr)
			}
			return val, nil
		}
	}

	return 0, errors.New("missing size information in response")
}

func (m *Manager) promptSelection(files []downloadFile) ([]downloadFile, error) {
	reader := bufio.NewReader(m.stdin)
	maxLeft := 0
	for i := range files {
		prefix := fmt.Sprintf("[%d] -> ", i)
		if len(prefix) > maxLeft {
			maxLeft = len(prefix)
		}
	}

	for i, f := range files {
		line := fmt.Sprintf("%s%s", strings.Repeat(" ", maxLeft-len(fmt.Sprintf("[%d] -> ", i)))+fmt.Sprintf("[%d] -> ", i),
			filepath.Join(f.Path, f.Filename))
		m.println(line)
	}

	m.print("Files to download (ex: 1 3 7) | leave empty to download all\n:: ")
	input, err := reader.ReadString('\n')
	if err != nil {
		return nil, err
	}

	tokens := strings.Fields(input)
	if len(tokens) == 0 {
		return files, nil
	}

	indices := make(map[int]struct{})
	for _, tok := range tokens {
		idx, err := strconv.Atoi(tok)
		if err != nil || idx < 0 || idx >= len(files) {
			continue
		}
		indices[idx] = struct{}{}
	}

	if len(indices) == 0 {
		return nil, nil
	}

	selected := make([]downloadFile, 0, len(indices))
	for idx := range indices {
		selected = append(selected, files[idx])
	}
	return selected, nil
}

func (m *Manager) ensureToken(ctx context.Context) error {
	if m.cfg.Token != "" {
		return nil
	}

	var lastErr error
	for attempt := 0; attempt < m.cfg.MaxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		resp, err := m.sess.do(ctx, http.MethodPost, fmt.Sprintf("%s/accounts", apiBaseURL), nil, nil)
		if err != nil {
			lastErr = err
			continue
		}

		var acc accountResponse
		if err := json.NewDecoder(resp.Body).Decode(&acc); err != nil {
			resp.Body.Close()
			lastErr = err
			time.Sleep(200 * time.Millisecond)
			log.Println(err)
			continue
		}
		resp.Body.Close()

		if strings.ToLower(acc.Status) != "ok" || acc.Data.Token == "" {
			lastErr = errors.New("account creation failed")
			time.Sleep(200 * time.Millisecond)
			continue
		}

		m.cfg.Token = acc.Data.Token
		return nil
	}

	if lastErr != nil {
		return lastErr
	}
	return errors.New("account creation failed")
}

func (s *session) do(ctx context.Context, method, url string, headers map[string]string, body io.Reader) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("Accept-Encoding", "gzip")
	req.Header.Set("User-Agent", s.cfg.UserAgent)
	req.Header.Set("Connection", "keep-alive")
	req.Header.Set("Accept", "*/*")

	if s.cfg.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.Token)
		req.Header.Set("Cookie", "accountToken="+s.cfg.Token)
	}

	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := s.client.Do(req)
	if err != nil {
		log.Println(err)
	}

	if resp.Header.Get("Content-Encoding") == "gzip" {
		gz, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, err
		}
		resp.Body = gz
	}

	return resp, nil
}

func (s *session) getJSON(ctx context.Context, url string, target any) error {
	var lastErr error
	for attempt := 0; attempt < s.cfg.MaxRetries; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		resp, err := s.do(ctx, http.MethodGet, url, nil, nil)
		if err != nil {
			lastErr = err
			continue
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = fmt.Errorf("unexpected status code %d", resp.StatusCode)
			time.Sleep(200 * time.Millisecond)
			continue
		}

		if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
			resp.Body.Close()
			lastErr = err
			time.Sleep(200 * time.Millisecond)
			continue
		}
		resp.Body.Close()
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("request failed")
}

func (m *Manager) println(msg string) {
	m.outputMu.Lock()
	defer m.outputMu.Unlock()
	fmt.Fprintln(m.stdout, msg)
}

func (m *Manager) print(msg string) {
	m.outputMu.Lock()
	defer m.outputMu.Unlock()
	fmt.Fprint(m.stdout, msg)
}

func (m *Manager) printlnErr(msg string) {
	m.outputMu.Lock()
	defer m.outputMu.Unlock()
	fmt.Fprintln(m.stderr, msg)
}

func removeIfEmpty(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	if len(entries) == 0 {
		_ = os.Remove(dir)
	}
}
