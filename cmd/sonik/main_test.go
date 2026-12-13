package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Irithell/sonik/internal/audio"
	"github.com/Irithell/sonik/internal/config"
	"github.com/Irithell/sonik/internal/engine"
	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/store"
)

// workerFakeFP has balanced bits, like real audio, so register does not add
// WARN_LOW_INFORMATION_REFERENCE to responses that tests expect without warnings.
var workerFakeFP = []uint32{0x9e3779b9, 0x3c6ef372, 0xdaa66d2b, 0x78dde6e4, 0x1715609d, 0xb54cda56, 0x5384540f, 0xf1bbcdc8, 0x8ff34781, 0x2e2ac13a}

type workerFakeExtractor struct{}

func (w *workerFakeExtractor) ExtractFromFile(_ context.Context, _ string) (audio.Features, error) {
	return audio.Features{
		Fingerprint: workerFakeFP,
	}, nil
}

func (w *workerFakeExtractor) ExtractFromBytes(_ context.Context, _ []byte) (audio.Features, error) {
	return audio.Features{
		Fingerprint: workerFakeFP,
	}, nil
}

func (w *workerFakeExtractor) ExtractPitchShiftedFromFile(_ context.Context, _ string, _ float64) ([]uint32, error) {
	return workerFakeFP, nil
}

func (w *workerFakeExtractor) ExtractPitchShiftedFromBytes(_ context.Context, _ []byte, semitones float64) ([]uint32, error) {
	fp := append([]uint32(nil), workerFakeFP...)
	fp[0] ^= uint32(int(semitones) + 10)
	return fp, nil
}

