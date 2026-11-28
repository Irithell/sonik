// Package config loads and validates runtime parameters for sonik.
package config

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"time"
)

// Config holds runtime paths, concurrency limits, and signal extraction bounds.
// Zero values for MaxAnalyzeSeconds, ProcessTimeout, and MaxInputBytes disable those limits.
type Config struct {
	StorePath         string
	StoreFormat       string
	FFmpegPath        string
	FpcalcPath        string
	MaxConcurrency    int
	MaxAnalyzeSeconds float64
	ProcessTimeout    time.Duration
	LockTimeout       time.Duration
	ShutdownTimeout   time.Duration
	MaxInputBytes     int64
	MinOverlapFrames  int
	SilenceFloorDB    float64
	TopK              int
	IDPattern         string
	DupThreshold      float64
	Pretty            bool
	prettyErr         error
}

// Default returns a Config populated from environment variables and default values.
func Default() Config {
	workers := runtime.NumCPU()
	if workers < 2 {
		workers = 2
	}

	cfg := Config{
		StorePath:         envOrDefault("SONIK_STORE_PATH", "sonik-signatures.json"),
		StoreFormat:       envOrDefault("SONIK_STORE_FORMAT", "auto"),
		FFmpegPath:        envOrDefault("SONIK_FFMPEG_PATH", "ffmpeg"),
		FpcalcPath:        envOrDefault("SONIK_FPCALC_PATH", "fpcalc"),
		MaxConcurrency:    envIntOrDefault("SONIK_MAX_CONCURRENCY", workers),
		MaxAnalyzeSeconds: envFloatOrDefault("SONIK_MAX_ANALYZE_SECONDS", 60),
		ProcessTimeout:    time.Duration(envIntOrDefault("SONIK_PROCESS_TIMEOUT_MS", 15000)) * time.Millisecond,
		LockTimeout:       time.Duration(envIntOrDefault("SONIK_LOCK_TIMEOUT_MS", 5000)) * time.Millisecond,
		ShutdownTimeout:   time.Duration(envIntOrDefault("SONIK_SHUTDOWN_TIMEOUT_MS", 10000)) * time.Millisecond,
		MaxInputBytes:     envInt64OrDefault("SONIK_MAX_INPUT_BYTES", 25*1024*1024),
		MinOverlapFrames:  envIntOrDefault("SONIK_MIN_OVERLAP_FRAMES", 8),
		SilenceFloorDB:    envFloatOrDefault("SONIK_SILENCE_FLOOR_DB", -50),
		TopK:              envIntOrDefault("SONIK_TOP_K", 5),
		IDPattern:         envOrDefault("SONIK_ID_PATTERN", "{rand}"),
		DupThreshold:      envFloatOrDefault("SONIK_DUP_THRESHOLD", 0.85),
	}

	cfg.Pretty, cfg.prettyErr = envBoolOrDefault("SONIK_PRETTY", false)

	return cfg
}

// Validate checks that all fields in c satisfy minimum required bounds.
func (c Config) Validate() error {
	if c.StorePath == "" {
		return fmt.Errorf("store_path must not be empty")
	}
	switch c.StoreFormat {
	case "", "auto", "json", "jsonl", "sqlite":
	default:
		return fmt.Errorf("store_format must be auto, json, jsonl, or sqlite")
	}
	if c.FFmpegPath == "" {
		return fmt.Errorf("ffmpeg_path must not be empty")
	}
	if c.FpcalcPath == "" {
		return fmt.Errorf("fpcalc_path must not be empty")
	}
	if c.MaxConcurrency < 1 {
		return fmt.Errorf("max_concurrency must be >= 1")
	}
	if c.MaxAnalyzeSeconds < 0 {
		return fmt.Errorf("max_analyze_seconds must be >= 0")
	}
	if c.ProcessTimeout < 0 {
		return fmt.Errorf("process_timeout must be >= 0")
	}
	if c.LockTimeout < 0 {
		return fmt.Errorf("lock_timeout must be >= 0")
	}
	if c.ShutdownTimeout < 0 {
		return fmt.Errorf("shutdown_timeout must be >= 0")
	}
	if c.MaxInputBytes < 0 {
		return fmt.Errorf("max_input_bytes must be >= 0")
	}
	if c.MinOverlapFrames < 1 {
		return fmt.Errorf("min_overlap_frames must be >= 1")
	}
	if c.TopK < 1 {
		return fmt.Errorf("top_k must be >= 1")
	}
	if c.DupThreshold < 0 || c.DupThreshold > 1 {
		return fmt.Errorf("dup_threshold must be between 0 and 1")
	}
	if c.prettyErr != nil {
		return fmt.Errorf("invalid SONIK_PRETTY: %w", c.prettyErr)
	}
	return nil
}

func envOrDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return fallback
	}
	return parsed
}

func envInt64OrDefault(key string, fallback int64) int64 {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	parsed, err := strconv.ParseInt(val, 10, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func envFloatOrDefault(key string, fallback float64) float64 {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func envBoolOrDefault(key string, fallback bool) (bool, error) {
	val := os.Getenv(key)
	if val == "" {
		return fallback, nil
	}
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return fallback, err
	}
	return parsed, nil
}
