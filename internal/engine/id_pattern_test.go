package engine

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
)

func TestIDPattern_AllPlaceholdersAndEscapes(t *testing.T) {
	fixedTime := time.Date(2026, 11, 28, 9, 5, 7, 123000000, time.UTC)
	fixedRand := bytes.Repeat([]byte{0xab, 0xcd, 0xef, 0x01}, 32)
	fp := []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	fullHash := fingerprintHashHex(fp)

	cases := []struct {
		name     string
		pattern  string
		label    string
		variant  string
		filename string
		want     string
		wantRe   string
	}{
		{"rand default", "{rand}", "a", "original", "f", "", `^[0-9a-f]{32}$`},
		{"rand:6", "{rand:6}", "a", "original", "f", "abcdef", ""},
		{"uuid", "{uuid}", "a", "original", "f", "", `^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`},
		{"hash default", "{hash}", "a", "original", "f", fullHash[:16], ""},
		{"hash:8", "{hash:8}", "a", "original", "f", fullHash[:8], ""},
		{"label latin1", "{label}", "Alerta Sonoro Ção", "original", "f", "alerta-sonoro-cao", ""},
		{"label empty slug", "{label}", "!!!", "original", "f", "unnamed", ""},
		{"variant", "{variant}", "a", "pitch:-2", "f", "pitch-m2", ""},
		{"filename", "{filename}", "a", "original", "a+b-c", "a-b-c", ""},
		{"year", "{year}", "a", "original", "f", "2026", ""},
		{"month", "{month}", "a", "original", "f", "11", ""},
		{"day", "{day}", "a", "original", "f", "28", ""},
		{"hour", "{hour}", "a", "original", "f", "09", ""},
		{"minute", "{minute}", "a", "original", "f", "05", ""},
		{"second", "{second}", "a", "original", "f", "07", ""},
		{"date", "{date}", "a", "original", "f", "20261128", ""},
		{"time", "{time}", "a", "original", "f", "090507", ""},
		{"datetime", "{datetime}", "a", "original", "f", "20261128T090507Z", ""},
		{"unix", "{unix}", "a", "original", "f", fmt.Sprintf("%d", fixedTime.Unix()), ""},
		{"unix_ms", "{unix_ms}", "a", "original", "f", fmt.Sprintf("%d", fixedTime.UnixMilli()), ""},
		{"literal braces allowed inside valid id? no, test compile+expand", "pre-{{{label}}}-post", "x", "original", "f", "", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmpl, err := compileIDPattern(tc.pattern)
			if err != nil {
				t.Fatalf("compileIDPattern(%q) failed: %v", tc.pattern, err)
			}
			got, err := tmpl.expand(idExpandInput{
				Label:       tc.label,
				Variant:     tc.variant,
				Filename:    tc.filename,
				Fingerprint: fp,
				Now:         fixedTime,
				RandReader:  bytes.NewReader(fixedRand),
			})
			if tc.pattern == "pre-{{{label}}}-post" {
				// '{' and '}' are not in ^[A-Za-z0-9._-]{1,128}$, so post-expansion validation rejects them.
				if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
					t.Fatalf("expected ERR_INVALID_CONFIG for expanded literal braces, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expand failed: %v", err)
			}
			if tc.want != "" && got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
			if tc.wantRe != "" {
				if !regexp.MustCompile(tc.wantRe).MatchString(got) {
					t.Fatalf("got %q, did not match %s", got, tc.wantRe)
				}
			}
		})
	}
}

func TestIDPattern_ValidationErrors(t *testing.T) {
	badPatterns := []string{
		"",
		"{}",
		"{unknown}",
		"{rand:0}",
		"{rand:33}",
		"{rand:abc}",
		"{hash:0}",
		"{hash:65}",
		"{uuid:4}",
		"{label:5}",
		"{unclosed",
		"unopened}",
		"bad/slash-{label}",
	}

	for _, pat := range badPatterns {
		t.Run(pat, func(t *testing.T) {
			tmpl, err := compileIDPattern(pat)
			if err == nil {
				_, err = tmpl.expand(idExpandInput{
					Label:       "ok",
					Variant:     "original",
					Filename:    "f",
					Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
					Now:         time.Unix(1700000000, 0),
				})
			}
			if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
				t.Fatalf("expected ERR_INVALID_CONFIG for %q, got %v", pat, err)
			}
		})
	}

	// Length > 128 must fail with ERR_INVALID_CONFIG.
	tmpl, err := compileIDPattern(strings.Repeat("a", 129))
	if err != nil {
		t.Fatalf("unexpected compile error: %v", err)
	}
	_, err = tmpl.expand(idExpandInput{Label: "x", Variant: "original", Filename: "f"})
	if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for >128 char ID, got %v", err)
	}
}