func TestWorkerLoop_ProtocolAndConcurrency(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "worker.json"))

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	input := strings.Join([]string{
		`{"id":"1","op":"list"}`,
		`{not-valid-json`,
		`{"id":"2","op":"unknown_op"}`,
		`{"id":"3","op":"analyze","file_path":"a.ogg"}`,
		`{"id":"4","op":"list"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), &out, analyzer, workerLoopOptions{
		maxConcurrency:  4,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("runWorkerLoop failed: exitCode=%d err=%v", exitCode, err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 response lines, got %d:\n%s", len(lines), out.String())
	}

	byID := make(map[string]workerResponse)
	invalidJSONCount := 0

	for _, line := range lines {
		var resp workerResponse
		if unmarshalErr := json.Unmarshal([]byte(line), &resp); unmarshalErr != nil {
			t.Fatalf("invalid JSON response line %q: %v", line, unmarshalErr)
		}
		if resp.ID == "" {
			invalidJSONCount++
			if resp.OK || resp.Error == nil || resp.Error.Code != serrors.CodeInvalidRequest {
				t.Fatalf("expected ERR_INVALID_REQUEST for malformed line, got %+v", resp)
			}
			continue
		}
		byID[resp.ID] = resp
	}

	if invalidJSONCount != 1 {
		t.Fatalf("expected 1 malformed JSON error response, got %d", invalidJSONCount)
	}
	if !byID["1"].OK || !byID["3"].OK || !byID["4"].OK {
		t.Fatalf("expected requests 1, 3, 4 to succeed, got %+v", byID)
	}
	if byID["2"].OK || byID["2"].Error == nil || byID["2"].Error.Code != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST for unknown op, got %+v", byID["2"])
	}
}

func TestVersionPayload_Defaults(t *testing.T) {
	info := versionPayload()
	if info["version"] != "dev" || info["commit"] != "unknown" || info["built_at"] != "unknown" {
		t.Fatalf("unexpected default build metadata: %+v", info)
	}
	if info["go_version"] == "" || info["os"] == "" || info["arch"] == "" {
		t.Fatalf("expected runtime fields to be populated: %+v", info)
	}
}

func TestWorkerLoop_VersionAndPing(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "worker-meta.json"))

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	input := "{\"id\":\"v1\",\"op\":\"version\"}\n{\"id\":\"p1\",\"op\":\"ping\"}\n"
	var out bytes.Buffer
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), &out, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("runWorkerLoop failed: exitCode=%d err=%v", exitCode, err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 response lines, got %d", len(lines))
	}

	got := make(map[string]map[string]any)
	for _, line := range lines {
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			t.Fatalf("invalid JSON %q: %v", line, err)
		}
		id, _ := raw["id"].(string)
		got[id] = raw
	}

	if ok, _ := got["v1"]["ok"].(bool); !ok {
		t.Fatalf("expected version op ok=true, got %+v", got["v1"])
	}
	vData, _ := got["v1"]["data"].(map[string]any)
	if vData["version"] != "dev" || vData["commit"] != "unknown" || vData["built_at"] != "unknown" {
		t.Fatalf("unexpected worker version payload: %+v", vData)
	}

	if ok, _ := got["p1"]["ok"].(bool); !ok {
		t.Fatalf("expected ping op ok=true, got %+v", got["p1"])
	}
	pData, _ := got["p1"]["data"].(map[string]any)
	if pong, _ := pData["pong"].(bool); !pong {
		t.Fatalf("expected pong=true, got %+v", pData)
	}
}

func TestBindCommonFlags_FlagsOverrideEnv(t *testing.T) {
	cases := []struct {
		name   string
		envKey string
		envVal string
		args   []string
		check  func(*testing.T, config.Config)
	}{
		{
			name:   "store",
			envKey: "SONIK_STORE_PATH",
			envVal: "/env/store.json",
			args:   []string{"--store", "a=/flag/store1.json", "--store", "b=/flag/store2.db"},
			check: func(t *testing.T, c config.Config) {
				if len(c.Stores) != 2 || c.Stores[0].Name != "a" || c.Stores[0].Path != "/flag/store1.json" || c.Stores[1].Name != "b" || c.Stores[1].Path != "/flag/store2.db" {
					t.Fatalf("expected repeatable --store flags to override SONIK_STORE_PATH without mixing, got %+v", c.Stores)
				}
			},
		},
		{
			name:   "ffmpeg",
			envKey: "SONIK_FFMPEG_PATH",
			envVal: "/env/ffmpeg",
			args:   []string{"--ffmpeg", "/flag/ffmpeg"},
			check: func(t *testing.T, c config.Config) {
				if c.FFmpegPath != "/flag/ffmpeg" {
					t.Fatalf("expected /flag/ffmpeg, got %s", c.FFmpegPath)
				}
			},
		},
		{
			name:   "fpcalc",
			envKey: "SONIK_FPCALC_PATH",
			envVal: "/env/fpcalc",
			args:   []string{"--fpcalc", "/flag/fpcalc"},
			check: func(t *testing.T, c config.Config) {
				if c.FpcalcPath != "/flag/fpcalc" {
					t.Fatalf("expected /flag/fpcalc, got %s", c.FpcalcPath)
				}
			},
		},
		{
			name:   "concurrency",
			envKey: "SONIK_MAX_CONCURRENCY",
			envVal: "2",
			args:   []string{"--concurrency", "6"},
			check: func(t *testing.T, c config.Config) {
				if c.MaxConcurrency != 6 {
					t.Fatalf("expected 6, got %d", c.MaxConcurrency)
				}
			},
		},
		{
			name:   "max-seconds",
			envKey: "SONIK_MAX_ANALYZE_SECONDS",
			envVal: "15",
			args:   []string{"--max-seconds", "45"},
			check: func(t *testing.T, c config.Config) {
				if c.MaxAnalyzeSeconds != 45 {
					t.Fatalf("expected 45, got %v", c.MaxAnalyzeSeconds)
				}
			},
		},
		{
			name:   "max-bytes",
			envKey: "SONIK_MAX_INPUT_BYTES",
			envVal: "1000",
			args:   []string{"--max-bytes", "2000"},
			check: func(t *testing.T, c config.Config) {
				if c.MaxInputBytes != 2000 {
					t.Fatalf("expected 2000, got %d", c.MaxInputBytes)
				}
			},
		},
		{
			name:   "min-overlap",
			envKey: "SONIK_MIN_OVERLAP_FRAMES",
			envVal: "8",
			args:   []string{"--min-overlap", "12"},
			check: func(t *testing.T, c config.Config) {
				if c.MinOverlapFrames != 12 {
					t.Fatalf("expected 12, got %d", c.MinOverlapFrames)
				}
			},
		},
		{
			name:   "silence-floor",
			envKey: "SONIK_SILENCE_FLOOR_DB",
			envVal: "-50",
			args:   []string{"--silence-floor", "-40"},
			check: func(t *testing.T, c config.Config) {
				if c.SilenceFloorDB != -40 {
					t.Fatalf("expected -40, got %v", c.SilenceFloorDB)
				}
			},
		},
		{
			name:   "timeout-ms",
			envKey: "SONIK_PROCESS_TIMEOUT_MS",
			envVal: "5000",
			args:   []string{"--timeout-ms", "9000"},
			check: func(t *testing.T, c config.Config) {
				if c.ProcessTimeout != 9000*time.Millisecond {
					t.Fatalf("expected 9000ms, got %v", c.ProcessTimeout)
				}
			},
		},
		{
			name:   "lock-timeout-ms",
			envKey: "SONIK_LOCK_TIMEOUT_MS",
			envVal: "5000",
			args:   []string{"--lock-timeout-ms", "1500"},
			check: func(t *testing.T, c config.Config) {
				if c.LockTimeout != 1500*time.Millisecond {
					t.Fatalf("expected 1500ms, got %v", c.LockTimeout)
				}
			},
		},
		{
			name:   "shutdown-timeout-ms",
			envKey: "SONIK_SHUTDOWN_TIMEOUT_MS",
			envVal: "10000",
			args:   []string{"--shutdown-timeout-ms", "2500"},
			check: func(t *testing.T, c config.Config) {
				if c.ShutdownTimeout != 2500*time.Millisecond {
					t.Fatalf("expected 2500ms, got %v", c.ShutdownTimeout)
				}
			},
		},
		{
			name:   "pretty-true-overrides-false",
			envKey: "SONIK_PRETTY",
			envVal: "false",
			args:   []string{"--pretty"},
			check: func(t *testing.T, c config.Config) {
				if !c.Pretty {
					t.Fatalf("expected Pretty=true, got false")
				}
			},
		},
		{
			name:   "pretty-false-overrides-true",
			envKey: "SONIK_PRETTY",
			envVal: "true",
			args:   []string{"--pretty=false"},
			check: func(t *testing.T, c config.Config) {
				if c.Pretty {
					t.Fatalf("expected Pretty=false, got true")
				}
			},
		},
		{
			name:   "id-pattern",
			envKey: "SONIK_ID_PATTERN",
			envVal: "{rand}",
			args:   []string{"--id-pattern", "{label}-{variant}"},
			check: func(t *testing.T, c config.Config) {
				if c.IDPattern != "{label}-{variant}" {
					t.Fatalf("expected {label}-{variant}, got %q", c.IDPattern)
				}
			},
		},
		{
			name:   "dup-threshold",
			envKey: "SONIK_DUP_THRESHOLD",
			envVal: "0.85",
			args:   []string{"--dup-threshold", "0.92"},
			check: func(t *testing.T, c config.Config) {
				if c.DupThreshold != 0.92 {
					t.Fatalf("expected 0.92, got %v", c.DupThreshold)
				}
			},
		},
		{
			name:   "store-format",
			envKey: "SONIK_STORE_FORMAT",
			envVal: "json",
			args:   []string{"--store-format", "sqlite"},
			check: func(t *testing.T, c config.Config) {
				if c.StoreFormat != "sqlite" {
					t.Fatalf("expected sqlite, got %q", c.StoreFormat)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.envKey, tc.envVal)
			cfg := config.Default()
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			bindCommonFlags(fs, &cfg)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatalf("flag parse failed: %v", err)
			}
			tc.check(t, cfg)
		})
	}
}

type blockingFakeExtractor struct {
	req1Started chan struct{}
	releaseReq1 chan struct{}
	once        sync.Once
}

func (b *blockingFakeExtractor) ExtractFromFile(_ context.Context, filePath string) (audio.Features, error) {
	if filePath == "block.ogg" {
		b.once.Do(func() { close(b.req1Started) })
		<-b.releaseReq1
	} else if filePath == "fast.ogg" {
		<-b.req1Started
	}
	return audio.Features{
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
	}, nil
}

func (b *blockingFakeExtractor) ExtractFromBytes(_ context.Context, _ []byte) (audio.Features, error) {
	return audio.Features{}, nil
}

func (b *blockingFakeExtractor) ExtractPitchShiftedFromFile(_ context.Context, _ string, _ float64) ([]uint32, error) {
	return nil, nil
}

func (b *blockingFakeExtractor) ExtractPitchShiftedFromBytes(_ context.Context, _ []byte, _ float64) ([]uint32, error) {
	return nil, nil
}

type releaseOnIDWriter struct {
	buf     bytes.Buffer
	trigger []byte
	once    sync.Once
	release chan struct{}
}

func (w *releaseOnIDWriter) Write(p []byte) (int, error) {
	n, err := w.buf.Write(p)
	if bytes.Contains(p, w.trigger) {
		w.once.Do(func() { close(w.release) })
	}
	return n, err
}

func TestWorkerLoop_OutOfOrderResponsesMatchedByID(t *testing.T) {
	cfg := config.Default()
	cfg.MaxConcurrency = 2
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "ooo.json"))

	releaseReq1 := make(chan struct{})
	fake := &blockingFakeExtractor{
		req1Started: make(chan struct{}),
		releaseReq1: releaseReq1,
	}
	analyzer, err := engine.NewWithExtractor(cfg, fake, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	input := "{\"id\":\"1\",\"op\":\"analyze\",\"file_path\":\"block.ogg\"}\n{\"id\":\"2\",\"op\":\"analyze\",\"file_path\":\"fast.ogg\"}\n"
	out := &releaseOnIDWriter{
		trigger: []byte(`"id":"2"`),
		release: releaseReq1,
	}
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), out, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("runWorkerLoop failed: exitCode=%d err=%v", exitCode, err)
	}

	lines := strings.Split(strings.TrimSpace(out.buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 response lines, got %d", len(lines))
	}

	var ids []string
	for _, line := range lines {
		var resp workerResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid JSON %q: %v", line, err)
		}
		if !resp.OK {
			t.Fatalf("expected ok=true for id=%s, got %+v", resp.ID, resp.Error)
		}
		ids = append(ids, resp.ID)
	}

	if ids[0] != "2" || ids[1] != "1" {
		t.Fatalf("expected out-of-order IDs [2 1], got %v", ids)
	}
}

func TestWorkerLoop_LargeBase64AndLineLimit(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "largeline.json"))

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	// 1 MB raw payload encoded to base64 (~1.33 MB JSON line) succeeds with 2 MB maxBytes.
	oneMB := make([]byte, 1024*1024)
	b64 := base64.StdEncoding.EncodeToString(oneMB)
	largeReq := fmt.Sprintf(`{"id":"big","op":"analyze","audio_base64":"%s"}`+"\n", b64)

	var out1 bytes.Buffer
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(largeReq), &out1, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   2 * 1024 * 1024,
		shutdownTimeout: time.Second,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("1MB base64 worker run failed: exitCode=%d err=%v", exitCode, err)
	}
	var resp1 workerResponse
	if err := json.Unmarshal(bytes.TrimSpace(out1.Bytes()), &resp1); err != nil || !resp1.OK || resp1.ID != "big" {
		t.Fatalf("expected big request ok=true, got %+v (err=%v)", resp1, err)
	}

	// Oversized line returns ERR_INVALID_INPUT and loop continues for subsequent requests.
	oversized := strings.Repeat("a", 8000)
	input2 := fmt.Sprintf(`{"id":"too-big","op":"analyze","audio_base64":"%s"}`+"\n"+`{"id":"after","op":"ping"}`+"\n", oversized)
	var out2 bytes.Buffer
	exitCode2, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input2), &out2, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   1024,
		shutdownTimeout: time.Second,
	})
	if err != nil || exitCode2 != 0 {
		t.Fatalf("oversized line run failed: exitCode=%d err=%v", exitCode2, err)
	}

	lines := strings.Split(strings.TrimSpace(out2.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d:\n%s", len(lines), out2.String())
	}
	var rErr, rPing workerResponse
	_ = json.Unmarshal([]byte(lines[0]), &rErr)
	_ = json.Unmarshal([]byte(lines[1]), &rPing)
	if rErr.OK || rErr.Error == nil || rErr.Error.Code != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for oversized line, got %+v", rErr)
	}
	if !rPing.OK || rPing.ID != "after" {
		t.Fatalf("expected subsequent ping to succeed, got %+v", rPing)
	}
}

type controllableExtractor struct {
	started chan string
	release chan struct{}
	forever bool
}

func (c *controllableExtractor) ExtractFromFile(ctx context.Context, filePath string) (audio.Features, error) {
	if c.started != nil {
		select {
		case c.started <- filePath:
		default:
		}
	}
	if c.forever {
		<-ctx.Done()
		return audio.Features{}, ctx.Err()
	}
	if c.release != nil {
		select {
		case <-c.release:
		case <-ctx.Done():
			return audio.Features{}, ctx.Err()
		}
	}
	return audio.Features{
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
	}, nil
}

func (c *controllableExtractor) ExtractFromBytes(_ context.Context, _ []byte) (audio.Features, error) {
	return audio.Features{}, nil
}

func (c *controllableExtractor) ExtractPitchShiftedFromFile(_ context.Context, _ string, _ float64) ([]uint32, error) {
	return nil, nil
}

func (c *controllableExtractor) ExtractPitchShiftedFromBytes(_ context.Context, _ []byte, _ float64) ([]uint32, error) {
	return nil, nil
}

func TestWorkerLoop_EOFDrainsInFlightAndQueued(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "eof.json"))

	started := make(chan string, 2)
	release := make(chan struct{})
	analyzer, err := engine.NewWithExtractor(cfg, &controllableExtractor{started: started, release: release}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	input := "{\"id\":\"1\",\"op\":\"analyze\",\"file_path\":\"a.ogg\"}\n{\"id\":\"2\",\"op\":\"analyze\",\"file_path\":\"b.ogg\"}\n"
	var out bytes.Buffer

	done := make(chan int, 1)
	go func() {
		code, runErr := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), &out, analyzer, workerLoopOptions{
			maxConcurrency:  1,
			maxInputBytes:   cfg.MaxInputBytes,
			shutdownTimeout: 10 * time.Millisecond,
		})
		if runErr != nil {
			t.Errorf("runWorkerLoop error: %v", runErr)
		}
		done <- code
	}()

	<-started
	close(release)
	code := <-done
	if code != 0 {
		t.Fatalf("expected exit code 0 on EOF drain, got %d", code)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 responses, got %d", len(lines))
	}
	for _, line := range lines {
		var resp workerResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil || !resp.OK {
			t.Fatalf("expected valid ok=true response, got %q (err=%v)", line, err)
		}
	}
}

func TestWorkerLoop_StopReadingCancelsQueuedFinishesInFlight(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "signal.json"))

	started := make(chan string, 4)
	release := make(chan struct{})
	analyzer, err := engine.NewWithExtractor(cfg, &controllableExtractor{started: started, release: release}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	pr, pw := io.Pipe()
	stopReading, cancelRead := context.WithCancel(context.Background())
	var out bytes.Buffer

	var mu sync.Mutex
	recorded := make(map[string]int)

	done := make(chan int, 1)
	go func() {
		code, _ := runWorkerLoop(stopReading, nil, nil, pr, &out, analyzer, workerLoopOptions{
			maxConcurrency:  1,
			maxInputBytes:   cfg.MaxInputBytes,
			shutdownTimeout: time.Second,
			onLineRead: func(id string) {
				mu.Lock()
				recorded[id]++
				mu.Unlock()
			},
		})
		done <- code
	}()

	_, _ = io.WriteString(pw, "{\"id\":\"1\",\"op\":\"analyze\",\"file_path\":\"a.ogg\"}\n")
	<-started
	_, _ = io.WriteString(pw, "{\"id\":\"2\",\"op\":\"analyze\",\"file_path\":\"b.ogg\"}\n")
	// Sending a third line through the unbuffered linesCh ensures request 2 was read and dispatched.
	_, _ = io.WriteString(pw, "{\"id\":\"3\",\"op\":\"analyze\",\"file_path\":\"c.ogg\"}\n")

	cancelRead()
	// Allow queued goroutines to observe stopReading.Done() before releasing in-flight request 1.
	time.Sleep(15 * time.Millisecond)
	close(release)
	_ = pw.Close()

	code := <-done
	if code != 1 {
		t.Fatalf("expected exit code 1 when queued request gets ERR_SHUTTING_DOWN, got %d; out:\n%s", code, out.String())
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	byID := make(map[string]workerResponse)
	for _, line := range lines {
		var resp workerResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid JSON %q: %v", line, err)
		}
		if _, dup := byID[resp.ID]; dup {
			t.Fatalf("duplicate response for id %q", resp.ID)
		}
		byID[resp.ID] = resp
	}

	mu.Lock()
	defer mu.Unlock()
	if len(byID) != len(recorded) {
		t.Fatalf("response count %d != recorded accepted count %d (recorded=%v, out=%s)", len(byID), len(recorded), recorded, out.String())
	}
	for id, count := range recorded {
		if count != 1 {
			t.Fatalf("expected id %q recorded once, got %d", id, count)
		}
		resp, ok := byID[id]
		if !ok {
			t.Fatalf("missing response for accepted id %q", id)
		}
		if id == "1" {
			if !resp.OK {
				t.Fatalf("expected in-flight request 1 to finish ok=true, got %+v", resp)
			}
		} else {
			if resp.OK || resp.Error == nil || resp.Error.Code != serrors.CodeShuttingDown {
				t.Fatalf("expected queued request %q to receive ERR_SHUTTING_DOWN, got %+v", id, resp)
			}
		}
	}
}

func TestWorkerLoop_ShutdownTimeoutCancelsInFlight(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "timeout.json"))

	started := make(chan string, 1)
	analyzer, err := engine.NewWithExtractor(cfg, &controllableExtractor{started: started, forever: true}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	pr, pw := io.Pipe()
	stopReading, cancelRead := context.WithCancel(context.Background())
	var out bytes.Buffer

	var mu sync.Mutex
	recorded := make(map[string]int)

	done := make(chan int, 1)
	go func() {
		code, _ := runWorkerLoop(stopReading, nil, nil, pr, &out, analyzer, workerLoopOptions{
			maxConcurrency:  1,
			maxInputBytes:   cfg.MaxInputBytes,
			shutdownTimeout: 50 * time.Millisecond,
			onLineRead: func(id string) {
				mu.Lock()
				recorded[id]++
				mu.Unlock()
			},
		})
		done <- code
	}()

	_, _ = io.WriteString(pw, "{\"id\":\"stuck\",\"op\":\"analyze\",\"file_path\":\"a.ogg\"}\n")
	<-started
	cancelRead()
	_ = pw.Close()

	code := <-done
	if code != 1 {
		t.Fatalf("expected exit code 1 on shutdown timeout, got %d", code)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	byID := make(map[string]workerResponse)
	for _, line := range lines {
		var resp workerResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid JSON %q: %v", line, err)
		}
		if _, dup := byID[resp.ID]; dup {
			t.Fatalf("duplicate response for id %q", resp.ID)
		}
		byID[resp.ID] = resp
	}

	mu.Lock()
	defer mu.Unlock()
	if len(byID) != len(recorded) || len(byID) != 1 {
		t.Fatalf("expected 1 response matching recorded accepted count, got responses=%d recorded=%v", len(byID), recorded)
	}
	resp, ok := byID["stuck"]
	if !ok || resp.OK || resp.Error == nil || resp.Error.Code != serrors.CodeShuttingDown {
		t.Fatalf("expected ERR_SHUTTING_DOWN for timed-out in-flight request, got %+v", resp)
	}
}

func TestWorkerHelperProcess(t *testing.T) {
	if os.Getenv("SONIK_WORKER_HELPER") != "1" {
		return
	}

	args := []string{"sonik", "worker", "--store", os.Getenv("SONIK_HELPER_STORE")}
	if ff := os.Getenv("SONIK_HELPER_FFMPEG"); ff != "" {
		args = append(args, "--ffmpeg", ff)
	}
	if st := os.Getenv("SONIK_HELPER_SHUTDOWN_MS"); st != "" {
		args = append(args, "--shutdown-timeout-ms", st)
	}
	os.Args = args
	main()
	os.Exit(0)
}

type streaming100MBThenPingReader struct {
	sentBytes int64
	limit     int64
	phase     int
	pingBytes []byte
	pingPos   int
}

func (s *streaming100MBThenPingReader) Read(p []byte) (int, error) {
	switch s.phase {
	case 0:
		if s.sentBytes >= s.limit {
			p[0] = '\n'
			s.phase = 1
			return 1, nil
		}
		n := len(p)
		if int64(n) > s.limit-s.sentBytes {
			n = int(s.limit - s.sentBytes)
		}
		for i := 0; i < n; i++ {
			p[i] = 'x'
		}
		s.sentBytes += int64(n)
		return n, nil
	case 1:
		if s.pingPos >= len(s.pingBytes) {
			return 0, io.EOF
		}
		n := copy(p, s.pingBytes[s.pingPos:])
		s.pingPos += n
		return n, nil
	default:
		return 0, io.EOF
	}
}

func TestWorkerLoop_Oversized100MBLineDoesNotAllocate(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "stream100mb.json"))
	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	reader := &streaming100MBThenPingReader{
		limit:     100 * 1024 * 1024,
		pingBytes: []byte(`{"id":"ping-ok","op":"ping"}` + "\n"),
	}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	var out bytes.Buffer
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, reader, &out, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   1048576,
		shutdownTimeout: time.Second,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("runWorkerLoop failed: exitCode=%d err=%v", exitCode, err)
	}

	runtime.ReadMemStats(&after)
	totalDelta := after.TotalAlloc - before.TotalAlloc
	if totalDelta >= 20*1024*1024 {
		t.Fatalf("unexpected total allocation on 100MB line: delta=%d bytes", totalDelta)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 lines, got %d:\n%s", len(lines), out.String())
	}
	var r1, r2 workerResponse
	_ = json.Unmarshal([]byte(lines[0]), &r1)
	_ = json.Unmarshal([]byte(lines[1]), &r2)
	if r1.OK || r1.Error == nil || r1.Error.Code != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for 100MB line, got %+v", r1)
	}
	if !r2.OK || r2.ID != "ping-ok" {
		t.Fatalf("expected ping-ok to succeed after 100MB line, got %+v", r2)
	}
}

func TestRegisterCLI_StdinSingleAndMultipleVariants(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "cli-stdin.json"))
	cfg.MaxInputBytes = 1024

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	// Single variant from stdin.
	var out1 bytes.Buffer
	if err := executeRegisterCLI(context.Background(), cfg, analyzer, strings.NewReader("audio-bytes"), &out1, "lbl1", "0", "-"); err != nil {
		t.Fatalf("single stdin register failed: %v", err)
	}

	// 3 variants from a single stdin read.
	var out3 bytes.Buffer
	if err := executeRegisterCLI(context.Background(), cfg, analyzer, strings.NewReader("audio-bytes"), &out3, "lbl3", "-2,0,2", "-"); err != nil {
		t.Fatalf("3-variant stdin register failed: %v", err)
	}
	var resp3 struct {
		OK   bool `json:"ok"`
		Data []struct {
			Variant string `json:"variant"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out3.Bytes(), &resp3); err != nil || !resp3.OK || len(resp3.Data) != 3 {
		t.Fatalf("expected 3 variants, got %s (err=%v)", out3.String(), err)
	}

	// Empty stdin -> ERR_INVALID_INPUT with "input audio is empty".
	var outEmpty bytes.Buffer
	emptyErr := executeRegisterCLI(context.Background(), cfg, analyzer, strings.NewReader(""), &outEmpty, "lbl", "0", "-")
	if serrors.ExtractCode(emptyErr) != serrors.CodeInvalidInput || !strings.Contains(emptyErr.Error(), "input audio is empty") {
		t.Fatalf("expected ERR_INVALID_INPUT 'input audio is empty', got %v", emptyErr)
	}

	// Oversized stdin -> ERR_INVALID_INPUT.
	var outBig bytes.Buffer
	bigErr := executeRegisterCLI(context.Background(), cfg, analyzer, strings.NewReader(strings.Repeat("x", 2048)), &outBig, "lbl", "0", "-")
	if serrors.ExtractCode(bigErr) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for oversized stdin, got %v", bigErr)
	}
}

