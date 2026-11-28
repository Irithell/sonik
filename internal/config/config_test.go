package config

import (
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
	if cfg.StorePath != "/tmp/custom.json" || cfg.FFmpegPath != "/opt/ffmpeg" || cfg.FpcalcPath != "/opt/fpcalc" {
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
		{"empty store", func(c *Config) { c.StorePath = "" }},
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