func TestRegister_ClockOnceAndConflictsAndRandomRetry(t *testing.T) {
	fixedTime := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	t.Run("same clock instant across variants", func(t *testing.T) {
		cfg := config.Default()
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "clock.json"))
		a, err := NewWithExtractor(cfg, &fakeExtractor{
			fpBytes: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
		}, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}
		calls := 0
		a.SetClock(func() time.Time {
			calls++
			return fixedTime.Add(time.Duration(calls) * time.Minute)
		})

		sigs, err := a.Register(context.Background(), AudioSource{
			Data:       []byte("audio"),
			SourceName: "clip",
		}, "Alerta Ção", RegisterOptions{
			PitchShiftsSemitones: []float64{-2, 0, 2},
			IDPattern:            "{unix}-{label}-{variant}",
		})
		if err != nil {
			t.Fatalf("Register failed: %v", err)
		}
		if calls != 1 {
			t.Fatalf("expected clock read once per register call, got %d", calls)
		}
		if len(sigs) != 3 {
			t.Fatalf("expected 3 variants, got %d", len(sigs))
		}
		for _, s := range sigs {
			if s.CreatedAt != sigs[0].CreatedAt {
				t.Fatalf("created_at mismatch across variants: %q vs %q", s.CreatedAt, sigs[0].CreatedAt)
			}
		}
	})

	t.Run("in-call duplicate writes nothing and suggests variant", func(t *testing.T) {
		cfg := config.Default()
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "incall-dup.json"))
		a, err := NewWithExtractor(cfg, &fakeExtractor{
			fpBytes: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
		}, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}

		_, err = a.Register(context.Background(), AudioSource{
			Data:       []byte("audio"),
			SourceName: "clip",
		}, "dup", RegisterOptions{
			PitchShiftsSemitones: []float64{0, 2},
			IDPattern:            "{label}",
		})
		if serrors.ExtractCode(err) != serrors.CodeIDConflict {
			t.Fatalf("expected ERR_ID_CONFLICT, got %v", err)
		}
		if !strings.Contains(err.Error(), "{variant}") {
			t.Fatalf("expected {variant} suggestion in error, got %q", err.Error())
		}
		listed, listErr := a.ListSignatures()
		if listErr != nil || len(listed) != 0 {
			t.Fatalf("expected 0 signatures written on conflict, got len=%d err=%v", len(listed), listErr)
		}
	})

	t.Run("store conflict writes nothing", func(t *testing.T) {
		cfg := config.Default()
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "store-dup.json"))
		a, err := NewWithExtractor(cfg, &fakeExtractor{
			fpBytes: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
		}, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}

		if _, err := a.Register(context.Background(), AudioSource{Data: []byte("audio"), SourceName: "clip"}, "first", RegisterOptions{
			IDPattern: "fixed-{variant}",
		}); err != nil {
			t.Fatalf("initial register failed: %v", err)
		}

		_, err = a.Register(context.Background(), AudioSource{Data: []byte("audio"), SourceName: "clip"}, "second", RegisterOptions{
			PitchShiftsSemitones: []float64{2, 0}, // 2 is new, 0 collides with fixed-original
			IDPattern:            "fixed-{variant}",
		})
		if serrors.ExtractCode(err) != serrors.CodeIDConflict {
			t.Fatalf("expected ERR_ID_CONFLICT, got %v", err)
		}
		listed, _ := a.ListSignatures()
		if len(listed) != 1 {
			t.Fatalf("expected atomic rollback (still 1 signature), got %d", len(listed))
		}
	})

	t.Run("random retry succeeds after two collisions", func(t *testing.T) {
		cfg := config.Default()
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "retry.json"))
		a, err := NewWithExtractor(cfg, &fakeExtractor{
			fpBytes: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
		}, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}

		// First registration consumes 0x11, 0x22, 0x33 -> "112233"
		b1, _ := hex.DecodeString("112233")
		a.SetRandReader(bytes.NewReader(b1))
		if _, err := a.Register(context.Background(), AudioSource{Data: []byte("a"), SourceName: "c"}, "l1", RegisterOptions{
			IDPattern: "{rand:6}",
		}); err != nil {
			t.Fatalf("first register failed: %v", err)
		}

		// Second registration collides twice ("112233", "112233"), succeeds on 3rd ("445566").
		b2, _ := hex.DecodeString("112233112233445566")
		a.SetRandReader(bytes.NewReader(b2))
		sigs, err := a.Register(context.Background(), AudioSource{Data: []byte("a"), SourceName: "c"}, "l2", RegisterOptions{
			IDPattern: "{rand:6}",
		})
		if err != nil {
			t.Fatalf("expected retry to succeed on 3rd attempt, got %v", err)
		}
		if sigs[0].ID != "445566" {
			t.Fatalf("expected ID 445566 after 2 retries, got %q", sigs[0].ID)
		}
	})
}