func TestWorkerLoop_RegisterAudioBase64(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "worker-reg-b64.json"))
	cfg.MaxInputBytes = 128

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	validB64 := base64.StdEncoding.EncodeToString([]byte("valid-audio"))
	oversizedB64 := base64.StdEncoding.EncodeToString(make([]byte, 200))

	input := strings.Join([]string{
		fmt.Sprintf(`{"id":"ok","op":"register","label":"b64-lbl","audio_base64":%q,"pitch_shifts":[-2,0,2]}`, validB64),
		fmt.Sprintf(`{"id":"both","op":"register","label":"x","file_path":"a.ogg","audio_base64":%q}`, validB64),
		`{"id":"neither","op":"register","label":"x"}`,
		`{"id":"badb64","op":"register","label":"x","audio_base64":"!!!not-base64!!!"}`,
		fmt.Sprintf(`{"id":"toobig","op":"register","label":"x","audio_base64":%q}`, oversizedB64),
		`{"id":"empty","op":"register","label":"x","audio_base64":""}`,
		`{"id":"analyze-reg","op":"analyze","file_path":"a.ogg"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), &out, analyzer, workerLoopOptions{
		maxConcurrency:  4,
		maxInputBytes:   4096,
		shutdownTimeout: time.Second,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("runWorkerLoop failed: exitCode=%d err=%v", exitCode, err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 responses, got %d:\n%s", len(lines), out.String())
	}

	byID := make(map[string]workerResponse)
	for _, line := range lines {
		var resp workerResponse
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			t.Fatalf("invalid JSON %q: %v", line, err)
		}
		byID[resp.ID] = resp
	}

	if !byID["ok"].OK || !byID["analyze-reg"].OK {
		t.Fatalf("expected ok and analyze-reg to succeed: ok=%+v analyze=%+v", byID["ok"], byID["analyze-reg"])
	}
	if byID["both"].Error == nil || byID["both"].Error.Code != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST for both fields, got %+v", byID["both"])
	}
	if byID["neither"].Error == nil || byID["neither"].Error.Code != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST for neither field, got %+v", byID["neither"])
	}
	if byID["badb64"].Error == nil || byID["badb64"].Error.Code != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for bad base64, got %+v", byID["badb64"])
	}
	if byID["toobig"].Error == nil || byID["toobig"].Error.Code != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for oversized base64, got %+v", byID["toobig"])
	}
	if byID["empty"].Error == nil || byID["empty"].Error.Code != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST when audio_base64 is empty string (missing source), got %+v", byID["empty"])
	}
}

func TestWriteJSON_CompactVsPrettyEqualForAllCommandsAndError(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "pretty.json"))
	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	created, err := analyzer.Register(context.Background(), engine.AudioSource{
		Data:       []byte("fake-audio"),
		SourceName: "ref.ogg",
	}, "alert", engine.RegisterOptions{})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	analysis, err := analyzer.AnalyzeBytes(context.Background(), []byte("fake-audio"), 5)
	if err != nil {
		t.Fatalf("AnalyzeBytes failed: %v", err)
	}
	listed, err := analyzer.ListSignatures()
	if err != nil {
		t.Fatalf("ListSignatures failed: %v", err)
	}
	if len(created) == 0 {
		t.Fatalf("expected at least 1 created signature")
	}
	if err := analyzer.RemoveSignature(created[0].ID); err != nil {
		t.Fatalf("RemoveSignature failed: %v", err)
	}

	payloads := []struct {
		name string
		val  any
	}{
		{"register", cliResponse{OK: true, Data: created}},
		{"analyze", cliResponse{OK: true, Data: analysis}},
		{"list", cliResponse{OK: true, Data: listed}},
		{"remove", cliResponse{OK: true, Data: map[string]string{"removed_id": created[0].ID}}},
		{"version", cliResponse{OK: true, Data: versionPayload()}},
		{"error", cliResponse{OK: false, Error: &cliErrorEntry{Code: serrors.CodeInvalidInput, Message: "ERR_INVALID_INPUT: bad"}}},
	}

	for _, tc := range payloads {
		t.Run(tc.name, func(t *testing.T) {
			var compactBuf, prettyBuf bytes.Buffer
			writeJSON(&compactBuf, tc.val, false)
			writeJSON(&prettyBuf, tc.val, true)

			compactStr := strings.TrimSpace(compactBuf.String())
			prettyStr := strings.TrimSpace(prettyBuf.String())

			if strings.Contains(compactStr, "\n") {
				t.Fatalf("compact output must be single-line, got:\n%s", compactStr)
			}
			if !strings.Contains(prettyStr, "\n  ") {
				t.Fatalf("pretty output must be indented with 2 spaces, got:\n%s", prettyStr)
			}

			var compactDecoded, prettyDecoded map[string]any
			if err := json.Unmarshal([]byte(compactStr), &compactDecoded); err != nil {
				t.Fatalf("compact JSON invalid: %v", err)
			}
			if err := json.Unmarshal([]byte(prettyStr), &prettyDecoded); err != nil {
				t.Fatalf("pretty JSON invalid: %v", err)
			}
			if !reflect.DeepEqual(compactDecoded, prettyDecoded) {
				t.Fatalf("compact and pretty decoded payloads differ:\ncompact=%v\npretty=%v", compactDecoded, prettyDecoded)
			}
		})
	}
}

func TestWorkerLoop_IgnoresPrettyFlag(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "worker-pretty.json"))

	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)
	if err := fs.Parse([]string{"--pretty"}); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if !cfg.Pretty {
		t.Fatalf("expected cfg.Pretty=true after parsing --pretty")
	}

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	var out bytes.Buffer
	exitCode, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader("{\"id\":\"p1\",\"op\":\"ping\"}\n"), &out, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || exitCode != 0 {
		t.Fatalf("runWorkerLoop failed: exitCode=%d err=%v", exitCode, err)
	}

	trimmed := strings.TrimSpace(out.String())
	if strings.Contains(trimmed, "\n") {
		t.Fatalf("worker must always output one JSON line per response even with --pretty, got:\n%s", out.String())
	}
}

type lineNotifyWriter struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	lines chan string
}

func (w *lineNotifyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			w.lines <- line
		}
	}
	return n, err
}

func TestWorkerLoop_SignalAfterNormalErrorExitsZero(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "normal-err-sig.json"))
	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	pr, pw := io.Pipe()
	stopReading, cancelRead := context.WithCancel(context.Background())
	out := &lineNotifyWriter{lines: make(chan string, 4)}

	done := make(chan int, 1)
	go func() {
		code, runErr := runWorkerLoop(stopReading, nil, nil, pr, out, analyzer, workerLoopOptions{
			maxConcurrency:  2,
			maxInputBytes:   cfg.MaxInputBytes,
			shutdownTimeout: time.Second,
		})
		if runErr != nil {
			t.Errorf("runWorkerLoop error: %v", runErr)
		}
		done <- code
	}()

	_, _ = io.WriteString(pw, "{\"id\":\"bad\",\"op\":\"analyze\"}\n")
	_, _ = io.WriteString(pw, "{\"id\":\"good\",\"op\":\"ping\"}\n")

	<-out.lines
	<-out.lines

	cancelRead()
	_ = pw.Close()

	code := <-done
	if code != 0 {
		t.Fatalf("expected exit code 0 when signaled after normal error + valid response (no ERR_SHUTTING_DOWN), got %d; out:\n%s", code, out.buf.String())
	}
}

func TestRemoveCLI_AndWorkerRemoveByLabel(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "remove-label.json"))
	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	if _, err := analyzer.Register(context.Background(), engine.AudioSource{
		Data:       []byte("a"),
		SourceName: "ref",
	}, "multi", engine.RegisterOptions{
		PitchShiftsSemitones: []float64{-2, 0},
	}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	var out bytes.Buffer
	if err := executeRemoveCLI(false, analyzer, &out, "id1", "multi"); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG when both --id and --label given, got %v", err)
	}
	if err := executeRemoveCLI(false, analyzer, &out, "", ""); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG when neither --id nor --label given, got %v", err)
	}
	if err := executeRemoveCLI(false, analyzer, &out, "", "unknown"); serrors.ExtractCode(err) != serrors.CodeSignatureNotFound {
		t.Fatalf("expected ERR_SIGNATURE_NOT_FOUND for unknown label, got %v", err)
	}

	out.Reset()
	if err := executeRemoveCLI(false, analyzer, &out, "", "multi"); err != nil {
		t.Fatalf("executeRemoveCLI --label failed: %v", err)
	}
	var cliRespObj struct {
		OK   bool `json:"ok"`
		Data struct {
			Removed []string `json:"removed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &cliRespObj); err != nil || !cliRespObj.OK || len(cliRespObj.Data.Removed) != 2 {
		t.Fatalf("unexpected remove --label output %q (err=%v)", out.String(), err)
	}

	// Worker remove by label + validation
	if _, err := analyzer.Register(context.Background(), engine.AudioSource{
		Data:       []byte("b"),
		SourceName: "ref2",
	}, "wlabel", engine.RegisterOptions{}); err != nil {
		t.Fatalf("Register 2 failed: %v", err)
	}

	input := strings.Join([]string{
		`{"id":"both","op":"remove","signature_id":"x","label":"wlabel"}`,
		`{"id":"none","op":"remove"}`,
		`{"id":"ok","op":"remove","label":"wlabel"}`,
	}, "\n") + "\n"

	out.Reset()
	code, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), &out, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || code != 0 {
		t.Fatalf("runWorkerLoop failed: code=%d err=%v", code, err)
	}

	byID := make(map[string]workerResponse)
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r workerResponse
		_ = json.Unmarshal([]byte(line), &r)
		byID[r.ID] = r
	}
	if byID["both"].Error == nil || byID["both"].Error.Code != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST for both, got %+v", byID["both"])
	}
	if byID["none"].Error == nil || byID["none"].Error.Code != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST for none, got %+v", byID["none"])
	}
	if !byID["ok"].OK {
		t.Fatalf("expected ok=true for worker remove by label, got %+v", byID["ok"])
	}
}

