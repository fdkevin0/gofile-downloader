package gofile

import (
	"fmt"
	"io"
	"os"
	"time"
)

const (
	DefaultMaxConcurrent = 5
	DefaultMaxRetries    = 5
	DefaultTimeoutSec    = 15.0
	DefaultChunkSize     = 2097152
	apiBaseURL           = "https://api.gofile.io"
	contentQuery         = "wt=4fd6sg89d7s6&cache=true&sortField=createTime&sortDirection=1"
)

type Config struct {
	DownloadDir   string
	UserAgent     string
	Interactive   bool
	MaxConcurrent int
	MaxRetries    int
	Timeout       time.Duration
	ChunkSize     int64
	Token         string
	Stdout        io.Writer
	Stderr        io.Writer
	Stdin         io.Reader
}

func applyDefaults(cfg Config) Config {
	if cfg.MaxConcurrent < 1 {
		cfg.MaxConcurrent = DefaultMaxConcurrent
	}
	if cfg.MaxRetries < 1 {
		cfg.MaxRetries = DefaultMaxRetries
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = time.Duration(DefaultTimeoutSec * float64(time.Second))
	}
	if cfg.ChunkSize < 1024 {
		cfg.ChunkSize = DefaultChunkSize
	}
	if cfg.Stdout == nil {
		cfg.Stdout = os.Stdout
	}
	if cfg.Stderr == nil {
		cfg.Stderr = os.Stderr
	}
	if cfg.Stdin == nil {
		cfg.Stdin = os.Stdin
	}
	return cfg
}

func validateConfig(cfg Config) error {
	if cfg.DownloadDir == "" {
		return fmt.Errorf("download directory is required")
	}
	info, err := os.Stat(cfg.DownloadDir)
	if err != nil {
		return fmt.Errorf("download directory %q not accessible: %w", cfg.DownloadDir, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("download directory %q is not a directory", cfg.DownloadDir)
	}
	return nil
}
