package engine

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Irithell/sonik/internal/audio"
	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
)

type fakeExtractor struct {
	fpByPath map[string][]uint32
	fpBytes  []uint32
}

func (f *fakeExtractor) ExtractFromFile(_ context.Context, filePath string) (audio.Features, error) {
	fp := f.fpByPath[filePath]
	return audio.Features{
		Metadata: audio.Metadata{
			AnalyzedDurationSeconds: 5.0,
			SizeBytes:               1000,
			SampleRate:              16000,
			Channels:                1,
		},
		Fingerprint: fp,
	}, nil
}

func (f *fakeExtractor) ExtractFromBytes(_ context.Context, _ []byte) (audio.Features, error) {
	return audio.Features{
		Metadata: audio.Metadata{
			AnalyzedDurationSeconds: 5.0,
			SizeBytes:               500,
			SampleRate:              16000,
			Channels:                1,
		},
		Fingerprint: f.fpBytes,
	}, nil
}

func (f *fakeExtractor) ExtractPitchShiftedFromFile(_ context.Context, filePath string, semitones float64) ([]uint32, error) {
	base := f.fpByPath[filePath]
	shifted := make([]uint32, len(base))
	for i, v := range base {
		shifted[i] = v ^ uint32(int(semitones)+100)
	}
	return shifted, nil
}

func (f *fakeExtractor) ExtractPitchShiftedFromBytes(_ context.Context, _ []byte, semitones float64) ([]uint32, error) {
	shifted := make([]uint32, len(f.fpBytes))
	for i, v := range f.fpBytes {
		shifted[i] = v ^ uint32(int(semitones)+100)
	}
	return shifted, nil
}

func TestAnalyzer_RegisterAnalyzeListRemove(t *testing.T) {
	cfg := config.Default()
	cfg.StorePath = filepath.Join(t.TempDir(), "signatures.json")

	baseFP := []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	fake := &fakeExtractor{
		fpByPath: map[string][]uint32{
			"ref.ogg":   baseFP,
			"short.ogg": {1, 2, 3},
		},
		fpBytes: baseFP,
	}

	analyzer, err := NewWithExtractor(cfg, fake, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	if _, shortErr := analyzer.RegisterFile(context.Background(), "short.ogg", "short", RegisterOptions{}); serrors.ExtractCode(shortErr) != serrors.CodeFingerprintTooShort {
		t.Fatalf("expected ERR_FINGERPRINT_TOO_SHORT, got %v", shortErr)
	}

	created, err := analyzer.RegisterFile(context.Background(), "ref.ogg", "alert", RegisterOptions{
		PitchShiftsSemitones: []float64{-2, 0, 2},
	})
	if err != nil {
		t.Fatalf("RegisterFile failed: %v", err)
	}
	if len(created) != 3 {
		t.Fatalf("expected 3 variants, got %d", len(created))
	}

	resFile, err := analyzer.AnalyzeFile(context.Background(), "ref.ogg", 5)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if !resFile.HasSufficientFingerprint || resFile.TopMatch == nil || resFile.TopMatch.Similarity != 1.0 {
		t.Fatalf("expected exact match on AnalyzeFile, got %+v", resFile)
	}

	resBytes, err := analyzer.AnalyzeBytes(context.Background(), []byte{1, 2, 3}, 5)
	if err != nil {
		t.Fatalf("AnalyzeBytes failed: %v", err)
	}
	if resBytes.TopMatch == nil || resBytes.TopMatch.Label != "alert" {
		t.Fatalf("expected label alert on AnalyzeBytes, got %+v", resBytes.TopMatch)
	}

	listed, err := analyzer.ListSignatures()
	if err != nil || len(listed) != 3 {
		t.Fatalf("expected 3 listed signatures, got %d (err=%v)", len(listed), err)
	}

	if err := analyzer.RemoveSignature(created[0].ID); err != nil {
		t.Fatalf("RemoveSignature failed: %v", err)
	}
}

func TestNew_InvalidConfigReturnsErrInvalidConfig(t *testing.T) {
	cfg := config.Default()
	cfg.MaxConcurrency = 0

	_, err := New(cfg, nil)
	if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG, got %v", err)
	}
}

func TestNew_NegativeLockTimeoutReturnsErrInvalidConfig(t *testing.T) {
	cfg := config.Default()
	cfg.LockTimeout = -time.Millisecond

	_, err := New(cfg, nil)
	if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG, got %v", err)
	}
}