func TestRegisterCLI_AndWorkerWarningsOmittedWhenEmpty(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "cli-worker-warn.json"))
	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	// First registration via CLI: warnings must be omitted.
	var out bytes.Buffer
	if err := executeRegisterCLI(context.Background(), cfg, analyzer, strings.NewReader("audio1"), &out, "first", "0", "-"); err != nil {
		t.Fatalf("first CLI register failed: %v", err)
	}
	if strings.Contains(out.String(), `"warnings"`) {
		t.Fatalf("expected warnings omitted on non-duplicate CLI register, got %s", out.String())
	}

	// Second registration via CLI with same fake fingerprint: warnings must be present.
	out.Reset()
	if err := executeRegisterCLI(context.Background(), cfg, analyzer, strings.NewReader("audio2"), &out, "second", "0", "-"); err != nil {
		t.Fatalf("second CLI register failed: %v", err)
	}
	if !strings.Contains(out.String(), `"WARN_POSSIBLE_DUPLICATE"`) {
		t.Fatalf("expected WARN_POSSIBLE_DUPLICATE in CLI register response, got %s", out.String())
	}

	// Third registration via worker: warnings must be present on workerResponse.
	b64 := base64.StdEncoding.EncodeToString([]byte("audio3"))
	reqLine := fmt.Sprintf(`{"id":"wdup","op":"register","audio_base64":%q,"label":"third"}`+"\n", b64)
	out.Reset()
	code, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(reqLine), &out, analyzer, workerLoopOptions{
		maxConcurrency:  2,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || code != 0 {
		t.Fatalf("runWorkerLoop failed: code=%d err=%v", code, err)
	}
	var resp workerResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("invalid worker JSON %q: %v", out.String(), err)
	}
	if !resp.OK || len(resp.Warnings) != 1 || resp.Warnings[0].Code != engine.WarnPossibleDuplicate {
		t.Fatalf("expected OK=true with WARN_POSSIBLE_DUPLICATE, got %+v", resp)
	}
}

