package mcpserver

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLoadConfig(t *testing.T) {
	t.Run("environment overrides", func(t *testing.T) {
		cacheDir := t.TempDir()
		vals := map[string]string{
			"DEEPSEEK_MAX_OUTPUT_BYTES":        "45000",
			"DEEPSEEK_FETCH_DEADLINE_SECONDS":  "90",
			"DEEPSEEK_CACHE_TTL_SECONDS":       "600",
			"DEEPSEEK_CACHE_DIR":               cacheDir,
			"DEEPSEEK_SAVED_TTL_HOURS":         "2",
			"DEEPSEEK_SUMMARY_MODEL":           "deepseek-v4-pro",
			"DEEPSEEK_SUMMARY_MAX_INPUT_BYTES": "1000",
		}

		cfg, err := LoadConfig(func(k string) string { return vals[k] }, discardLogger())
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.MaxOutputBytes != 45000 {
			t.Errorf("MaxOutputBytes = %d, want 45000", cfg.MaxOutputBytes)
		}
		if cfg.FetchDeadline != 90*time.Second {
			t.Errorf("FetchDeadline = %s, want 90s", cfg.FetchDeadline)
		}
		if cfg.CacheTTL != 600*time.Second {
			t.Errorf("CacheTTL = %s, want 600s", cfg.CacheTTL)
		}
		if cfg.CacheDir != cacheDir {
			t.Errorf("CacheDir = %q, want %q", cfg.CacheDir, cacheDir)
		}
		if cfg.SavedTTL != 2*time.Hour {
			t.Errorf("SavedTTL = %s, want 2h", cfg.SavedTTL)
		}
		if cfg.SummaryModel != "deepseek-v4-pro" {
			t.Errorf("SummaryModel = %q, want deepseek-v4-pro", cfg.SummaryModel)
		}
		if cfg.SummaryMaxInputBytes != 1000 {
			t.Errorf("SummaryMaxInputBytes = %d, want 1000", cfg.SummaryMaxInputBytes)
		}
	})

	t.Run("defaults", func(t *testing.T) {
		cfg, err := LoadConfig(func(string) string { return "" }, discardLogger())
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.MaxOutputBytes != 18000 {
			t.Errorf("MaxOutputBytes = %d, want 18000", cfg.MaxOutputBytes)
		}
		if cfg.FetchDeadline != 150*time.Second {
			t.Errorf("FetchDeadline = %s, want 150s", cfg.FetchDeadline)
		}
		if cfg.CacheTTL != 1800*time.Second {
			t.Errorf("CacheTTL = %s, want 1800s", cfg.CacheTTL)
		}
		if cfg.SavedTTL != 24*time.Hour {
			t.Errorf("SavedTTL = %s, want 24h", cfg.SavedTTL)
		}
		if cfg.SummaryModel != "deepseek-flash" {
			t.Errorf("SummaryModel = %q, want deepseek-flash", cfg.SummaryModel)
		}
		if cfg.SummaryMaxInputBytes != 400000 {
			t.Errorf("SummaryMaxInputBytes = %d, want 400000", cfg.SummaryMaxInputBytes)
		}
		if base := filepath.Base(cfg.CacheDir); base != "deepseek-search-mcp" {
			t.Errorf("CacheDir = %q, want base name deepseek-search-mcp", cfg.CacheDir)
		}
	})

	t.Run("invalid and out-of-range values fall back", func(t *testing.T) {
		bad := map[string]string{
			"DEEPSEEK_MAX_OUTPUT_BYTES":  "999999",
			"DEEPSEEK_CACHE_TTL_SECONDS": "soon",
		}
		cfg, err := LoadConfig(func(k string) string { return bad[k] }, discardLogger())
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.MaxOutputBytes != 45000 {
			t.Errorf("MaxOutputBytes = %d, want clamps to 45000", cfg.MaxOutputBytes)
		}
		if cfg.CacheTTL != 1800*time.Second {
			t.Errorf("CacheTTL = %s, want default 1800s", cfg.CacheTTL)
		}
	})

	t.Run("relative cache dir becomes absolute", func(t *testing.T) {
		cfg, err := LoadConfig(func(k string) string {
			if k == "DEEPSEEK_CACHE_DIR" {
				return filepath.Join("relative", "cache")
			}
			return ""
		}, discardLogger())
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if !filepath.IsAbs(cfg.CacheDir) {
			t.Errorf("CacheDir = %q, want an absolute path", cfg.CacheDir)
		}
		if base := filepath.Base(cfg.CacheDir); base != "cache" {
			t.Errorf("CacheDir = %q, want base name cache", cfg.CacheDir)
		}
	})

	t.Run("lower clamp", func(t *testing.T) {
		cfg, err := LoadConfig(func(k string) string {
			if k == "DEEPSEEK_MAX_OUTPUT_BYTES" {
				return "100"
			}
			return ""
		}, discardLogger())
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.MaxOutputBytes != 4000 {
			t.Errorf("MaxOutputBytes = %d, want clamps to 4000", cfg.MaxOutputBytes)
		}
	})
}