func TestSourceNameFromPath_AndRegisterFromBytes(t *testing.T) {
	if got := SourceNameFromPath("/tmp/dir/my-sound.ogg"); got != "my-sound" {
		t.Fatalf("expected my-sound, got %q", got)
	}
	if got := SourceNameFromPath("plain"); got != "plain" {
		t.Fatalf("expected plain, got %q", got)
	}

	cfg := config.Default()
	cfg.StorePath = filepath.Join(t.TempDir(), "bytes-reg.json")
	fake := &fakeExtractor{
		fpBytes: []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100},
	}
	analyzer, err := NewWithExtractor(cfg, fake, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	created, err := analyzer.Register(context.Background(), AudioSource{
		Data:       []byte("fake-opus-bytes"),
		SourceName: "buffer",
	}, "buf-label", RegisterOptions{
		PitchShiftsSemitones: []float64{-2, 0, 2},
	})
	if err != nil {
		t.Fatalf("Register from bytes failed: %v", err)
	}
	if len(created) != 3 {
		t.Fatalf("expected 3 variants, got %d", len(created))
	}
}

func TestRegisterWithWarnings_DuplicateDetection(t *testing.T) {
	sharedFP := []uint32{10, 20, 30, 40, 50, 60, 70, 80, 90, 100}
	unrelatedFP := []uint32{0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555}

	t.Run("variants of same call do not warn each other and duplicate warns while still writing", func(t *testing.T) {
		cfg := config.Default()
		cfg.StorePath = filepath.Join(t.TempDir(), "dup-warn.json")
		fake := &fakeExtractor{fpBytes: sharedFP}
		a, err := NewWithExtractor(cfg, fake, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}

		// Register 3 variants into empty store: must produce 0 warnings.
		created1, w1, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("a"), SourceName: "a"}, "first", RegisterOptions{
			PitchShiftsSemitones: []float64{-2, 0, 2},
		})
		if err != nil || len(created1) != 3 || len(w1) != 0 {
			t.Fatalf("expected 3 created and 0 warnings on first call, got len=%d warnings=%+v err=%v", len(created1), w1, err)
		}

		// Register duplicate audio: must warn and still write.
		created2, w2, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("b"), SourceName: "b"}, "second", RegisterOptions{})
		if err != nil || len(created2) != 1 {
			t.Fatalf("expected duplicate register to succeed, got len=%d err=%v", len(created2), err)
		}
		if len(w2) != 1 || w2[0].Code != WarnPossibleDuplicate || w2[0].Label != "first" || w2[0].Similarity < cfg.DupThreshold {
			t.Fatalf("expected WARN_POSSIBLE_DUPLICATE referencing first, got %+v", w2)
		}
		listed, _ := a.ListSignatures()
		if len(listed) != 4 {
			t.Fatalf("expected 4 total signatures persisted, got %d", len(listed))
		}
	})

	t.Run("threshold 0 disables warning", func(t *testing.T) {
		cfg := config.Default()
		cfg.StorePath = filepath.Join(t.TempDir(), "dup-zero.json")
		cfg.DupThreshold = 0
		a, err := NewWithExtractor(cfg, &fakeExtractor{fpBytes: sharedFP}, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}
		if _, _, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("a"), SourceName: "a"}, "first", RegisterOptions{}); err != nil {
			t.Fatalf("first register failed: %v", err)
		}
		_, w, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("b"), SourceName: "b"}, "second", RegisterOptions{})
		if err != nil || len(w) != 0 {
			t.Fatalf("expected 0 warnings when DupThreshold=0, got warnings=%+v err=%v", w, err)
		}
	})

	t.Run("unrelated audio produces no warning", func(t *testing.T) {
		cfg := config.Default()
		cfg.StorePath = filepath.Join(t.TempDir(), "dup-unrelated.json")
		fake := &fakeExtractor{fpBytes: sharedFP}
		a, err := NewWithExtractor(cfg, fake, nil)
		if err != nil {
			t.Fatalf("NewWithExtractor failed: %v", err)
		}
		if _, _, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("a"), SourceName: "a"}, "first", RegisterOptions{}); err != nil {
			t.Fatalf("first register failed: %v", err)
		}
		fake.fpBytes = unrelatedFP
		_, w, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("b"), SourceName: "b"}, "unrelated", RegisterOptions{})
		if err != nil || len(w) != 0 {
			t.Fatalf("expected 0 warnings for unrelated audio, got warnings=%+v err=%v", w, err)
		}
	})
}