func TestWorkerLoop_RegisterIDPattern(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "worker-idpattern.json"))
	cfg.IDPattern = "startup-{label}-{variant}"
	cfg.DupThreshold = 0

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	b64 := base64.StdEncoding.EncodeToString([]byte("audio-bytes"))
	input := strings.Join([]string{
		fmt.Sprintf(`{"id":"override","op":"register","audio_base64":%q,"label":"x","pitch_shifts":[2,-2,0],"id_pattern":"req-{label}-{variant}"}`, b64),
		fmt.Sprintf(`{"id":"bad","op":"register","audio_base64":%q,"label":"x","id_pattern":"{unknown}"}`, b64),
		fmt.Sprintf(`{"id":"default","op":"register","audio_base64":%q,"label":"y"}`, b64),
	}, "\n") + "\n"

	var out bytes.Buffer
	code, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(input), &out, analyzer, workerLoopOptions{
		maxConcurrency:  1,
		maxInputBytes:   cfg.MaxInputBytes,
		shutdownTimeout: cfg.ShutdownTimeout,
	})
	if err != nil || code != 0 {
		t.Fatalf("runWorkerLoop failed: code=%d err=%v", code, err)
	}

	byID := make(map[string]workerResponse)
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var r workerResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("invalid JSON %q: %v", line, err)
		}
		byID[r.ID] = r
	}

	if !byID["override"].OK {
		t.Fatalf("expected override request to succeed, got %+v", byID["override"])
	}
	rawOverride, _ := json.Marshal(byID["override"].Data)
	for _, want := range []string{"req-x-pitch-p2", "req-x-pitch-m2", "req-x-original"} {
		if !strings.Contains(string(rawOverride), want) {
			t.Fatalf("expected %q in worker register response: %s", want, rawOverride)
		}
	}

	if byID["bad"].OK || byID["bad"].Error == nil || byID["bad"].Error.Code != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for invalid worker id_pattern, got %+v", byID["bad"])
	}

	if !byID["default"].OK {
		t.Fatalf("expected default pattern request to succeed, got %+v", byID["default"])
	}
	rawDefault, _ := json.Marshal(byID["default"].Data)
	if !strings.Contains(string(rawDefault), "startup-y-original") {
		t.Fatalf("expected startup pattern applied when id_pattern omitted, got %s", rawDefault)
	}
}

