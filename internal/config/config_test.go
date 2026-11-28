package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefault_ValuesAndEnvOverrides(t *testing.T) {
	t.Setenv("SONIK_STORE_PATH", "/tmp/custom.json")
	t.Setenv("SONIK_FFMPEG_PATH", "/opt/ffmpeg")
	t.Setenv("SONIK_FPCALC_PATH", "/opt/fpcalc")
	t.Setenv("SONIK_MAX_CONCURRENCY", "7")
	t.Setenv("SONIK_MAX_ANALYZE_SECONDS", "12.5")
	t.Setenv("SONIK_PROCESS_TIMEOUT_MS", "3000")
	t.Setenv("SONIK_LOCK_TIMEOUT_MS", "2500")
	t.Setenv("SONIK_SHUTDOWN_TIMEOUT_MS", "4500")
	t.Setenv("SONIK_MAX_INPUT_BYTES", "1024")
	t.Setenv("SONIK_MIN_OVERLAP_FRAMES", "10")
	t.Setenv("SONIK_SILENCE_FLOOR_DB", "-42")
	t.Setenv("SONIK_TOP_K", "9")

	cfg := Default()
	if len(cfg.Stores) != 1 || cfg.Stores[0].Path != "/tmp/custom.json" || cfg.FFmpegPath != "/opt/ffmpeg" || cfg.FpcalcPath != "/opt/fpcalc" {
		t.Fatalf("unexpected path overrides: %+v", cfg)
	}
	if cfg.MaxConcurrency != 7 || cfg.MaxAnalyzeSeconds != 12.5 || cfg.ProcessTimeout != 3*time.Second || cfg.LockTimeout != 2500*time.Millisecond || cfg.ShutdownTimeout != 4500*time.Millisecond {
		t.Fatalf("unexpected numeric overrides: %+v", cfg)
	}
	if cfg.MaxInputBytes != 1024 || cfg.MinOverlapFrames != 10 || cfg.SilenceFloorDB != -42 || cfg.TopK != 9 {
		t.Fatalf("unexpected threshold overrides: %+v", cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}
}

func TestValidate_ZeroLimitsAllowed(t *testing.T) {
	cfg := Default()
	cfg.MaxAnalyzeSeconds = 0
	cfg.ProcessTimeout = 0
	cfg.LockTimeout = 0
	cfg.ShutdownTimeout = 0
	cfg.MaxInputBytes = 0

	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected zero limits to be valid, got %v", err)
	}
}

func TestValidate_InvalidCases(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"empty store", func(c *Config) { c.Stores = nil }},
		{"invalid store format", func(c *Config) { c.StoreFormat = "yaml" }},
		{"empty ffmpeg", func(c *Config) { c.FFmpegPath = "" }},
		{"empty fpcalc", func(c *Config) { c.FpcalcPath = "" }},
		{"zero concurrency", func(c *Config) { c.MaxConcurrency = 0 }},
		{"negative max seconds", func(c *Config) { c.MaxAnalyzeSeconds = -1 }},
		{"negative timeout", func(c *Config) { c.ProcessTimeout = -time.Millisecond }},
		{"negative lock timeout", func(c *Config) { c.LockTimeout = -time.Millisecond }},
		{"negative shutdown timeout", func(c *Config) { c.ShutdownTimeout = -time.Millisecond }},
		{"negative max bytes", func(c *Config) { c.MaxInputBytes = -1 }},
		{"zero min overlap", func(c *Config) { c.MinOverlapFrames = 0 }},
		{"zero top_k", func(c *Config) { c.TopK = 0 }},
		{"negative dup threshold", func(c *Config) { c.DupThreshold = -0.1 }},
		{"dup threshold above 1", func(c *Config) { c.DupThreshold = 1.1 }},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestDefault_InvalidPrettyEnv(t *testing.T) {
	t.Setenv("SONIK_PRETTY", "not-a-bool")
	cfg := Default()
	if err := cfg.Validate(); err == nil {
		t.Fatalf("expected Validate() to fail for invalid SONIK_PRETTY")
	}
}

func TestStoreSpec_AliasPathsDuplicatesAndFormat(t *testing.T) {
	// Alias matching ^[A-Za-z0-9_-]{1,32}$
	sp, err := ParseStoreSpec("main-1_a=/tmp/a.json")
	if err != nil || sp.Name != "main-1_a" || sp.Path != "/tmp/a.json" {
		t.Fatalf("unexpected alias parse: %+v err=%v", sp, err)
	}
	// Windows-style drive letter or invalid alias keeps whole string as Name and Path
	winSp, err := ParseStoreSpec(`C:\x.json`)
	if err != nil || winSp.Name != `C:\x.json` || winSp.Path != `C:\x.json` {
		t.Fatalf("unexpected Windows path parse: %+v err=%v", winSp, err)
	}
	slashSp, err := ParseStoreSpec("dir/foo=bar.json")
	if err != nil || slashSp.Name != "dir/foo=bar.json" || slashSp.Path != "dir/foo=bar.json" {
		t.Fatalf("unexpected slash parse: %+v err=%v", slashSp, err)
	}

	// Env path list separator
	p1 := filepath.Join(t.TempDir(), "one.json")
	p2 := filepath.Join(t.TempDir(), "two.db")
	t.Setenv("SONIK_STORE_PATH", strings.Join([]string{"a=" + p1, "b=" + p2}, string(os.PathListSeparator)))
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid multi-store env config, got %v", err)
	}
	if len(cfg.Stores) != 2 || cfg.Stores[0].Name != "a" || cfg.Stores[1].Name != "b" {
		t.Fatalf("unexpected multi-store parse: %+v", cfg.Stores)
	}

	// Duplicate equivalent path (./a.json vs a.json)
	dupCfg := Default()
	dupCfg.Stores = []StoreSpec{
		{Name: "s1", Path: "./a.json"},
		{Name: "s2", Path: "a.json"},
	}
	if err := dupCfg.Validate(); err == nil {
		t.Fatalf("expected error for equivalent duplicate paths")
	}

	// Duplicate alias name
	dupNameCfg := Default()
	dupNameCfg.Stores = []StoreSpec{
		{Name: "same", Path: "/tmp/one.json"},
		{Name: "same", Path: "/tmp/two.json"},
	}
	if err := dupNameCfg.Validate(); err == nil {
		t.Fatalf("expected error for duplicate store names")
	}

	// Multi-store with non-auto store format must fail
	fmtCfg := Default()
	fmtCfg.Stores = []StoreSpec{
		{Name: "s1", Path: p1},
		{Name: "s2", Path: p2},
	}
	fmtCfg.StoreFormat = "json"
	if err := fmtCfg.Validate(); err == nil {
		t.Fatalf("expected error when >1 store uses non-auto store_format")
	}
}
