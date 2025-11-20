package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/fdkevin0/gofile-downloader"
)

func main() {
	cfg, err := configFromEnv()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		os.Exit(1)
	}

	if len(os.Args) < 2 {
		printUsage()
		return
	}

	urlOrFile := os.Args[1]
	var password string
	if len(os.Args) > 2 {
		password = os.Args[2]
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	manager, err := gofile.NewManager(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init failed: %v\n", err)
		os.Exit(1)
	}

	if err := manager.Run(ctx, urlOrFile, password); err != nil {
		fmt.Fprintf(os.Stderr, "%s\n", err)
		os.Exit(1)
	}
}

func configFromEnv() (gofile.Config, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return gofile.Config{}, err
	}

	cfg := gofile.Config{
		DownloadDir:   getenvOrDefault("GF_DOWNLOAD_DIR", cwd),
		UserAgent:     getenvOrDefault("GF_USERAGENT", "Mozilla/5.0"),
		Interactive:   os.Getenv("GF_INTERACTIVE") == "1",
		MaxConcurrent: envInt("GF_MAX_CONCURRENT_DOWNLOADS", gofile.DefaultMaxConcurrent),
		MaxRetries:    envInt("GF_MAX_RETRIES", gofile.DefaultMaxRetries),
		Timeout:       time.Duration(envFloat("GF_TIMEOUT", gofile.DefaultTimeoutSec) * float64(time.Second)),
		ChunkSize:     envInt64("GF_CHUNK_SIZE", gofile.DefaultChunkSize),
		Token:         os.Getenv("GF_TOKEN"),
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
		Stdin:         os.Stdin,
	}

	cfg.DownloadDir, err = filepath.Abs(cfg.DownloadDir)
	if err != nil {
		return gofile.Config{}, err
	}

	return cfg, nil
}

func getenvOrDefault(key, def string) string {
	val := os.Getenv(key)
	if val == "" {
		return def
	}
	return val
}

func envInt(key string, def int) int {
	val := os.Getenv(key)
	if val == "" {
		return def
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return def
	}
	return parsed
}

func envInt64(key string, def int64) int64 {
	val := os.Getenv(key)
	if val == "" {
		return def
	}
	parsed, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return def
	}
	return parsed
}

func envFloat(key string, def float64) float64 {
	val := os.Getenv(key)
	if val == "" {
		return def
	}
	parsed, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return def
	}
	return parsed
}

func printUsage() {
	fmt.Println("Usage:")
	fmt.Println("  go run ./cmd/gofile-downloader https://gofile.io/d/contentid")
	fmt.Println("  go run ./cmd/gofile-downloader https://gofile.io/d/contentid password")
	fmt.Println("  go run ./cmd/gofile-downloader my-urls.txt [password]")
}