func TestExportAndImportCLI(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.json")
	jsonlOut := filepath.Join(dir, "exported.jsonl")
	sqliteOut := filepath.Join(dir, "exported.db")
	dstPath := filepath.Join(dir, "dst.json")

	srcCfg := config.Default()
	srcCfg.Stores = config.SingleStore(srcPath)
	srcCfg.DupThreshold = 0
	srcAnalyzer, err := engine.NewWithExtractor(srcCfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor src failed: %v", err)
	}
	defer srcAnalyzer.Close()

	if _, err := srcAnalyzer.Register(context.Background(), engine.AudioSource{Data: []byte("a"), SourceName: "clip"}, "l1", engine.RegisterOptions{
		PitchShiftsSemitones: []float64{-2, 0, 2},
		IDPattern:            "{label}-{variant}",
	}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	// Same path as --store -> ERR_INVALID_INPUT.
	var out bytes.Buffer
	if err := executeExportCLI(false, srcAnalyzer, &out, srcPath, store.FormatJSON, true); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT when --out equals --store, got %v", err)
	}

	// Export to jsonl and sqlite.
	out.Reset()
	if err := executeExportCLI(false, srcAnalyzer, &out, jsonlOut, store.FormatAuto, false); err != nil {
		t.Fatalf("export jsonl failed: %v", err)
	}
	if !strings.Contains(out.String(), `"exported":3`) {
		t.Fatalf("expected exported:3, got %s", out.String())
	}

	// Export again without --overwrite -> ERR_INVALID_INPUT.
	if err := executeExportCLI(false, srcAnalyzer, &out, jsonlOut, store.FormatAuto, false); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT when --out exists without --overwrite, got %v", err)
	}

	out.Reset()
	if err := executeExportCLI(false, srcAnalyzer, &out, sqliteOut, store.FormatSQLite, false); err != nil {
		t.Fatalf("export sqlite failed: %v", err)
	}

	// Import into dstPath with one pre-existing conflicting ID.
	dstCfg := config.Default()
	dstCfg.Stores = config.SingleStore(dstPath)
	dstCfg.DupThreshold = 0
	dstAnalyzer, err := engine.NewWithExtractor(dstCfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor dst failed: %v", err)
	}
	defer dstAnalyzer.Close()

	if _, err := dstAnalyzer.Register(context.Background(), engine.AudioSource{Data: []byte("b"), SourceName: "clip"}, "l1", engine.RegisterOptions{
		PitchShiftsSemitones: []float64{0},
		IDPattern:            "{label}-{variant}", // ID "l1-original" collides with sqliteOut
	}); err != nil {
		t.Fatalf("seed dst failed: %v", err)
	}

	// Missing --in -> ERR_INVALID_INPUT.
	if err := executeImportCLI(false, dstAnalyzer, &out, filepath.Join(dir, "missing.db"), store.FormatAuto, "fail"); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for missing --in, got %v", err)
	}

	// Default on-conflict=fail writes nothing and returns ERR_ID_CONFLICT.
	if err := executeImportCLI(false, dstAnalyzer, &out, sqliteOut, store.FormatAuto, "fail"); serrors.ExtractCode(err) != serrors.CodeIDConflict {
		t.Fatalf("expected ERR_ID_CONFLICT on import --on-conflict fail, got %v", err)
	}
	listedAfterFail, _ := dstAnalyzer.ListSignatures()
	if len(listedAfterFail) != 1 {
		t.Fatalf("expected 1 signature unchanged after failed import, got %d", len(listedAfterFail))
	}

	// on-conflict=skip imports the 2 non-conflicting variants and skips 1.
	out.Reset()
	if err := executeImportCLI(false, dstAnalyzer, &out, sqliteOut, store.FormatAuto, "skip"); err != nil {
		t.Fatalf("import --on-conflict skip failed: %v", err)
	}
	if !strings.Contains(out.String(), `"imported":2,"skipped":1`) {
		t.Fatalf("expected imported:2,skipped:1, got %s", out.String())
	}
}

func TestWorkerLoop_MultiStoreRoutingAndSubset(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Stores = []config.StoreSpec{
		{Name: "alpha", Path: filepath.Join(dir, "alpha.json")},
		{Name: "beta", Path: filepath.Join(dir, "beta.db")},
	}
	cfg.DupThreshold = 0

	analyzer, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}
	defer analyzer.Close()

	b64 := base64.StdEncoding.EncodeToString([]byte("audio"))
	// Run sequential worker phases so register commits before list/analyze,
	// and analyze completes before remove (worker lines within one batch run concurrently).
	batches := []string{
		strings.Join([]string{
			fmt.Sprintf(`{"id":"r1","op":"register","store":"alpha","audio_base64":%q,"label":"in-alpha","id_pattern":"a1"}`, b64),
			fmt.Sprintf(`{"id":"r2","op":"register","store":"beta","audio_base64":%q,"label":"in-beta","id_pattern":"b1"}`, b64),
			fmt.Sprintf(`{"id":"r-nostore","op":"register","audio_base64":%q,"label":"fail"}`, b64),
		}, "\n") + "\n",
		strings.Join([]string{
			`{"id":"l-beta","op":"list","stores":["beta"]}`,
			`{"id":"l-unknown","op":"list","stores":["nope"]}`,
			`{"id":"a-alpha","op":"analyze","file_path":"q.ogg","stores":["alpha"]}`,
			`{"id":"a-unknown","op":"analyze","file_path":"q.ogg","stores":["nope"]}`,
			`{"id":"rm-nostore","op":"remove","signature_id":"a1"}`,
		}, "\n") + "\n",
		`{"id":"rm-alpha","op":"remove","store":"alpha","signature_id":"a1"}` + "\n",
	}

	byID := make(map[string]workerResponse)
	for _, batch := range batches {
		var out bytes.Buffer
		code, err := runWorkerLoop(context.Background(), nil, nil, strings.NewReader(batch), &out, analyzer, workerLoopOptions{
			maxConcurrency:  cfg.MaxConcurrency,
			maxInputBytes:   cfg.MaxInputBytes,
			shutdownTimeout: cfg.ShutdownTimeout,
		})
		if err != nil || code != 0 {
			t.Fatalf("runWorkerLoop failed: code=%d err=%v", code, err)
		}
		for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if line == "" {
				continue
			}
			var r workerResponse
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				t.Fatalf("invalid JSON %q: %v", line, err)
			}
			byID[r.ID] = r
		}
	}

	if !byID["r1"].OK || !byID["r2"].OK || !byID["rm-alpha"].OK {
		t.Fatalf("expected r1, r2, rm-alpha to succeed: r1=%+v r2=%+v rm=%+v", byID["r1"], byID["r2"], byID["rm-alpha"])
	}
	for _, badID := range []string{"r-nostore", "l-unknown", "a-unknown", "rm-nostore"} {
		if byID[badID].OK || byID[badID].Error == nil || byID[badID].Error.Code != serrors.CodeInvalidRequest {
			t.Fatalf("expected ERR_INVALID_REQUEST for %s, got %+v", badID, byID[badID])
		}
	}

	rawListBeta, _ := json.Marshal(byID["l-beta"].Data)
	if !strings.Contains(string(rawListBeta), `"store":"beta"`) || strings.Contains(string(rawListBeta), `"store":"alpha"`) {
		t.Fatalf("expected list stores:[beta] to return only beta entries, got %s", rawListBeta)
	}
	rawAnalyzeAlpha, _ := json.Marshal(byID["a-alpha"].Data)
	if !strings.Contains(string(rawAnalyzeAlpha), `"store":"alpha"`) || strings.Contains(string(rawAnalyzeAlpha), `"in-beta"`) {
		t.Fatalf("expected analyze stores:[alpha] to match only alpha, got %s", rawAnalyzeAlpha)
	}
}

func TestCLI_DuplicateStoreFlagPathAndRegisterTwoStoresErrInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	// Verify --store ./a.json --store a.json triggers ERR_INVALID_CONFIG via bindCommonFlags + engine.New.
	cfg := config.Default()
	fs := flag.NewFlagSet("analyze", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bindCommonFlags(fs, &cfg)
	pA := filepath.Join(dir, "a.json")
	pDotA := filepath.Join(dir, ".", "a.json")
	if err := fs.Parse([]string{"--store", pDotA, "--store", pA}); err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if _, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for duplicate canonical --store paths, got %v", err)
	}

	// Verify runRegister with two distinct stores returns ERR_INVALID_CONFIG.
	cfgTwo := config.Default()
	cfgTwo.Stores = []config.StoreSpec{
		{Name: "s1", Path: filepath.Join(dir, "s1.json")},
		{Name: "s2", Path: filepath.Join(dir, "s2.json")},
	}
	aTwo, err := engine.NewWithExtractor(cfgTwo, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor two stores failed: %v", err)
	}
	defer aTwo.Close()

	var out bytes.Buffer
	if err := executeRegisterCLI(context.Background(), cfgTwo, aTwo, strings.NewReader("audio"), &out, "lbl", "0", "-"); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for CLI register with two stores, got %v", err)
	}
}