func TestRegister_MultiprocessIDConflict(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "mp-conflict.json")

	var wg sync.WaitGroup
	errs := make([]error, 2)
	outputs := make([]string, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=TestEngineHelperProcess")
			cmd.Env = append(os.Environ(),
				"SONIK_ENGINE_HELPER=1",
				"SONIK_HELPER_STORE="+storePath,
				fmt.Sprintf("SONIK_HELPER_LABEL=proc-%d", idx),
			)
			out, err := cmd.CombinedOutput()
			errs[idx] = err
			outputs[idx] = string(out)
		}(i)
	}
	wg.Wait()

	winners := 0
	conflicts := 0
	for i := 0; i < 2; i++ {
		if errs[i] == nil {
			winners++
		} else if strings.Contains(outputs[i], string(serrors.CodeIDConflict)) {
			conflicts++
		} else {
			t.Fatalf("process %d failed unexpectedly: err=%v out=%s", i, errs[i], outputs[i])
		}
	}
	if winners != 1 || conflicts != 1 {
		t.Fatalf("expected 1 winner and 1 ERR_ID_CONFLICT, got winners=%d conflicts=%d (out0=%q out1=%q)", winners, conflicts, outputs[0], outputs[1])
	}

	cfg := config.Default()
	cfg.Stores = config.SingleStore(storePath)
	a, err := NewWithExtractor(cfg, &fakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}
	listed, err := a.ListSignatures()
	if err != nil {
		t.Fatalf("ListSignatures failed: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 signatures from winner only, got %d", len(listed))
	}
	if listed[0].Label != listed[1].Label {
		t.Fatalf("expected both signatures from the winning process, got %q and %q", listed[0].Label, listed[1].Label)
	}
}

func TestEngineHelperProcess(t *testing.T) {
	if os.Getenv("SONIK_ENGINE_HELPER") != "1" {
		return
	}
	cfg := config.Default()
	cfg.Stores = config.SingleStore(os.Getenv("SONIK_HELPER_STORE"))
	a, err := NewWithExtractor(cfg, &fakeExtractor{
		fpBytes: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
	}, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	_, err = a.Register(context.Background(), AudioSource{
		Data:       []byte("audio"),
		SourceName: "shared",
	}, os.Getenv("SONIK_HELPER_LABEL"), RegisterOptions{
		PitchShiftsSemitones: []float64{0, 2},
		IDPattern:            "shared-{variant}",
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestSanitizeVariantAndFilename_TableAndInjectivity(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"original", "original"},
		{"pitch:+2", "pitch-p2"},
		{"pitch:-2", "pitch-m2"},
		{"pitch:+2.5", "pitch-p2.5"},
		{"pitch:-0.5", "pitch-m0.5"},
		{"tempo:1.15", "tempo-1.15"},
		{"pitch:+2+tempo:1.15", "pitch-p2_tempo-1.15"},
	}
	for _, tc := range cases {
		t.Run(tc.input, func(t *testing.T) {
			if got := sanitizeVariantToken(tc.input); got != tc.want {
				t.Fatalf("sanitizeVariantToken(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}

	// Injectivity across ±2, ±2.5, ±0.5, and original.
	variants := []string{"original", "pitch:+2", "pitch:-2", "pitch:+2.5", "pitch:-2.5", "pitch:+0.5", "pitch:-0.5"}
	seen := make(map[string]string, len(variants))
	for _, v := range variants {
		out := sanitizeVariantToken(v)
		if prev, exists := seen[out]; exists {
			t.Fatalf("collision between %q and %q -> %q", prev, v, out)
		}
		seen[out] = v
	}

	// {filename} retains general sanitization rule.
	if got := sanitizeFilenameToken(SourceNameFromPath("a+b-c.ogg")); got != "a-b-c" {
		t.Fatalf("expected a-b-c for {filename}, got %q", got)
	}
}

func TestRegister_IDPatternVariantSignedPitch(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "signed-pitch.json"))
	a, err := NewWithExtractor(cfg, &fakeExtractor{
		fpBytes: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10},
	}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	sigs, err := a.Register(context.Background(), AudioSource{
		Data:       []byte("audio"),
		SourceName: "clip",
	}, "x", RegisterOptions{
		PitchShiftsSemitones: []float64{2, -2, 0},
		IDPattern:            "{label}-{variant}",
	})
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	if len(sigs) != 3 {
		t.Fatalf("expected 3 signatures, got %d", len(sigs))
	}
	gotIDs := []string{sigs[0].ID, sigs[1].ID, sigs[2].ID}
	wantIDs := []string{"x-pitch-p2", "x-pitch-m2", "x-original"}
	for i := range wantIDs {
		if gotIDs[i] != wantIDs[i] {
			t.Fatalf("sig[%d].ID = %q, want %q (all=%v)", i, gotIDs[i], wantIDs[i], gotIDs)
		}
	}
}
