package mcpserver

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultMaxOutputBytes = 18000
	MinConfigOutputBytes  = 4000
	MaxConfigOutputBytes  = 45000

	cacheDirName = "deepseek-search-mcp"
)

// Config holds runtime settings loaded from environment variables.
type Config struct {
	// MaxOutputBytes is the byte budget for one tool response.
	MaxOutputBytes int
	// FetchDeadline bounds one deepseek_fetch call, including retries.
	FetchDeadline time.Duration
	// CacheTTL is how long fetched documents stay cached.
	CacheTTL time.Duration
	// CacheDir is where saved documents are written.
	CacheDir string
	// SavedTTL is how long saved documents are kept on disk.
	SavedTTL time.Duration
	// SummaryModel is the chat model used for LLM summaries.
	SummaryModel string
	// SummaryMaxInputBytes caps the input sent to the summary model.
	SummaryMaxInputBytes int
}

// DefaultConfig returns the built-in defaults.
func DefaultConfig() Config {
	return Config{
		MaxOutputBytes:       DefaultMaxOutputBytes,
		FetchDeadline:        150 * time.Second,
		CacheTTL:             1800 * time.Second,
		CacheDir:             defaultCacheDir(),
		SavedTTL:             24 * time.Hour,
		SummaryModel:         "deepseek-flash",
		SummaryMaxInputBytes: 400000,
	}
}

// LoadConfig reads settings through getenv, logging and defaulting invalid values.
func LoadConfig(getenv func(string) string, logger *log.Logger) (Config, error) {
	if logger == nil {
		logger = log.Default()
	}

	def := DefaultConfig()
	cfg := def

	cfg.MaxOutputBytes = positiveInt(logger, getenv, "DEEPSEEK_MAX_OUTPUT_BYTES", def.MaxOutputBytes)
	switch {
	case cfg.MaxOutputBytes < MinConfigOutputBytes:
		logger.Printf("clamping DEEPSEEK_MAX_OUTPUT_BYTES=%d to the minimum %d", cfg.MaxOutputBytes, MinConfigOutputBytes)
		cfg.MaxOutputBytes = MinConfigOutputBytes
	case cfg.MaxOutputBytes > MaxConfigOutputBytes:
		logger.Printf("clamping DEEPSEEK_MAX_OUTPUT_BYTES=%d to the maximum %d", cfg.MaxOutputBytes, MaxConfigOutputBytes)
		cfg.MaxOutputBytes = MaxConfigOutputBytes
	}

	cfg.FetchDeadline = time.Duration(positiveInt(logger, getenv, "DEEPSEEK_FETCH_DEADLINE_SECONDS", int(def.FetchDeadline/time.Second))) * time.Second
	cfg.CacheTTL = time.Duration(positiveInt(logger, getenv, "DEEPSEEK_CACHE_TTL_SECONDS", int(def.CacheTTL/time.Second))) * time.Second
	cfg.SavedTTL = time.Duration(positiveInt(logger, getenv, "DEEPSEEK_SAVED_TTL_HOURS", int(def.SavedTTL/time.Hour))) * time.Hour

	if model := strings.TrimSpace(getenv("DEEPSEEK_SUMMARY_MODEL")); model != "" {
		cfg.SummaryModel = model
	}
	cfg.SummaryMaxInputBytes = positiveInt(logger, getenv, "DEEPSEEK_SUMMARY_MAX_INPUT_BYTES", def.SummaryMaxInputBytes)

	if dir := strings.TrimSpace(getenv("DEEPSEEK_CACHE_DIR")); dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return Config{}, fmt.Errorf("resolve DEEPSEEK_CACHE_DIR: %w", err)
		}
		cfg.CacheDir = abs
	} else if cfg.CacheDir == "" {
		_, err := os.UserCacheDir()
		if err == nil {
			err = fmt.Errorf("user cache directory is empty")
		}
		return Config{}, fmt.Errorf("resolve user cache directory: %w", err)
	}

	return cfg, nil
}

func defaultCacheDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, cacheDirName)
}

func positiveInt(logger *log.Logger, getenv func(string) string, key string, fallback int) int {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		logger.Printf("ignoring invalid %s=%q; using %d", key, raw, fallback)
		return fallback
	}
	return v
}