func TestExportSQLite_CheckpointNoWALSHMAndReopens(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.db")
	dstPath := filepath.Join(dir, "exported.db")

	cfg := config.Default()
	cfg.Stores = config.SingleStore(srcPath)
	cfg.DupThreshold = 0
	a, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor src failed: %v", err)
	}
	defer a.Close()

	if _, err := a.Register(context.Background(), engine.AudioSource{Data: []byte("audio"), SourceName: "clip"}, "wal-test", engine.RegisterOptions{
		PitchShiftsSemitones: []float64{-2, 0, 2},
	}); err != nil {
		t.Fatalf("Register failed: %v", err)
	}

	var out bytes.Buffer
	if err := executeExportCLI(false, a, &out, dstPath, store.FormatSQLite, false); err != nil {
		t.Fatalf("Export SQLite failed: %v", err)
	}
	for _, sidecar := range []string{dstPath + "-wal", dstPath + "-shm"} {
		if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
			t.Fatalf("exported SQLite destination must not have sidecar %s", sidecar)
		}
	}

	// Verify exported DB opens cleanly in a fresh independent Analyzer instance.
	reopenCfg := config.Default()
	reopenCfg.Stores = config.SingleStore(dstPath)
	reopened, err := engine.NewWithExtractor(reopenCfg, &workerFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("failed to reopen exported SQLite DB: %v", err)
	}
	defer reopened.Close()
	items, err := reopened.ListSignatures()
	if err != nil || len(items) != 3 {
		t.Fatalf("expected 3 signatures in reopened DB, got len=%d err=%v", len(items), err)
	}
}

func TestDoctorCLI_InspectsMultipleStoresWithoutCreatingMissingFiles(t *testing.T) {
	dir := t.TempDir()
	fakeBinDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(fakeBinDir, 0o755); err != nil {
		t.Fatalf("MkdirAll fakeBinDir failed: %v", err)
	}
	makeStub := func(name string) string {
		if runtime.GOOS == "windows" {
			name += ".bat"
		}
		p := filepath.Join(fakeBinDir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatalf("WriteFile stub failed: %v", err)
		}
		return p
	}
	ff := makeStub("ffmpeg")
	fp := makeStub("fpcalc")

	jsonPath := filepath.Join(dir, "a.json")
	jsonlPath := filepath.Join(dir, "b.jsonl")
	sqlitePath := filepath.Join(dir, "c.db")
	missingPath := filepath.Join(dir, "missing.db")

	seed := func(path string, fmt store.Format, n int) {
		s, err := store.NewWithOptionsAndFormat(path, fmt, time.Second)
		if err != nil {
			t.Fatalf("NewWithOptionsAndFormat failed: %v", err)
		}
		defer s.Close()
		var sigs []engine.AudioSource
		_ = sigs
		for i := 0; i < n; i++ {
			cfg := config.Default()
			cfg.Stores = config.SingleStore(path)
			cfg.DupThreshold = 0
			an, err := engine.NewWithExtractor(cfg, &workerFakeExtractor{}, nil)
			if err != nil {
				t.Fatalf("NewWithExtractor failed: %v", err)
			}
			_, err = an.Register(context.Background(), engine.AudioSource{Data: []byte("audio"), SourceName: "x"}, fmtLabel(i), engine.RegisterOptions{})
			_ = an.Close()
			if err != nil {
				t.Fatalf("Register failed: %v", err)
			}
		}
	}
	seed(jsonPath, store.FormatJSON, 2)
	seed(jsonlPath, store.FormatJSONL, 1)
	seed(sqlitePath, store.FormatSQLite, 3)

	cfg := config.Default()
	cfg.FFmpegPath = ff
	cfg.FpcalcPath = fp
	cfg.Stores = []config.StoreSpec{
		{Name: "j", Path: jsonPath},
		{Name: "jl", Path: jsonlPath},
		{Name: "sq", Path: sqlitePath},
		{Name: "miss", Path: missingPath},
	}

	var out bytes.Buffer
	if err := executeDoctorCLI(&cfg, &out); err != nil {
		t.Fatalf("executeDoctorCLI failed: %v", err)
	}
	if _, err := os.Stat(missingPath); !os.IsNotExist(err) {
		t.Fatalf("doctor must not create missing store file %s", missingPath)
	}

	var parsed struct {
		OK   bool `json:"ok"`
		Data struct {
			Stores []struct {
				Name          string `json:"name"`
				Format        string `json:"format"`
				Exists        bool   `json:"exists"`
				Readable      bool   `json:"readable"`
				SchemaVersion *int   `json:"schema_version"`
				Signatures    int    `json:"signatures"`
			} `json:"stores"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid doctor JSON %q: %v", out.String(), err)
	}
	if !parsed.OK || len(parsed.Data.Stores) != 4 {
		t.Fatalf("unexpected doctor response: %+v", parsed)
	}
	got := parsed.Data.Stores
	if got[0].Format != "json" || !got[0].Exists || !got[0].Readable || got[0].SchemaVersion == nil || *got[0].SchemaVersion != 2 || got[0].Signatures != 2 {
		t.Fatalf("unexpected json doctor entry: %+v", got[0])
	}
	if got[1].Format != "jsonl" || !got[1].Exists || !got[1].Readable || got[1].Signatures != 1 {
		t.Fatalf("unexpected jsonl doctor entry: %+v", got[1])
	}
	if got[2].Format != "sqlite" || !got[2].Exists || !got[2].Readable || got[2].SchemaVersion == nil || *got[2].SchemaVersion != 2 || got[2].Signatures != 3 {
		t.Fatalf("unexpected sqlite doctor entry: %+v", got[2])
	}
	if got[3].Format != "sqlite" || got[3].Exists || got[3].Readable || got[3].Signatures != 0 {
		t.Fatalf("unexpected missing store doctor entry: %+v", got[3])
	}

	// Mismatched format (JSON payload in .db file): doctor reports ERR_STORE_IO without modifying or overwriting file.
	badDBDir := t.TempDir()
	badDB := filepath.Join(badDBDir, "wrong.db")
	origContent := []byte(`{"version":2,"signatures":[]}`)
	if err := os.WriteFile(badDB, origContent, 0o644); err != nil {
		t.Fatalf("WriteFile badDB failed: %v", err)
	}
	badCfg := config.Default()
	badCfg.FFmpegPath = ff
	badCfg.FpcalcPath = fp
	badCfg.Stores = config.SingleStore(badDB)
	out.Reset()
	err := executeDoctorCLI(&badCfg, &out)
	if serrors.ExtractCode(err) != serrors.CodeStoreIO {
		t.Fatalf("expected ERR_STORE_IO for JSON payload inside .db file, got %v", err)
	}
	afterContent, err := os.ReadFile(badDB)
	if err != nil || string(afterContent) != string(origContent) {
		t.Fatalf("doctor modified wrong.db content: got %q err=%v", string(afterContent), err)
	}
	for _, sidecar := range []string{badDB + ".lock", badDB + "-wal", badDB + "-shm"} {
		if _, statErr := os.Stat(sidecar); !os.IsNotExist(statErr) {
			t.Fatalf("doctor must not create sidecar %s on format mismatch", sidecar)
		}
	}

	// Non-existent store directory: writable is false, ERR_DEPENDENCY_MISSING returned, directory is NOT created.
	noDir := filepath.Join(dir, "absent-parent", "nested")
	noDirStore := filepath.Join(noDir, "sig.json")
	noDirCfg := config.Default()
	noDirCfg.FFmpegPath = ff
	noDirCfg.FpcalcPath = fp
	noDirCfg.Stores = config.SingleStore(noDirStore)
	noDirData, noDirErr := inspectDoctor(&noDirCfg)
	if serrors.ExtractCode(noDirErr) != serrors.CodeDependencyMissing {
		t.Fatalf("expected ERR_DEPENDENCY_MISSING when store dir is missing, got %v", noDirErr)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "absent-parent")); !os.IsNotExist(statErr) {
		t.Fatalf("doctor must not create missing store directory %s", noDir)
	}
	if noDirData["store_writable"] != false {
		t.Fatalf("expected store_writable=false for missing dir, got %v", noDirData["store_writable"])
	}
	noDirStores := noDirData["stores"].([]map[string]any)
	if noDirStores[0]["writable"] != false || noDirStores[0]["exists"] != false {
		t.Fatalf("expected writable=false and exists=false for missing store dir, got %+v", noDirStores[0])
	}

	// Precedence: missing binary + corrupt store returns ERR_DEPENDENCY_MISSING first.
	bothBadCfg := badCfg
	bothBadCfg.FFmpegPath = filepath.Join(dir, "missing-ffmpeg")
	if _, bothErr := inspectDoctor(&bothBadCfg); serrors.ExtractCode(bothErr) != serrors.CodeDependencyMissing {
		t.Fatalf("expected ERR_DEPENDENCY_MISSING precedence when binary missing and store corrupt, got %v", bothErr)
	}
}

func fmtLabel(i int) string {
	return fmt.Sprintf("lbl-%d", i)
}

func TestCalibrateCLI_ValidationFlags(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "s.json"))

	err := runCalibrate(&cfg, nil, []string{"--negatives", t.TempDir()})
	if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for missing --positives, got %v", err)
	}

	err = runCalibrate(&cfg, nil, []string{"--unknown-flag"})
	if serrors.ExtractCode(err) != serrors.CodeInvalidRequest {
		t.Fatalf("expected ERR_INVALID_REQUEST for unknown calibrate flag, got %v", err)
	}
}

func setBuildUpdateVars(t *testing.T, mode, manager string) {
	t.Helper()
	prevMode, prevManager := updateMode, packageManager
	updateMode, packageManager = mode, manager
	t.Cleanup(func() { updateMode, packageManager = prevMode, prevManager })
}

func TestManagedUpdateError(t *testing.T) {
	cases := []struct {
		mode, manager string
		goos          string
		wantErr       bool
		wantHint      string
	}{
		{mode: "", manager: "", wantErr: false},
		{mode: "self", manager: "homebrew", wantErr: false},
		{mode: "Managed", manager: "homebrew", wantErr: false},
		{mode: "managed", manager: "homebrew", wantErr: true, wantHint: "brew upgrade sonik"},
		{mode: "managed", manager: "scoop", wantErr: true, wantHint: "scoop update sonik"},
		{mode: "managed", manager: "winget", wantErr: true, wantHint: "winget upgrade Irithell.Sonik"},
		{mode: "managed", manager: "termux", wantErr: true, wantHint: "pkg upgrade sonik"},
		{mode: "managed", manager: "aur", wantErr: true, wantHint: "yay -Syu sonik"},
		{mode: "managed", manager: "docker", wantErr: true, wantHint: "docker pull ghcr.io/irithell/sonik"},
		{mode: "managed", manager: "", goos: "windows", wantErr: true, wantHint: "scoop update sonik, or winget upgrade Irithell.Sonik"},
		{mode: "managed", manager: "", goos: "linux", wantErr: true, wantHint: "update it with the package manager that installed it"},
		{mode: "managed", manager: "unknown-pm", goos: "windows", wantErr: true, wantHint: "update it with that package manager"},
	}
	for _, tc := range cases {
		t.Run(tc.mode+"/"+tc.manager+"/"+tc.goos, func(t *testing.T) {
			err := managedUpdateError(tc.mode, tc.manager, tc.goos)
			if !tc.wantErr {
				if err != nil {
					t.Fatalf("expected self-update to be allowed, got %v", err)
				}
				return
			}
			if serrors.ExtractCode(err) != serrors.CodeUpdateManaged || !strings.Contains(err.Error(), tc.wantHint) {
				t.Fatalf("expected %s with hint %q, got %v", serrors.CodeUpdateManaged, tc.wantHint, err)
			}
		})
	}
}

func TestRunUpdate_ManagedBuildRefusesBeforeNetwork(t *testing.T) {
	setBuildUpdateVars(t, "managed", "homebrew")
	// Any network attempt would fail here: no proxy is reachable at this address.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("SONIK_DNS", "127.0.0.1:1")

	for _, check := range []bool{false, true} {
		err := runUpdate(false, check)
		if serrors.ExtractCode(err) != serrors.CodeUpdateManaged {
			t.Fatalf("check=%v: expected %s before any request, got %v", check, serrors.CodeUpdateManaged, err)
		}
	}
}

func TestVersionAndDoctor_UpdateModeFields(t *testing.T) {
	setBuildUpdateVars(t, "", "")
	p := versionPayload()
	if p["update_mode"] != "self" {
		t.Fatalf("expected update_mode self, got %q", p["update_mode"])
	}
	if _, ok := p["package_manager"]; ok {
		t.Fatalf("expected package_manager omitted, got %v", p)
	}

	setBuildUpdateVars(t, "managed", "termux")
	p = versionPayload()
	if p["update_mode"] != "managed" || p["package_manager"] != "termux" {
		t.Fatalf("expected managed/termux, got %v", p)
	}

	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "s.json"))
	data, _ := inspectDoctor(&cfg)
	if data["update_mode"] != "managed" || data["package_manager"] != "termux" {
		t.Fatalf("expected doctor to report managed/termux, got update_mode=%v package_manager=%v", data["update_mode"], data["package_manager"])
	}
}

func TestDownloadBytes_Limit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 16))
	}))
	defer srv.Close()

	data, err := downloadBytes(srv.Client(), srv.URL, 16)
	if err != nil || len(data) != 16 {
		t.Fatalf("expected 16 bytes at the limit, got %d bytes, err %v", len(data), err)
	}
	if _, err := downloadBytes(srv.Client(), srv.URL, 15); err == nil || !strings.Contains(err.Error(), "exceeds 15 bytes") {
		t.Fatalf("expected limit error, got %v", err)
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b   string
		want   int
		wantOK bool
	}{
		{"v0.3.0", "v0.3.0", 0, true},
		{"v0.3.0", "v0.2.4", 1, true},
		{"v0.2.4", "v0.10.0", -1, true},
		{"v1.0.0", "v0.99.99", 1, true},
		{"v0.3.0", "v0.3.0-rc1", 1, true},
		{"v0.3.0-rc1", "v0.3.0", -1, true},
		{"v0.3.0-rc2", "v0.3.0-rc1", 1, true},
		{"v0.3.0-rc1", "v0.2.4", 1, true},
		{"dev", "v0.2.4", 0, false},
		{"v0.2.4", "0.2.4", 0, false},
		{"v0.2", "v0.2.4", 0, false},
		{"v0.2.x", "v0.2.4", 0, false},
	}
	for _, tc := range cases {
		got, ok := compareVersions(tc.a, tc.b)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("compareVersions(%q, %q) = %d, %v; want %d, %v", tc.a, tc.b, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestSkipUpdateReason(t *testing.T) {
	cases := []struct{ installed, latest, want string }{
		{"v0.2.4", "v0.3.0", ""},
		{"v0.3.0-rc1", "v0.3.0", ""},
		{"v0.3.0", "v0.3.0", "up_to_date"},
		{"v0.3.0-rc1", "v0.2.4", "newer_than_latest"},
		{"v0.3.0", "v0.2.4", "newer_than_latest"},
		{"dev", "v0.3.0", "dev_build"},
		{"v0.2.4", "nightly", "unrecognized_latest"},
	}
	for _, tc := range cases {
		if got := skipUpdateReason(tc.installed, tc.latest); got != tc.want {
			t.Errorf("skipUpdateReason(%q, %q) = %q; want %q", tc.installed, tc.latest, got, tc.want)
		}
	}
}

func TestReplaceExecutable_Windows(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "sonik.exe")
	tmp := filepath.Join(dir, ".sonik-update-1")
	mustWrite := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	readFile := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	mustWrite(exe, "current")
	mustWrite(exe+".old", "stale")
	mustWrite(tmp, "new")
	if err := replaceExecutable(tmp, exe, "windows"); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if readFile(exe) != "new" || readFile(exe+".old") != "current" {
		t.Fatalf("expected new binary in place and current one in .old")
	}

	// The new binary is missing, so the second rename fails and the previous one must come back.
	mustWrite(exe, "current")
	if err := replaceExecutable(filepath.Join(dir, "missing"), exe, "windows"); err == nil {
		t.Fatal("expected an error when the new binary cannot be moved")
	}
	if readFile(exe) != "current" {
		t.Fatal("expected the previous executable to be restored")
	}
}

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = prev }()
	fn()
	_ = w.Close()
	out, _ := io.ReadAll(r)
	return string(out)
}

func TestParseFlags_HelpListsFlags(t *testing.T) {
	cfg := config.Default()
	var err error
	out := captureStdout(t, func() {
		err = runVersion(&cfg, []string{"-h"})
	})
	if !errors.Is(err, errHelpShown) {
		t.Fatalf("expected errHelpShown, got %v", err)
	}
	if !strings.Contains(out, "  -store ") || !strings.Contains(out, "  -pretty") {
		t.Fatalf("expected the flags of the command on stdout, got %q", out)
	}
}

func TestRunUpdateCLI_ParsesBeforeNetwork(t *testing.T) {
	setBuildUpdateVars(t, "", "")
	// Any network attempt would fail here: no proxy is reachable at this address.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("SONIK_DNS", "127.0.0.1:1")

	cfg := config.Default()
	var err error
	out := captureStdout(t, func() { err = runUpdateCLI(&cfg, []string{"-h"}) })
	if !errors.Is(err, errHelpShown) || !strings.Contains(out, "-pretty") {
		t.Fatalf("expected -h to print the update flags without updating, got err=%v out=%q", err, out)
	}
	for _, args := range [][]string{{"--bogus"}, {"extra"}} {
		err := runUpdateCLI(&cfg, args)
		if serrors.ExtractCode(err) != serrors.CodeInvalidRequest || strings.Contains(err.Error(), "release") {
			t.Fatalf("args %v: expected a flag error before any request, got %v", args, err)
		}
	}
}
