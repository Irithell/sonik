package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Irithell/sonik/internal/audio"
	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
	"github.com/Irithell/sonik/internal/store"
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
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "signatures.json"))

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

func TestAnalyzer_SilentAudioIsInsufficient(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "signatures.json"))

	silence := make([]uint32, 50)
	for i := range silence {
		silence[i] = 627964279 // fpcalc output for every frame of digital silence
	}
	fake := &fakeExtractor{
		fpByPath: map[string][]uint32{
			"ref.ogg":    {10, 20, 30, 40, 50, 60, 70, 80, 90, 100},
			"silent.ogg": silence,
		},
		fpBytes: silence,
	}
	a, err := NewWithExtractor(cfg, fake, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}
	defer a.Close()

	if _, err := a.RegisterFile(context.Background(), "silent.ogg", "silent", RegisterOptions{}); serrors.ExtractCode(err) != serrors.CodeFingerprintTooShort {
		t.Fatalf("expected ERR_FINGERPRINT_TOO_SHORT for silent reference, got %v", err)
	}
	if _, err := a.RegisterFile(context.Background(), "ref.ogg", "alert", RegisterOptions{}); err != nil {
		t.Fatalf("RegisterFile failed: %v", err)
	}

	res, err := a.AnalyzeBytes(context.Background(), []byte("q"), 5)
	if err != nil {
		t.Fatalf("AnalyzeBytes failed: %v", err)
	}
	if res.HasSufficientFingerprint || res.TopMatch != nil || res.FingerprintFrames != len(silence) {
		t.Fatalf("expected insufficient fingerprint and no match for silent query, got %+v", res)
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
	if got := SourceNameFromPath(filepath.Join("tmp", "dir", "my-sound.ogg")); got != "my-sound" {
		t.Fatalf("expected my-sound, got %q", got)
	}
	if got := SourceNameFromPath("plain"); got != "plain" {
		t.Fatalf("expected plain, got %q", got)
	}

	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "bytes-reg.json"))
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
	// Multiples of 0x9e3779b9: bits balanced enough not to trigger WARN_LOW_INFORMATION_REFERENCE.
	sharedFP := []uint32{0x9e3779b9, 0x3c6ef372, 0xdaa66d2b, 0x78dde6e4, 0x1715609d, 0xb54cda56, 0x5384540f, 0xf1bbcdc8, 0x8ff34781, 0x2e2ac13a}
	unrelatedFP := []uint32{0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555, 0xaaaaaaaa, 0x55555555}

	t.Run("variants of same call do not warn each other and duplicate warns while still writing", func(t *testing.T) {
		cfg := config.Default()
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "dup-warn.json"))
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
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "dup-zero.json"))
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
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "dup-unrelated.json"))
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

func TestMultiStore_UnionMarginOutsideTopKReloadAndNoStoreLeak(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "main.json")
	sqlitePath := filepath.Join(dir, "extra.db")

	queryFP := make([]uint32, 16) // distinct frames: repeated frames are not compared
	for i := range queryFP {
		queryFP[i] = uint32(i) << 16
	}
	sameLabelFP2 := make([]uint32, 16)
	for i := range sameLabelFP2 {
		sameLabelFP2[i] = queryFP[i] ^ 1 // 1 bit diff per frame -> similarity = 1 - 1/32 = 0.9688
	}
	otherLabelFP := make([]uint32, 16)
	for i := range otherLabelFP {
		otherLabelFP[i] = queryFP[i] ^ 0x0f // 4 bits diff per frame = 64/512 = 0.8750
	}

	// Seed JSON store ("main") with 2 signatures of label "hit" (one exact, one 1-bit off)
	sJSON, err := store.NewWithOptionsAndFormat(jsonPath, store.FormatJSON, time.Second)
	if err != nil {
		t.Fatalf("open json store failed: %v", err)
	}
	if err := sJSON.AddBatch([]fingerprint.Signature{
		{ID: "hit-1", Label: "hit", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: queryFP},
	}); err != nil {
		t.Fatalf("seed json failed: %v", err)
	}
	_ = sJSON.Close()

	// Seed SQLite store ("extra") with a second "hit" signature AND an "other" signature (which will rank #3, outside top_k=2).
	sDB, err := store.NewWithOptionsAndFormat(sqlitePath, store.FormatSQLite, time.Second)
	if err != nil {
		t.Fatalf("open sqlite store failed: %v", err)
	}
	if err := sDB.AddBatch([]fingerprint.Signature{
		{ID: "hit-2", Label: "hit", Variant: "pitch:+2", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: sameLabelFP2},
		{ID: "other-1", Label: "other", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: otherLabelFP},
	}); err != nil {
		t.Fatalf("seed sqlite failed: %v", err)
	}
	defer sDB.Close()

	cfg := config.Default()
	cfg.Stores = []config.StoreSpec{
		{Name: "main", Path: jsonPath},
		{Name: "extra", Path: sqlitePath},
	}
	cfg.TopK = 2 // top 2 are both "hit" across json and sqlite; "other" is #3!
	a, err := NewWithExtractor(cfg, &fakeExtractor{fpBytes: queryFP}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}
	defer a.Close()

	res, err := a.AnalyzeBytes(context.Background(), []byte("q"), 2)
	if err != nil {
		t.Fatalf("AnalyzeBytes failed: %v", err)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("expected 2 global matches, got %d", len(res.Matches))
	}
	if res.TopMatch == nil || res.TopMatch.Store != "main" || res.Matches[1].Store != "extra" {
		t.Fatalf("expected union across main and extra stores, got top=%+v matches=%+v", res.TopMatch, res.Matches)
	}
	// Margin must be 1.0 - 0.875 = 0.125 (computed from "other-1" outside top_k=2, and "hit-2" across extra did NOT shrink margin).
	if m := res.Signals.DistinctLabelMargin; m == nil || *m != 0.125 {
		t.Fatalf("expected distinct_label_margin=0.125 from #3 outside top_k, got %v", m)
	}

	// Single-store operations with 2 stores must return ERR_INVALID_CONFIG.
	if _, err := a.Register(context.Background(), AudioSource{Data: []byte("a"), SourceName: "a"}, "x", RegisterOptions{}); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for Register with 2 stores, got %v", err)
	}
	if err := a.RemoveSignature("hit-1"); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for RemoveSignature with 2 stores, got %v", err)
	}
	if _, err := a.RemoveByLabel("hit"); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for RemoveByLabel with 2 stores, got %v", err)
	}
	if _, err := a.Export(filepath.Join(dir, "out.json"), store.FormatJSON, true); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for Export with 2 stores, got %v", err)
	}
	if _, _, err := a.Import(jsonPath, store.FormatJSON, "fail"); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for Import with 2 stores, got %v", err)
	}

	// External update to only one store ("extra") must reload without affecting "main".
	if err := sDB.AddBatch([]fingerprint.Signature{
		{ID: "new-db", Label: "fresh", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: queryFP},
	}); err != nil {
		t.Fatalf("external write to sqlite failed: %v", err)
	}
	listed, err := a.ListEntries(nil)
	if err != nil {
		t.Fatalf("ListEntries failed: %v", err)
	}
	foundFresh := false
	for _, entry := range listed {
		if entry.Store == "" {
			t.Fatalf("expected ListEntry.Store populated, got %+v", entry)
		}
		if entry.ID == "new-db" && entry.Store == "extra" {
			foundFresh = true
		}
	}
	if !foundFresh || len(listed) != 4 {
		t.Fatalf("expected reload of extra store to yield 4 entries including new-db, got len=%d", len(listed))
	}

	// Verify saved JSON store and Register output never contain "store" field.
	rawJSONFile, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("ReadFile jsonPath failed: %v", err)
	}
	if strings.Contains(string(rawJSONFile), `"store"`) {
		t.Fatalf("stored JSON file must not contain store field:\n%s", string(rawJSONFile))
	}
	regCfg := config.Default()
	regCfg.Stores = config.SingleStore(filepath.Join(dir, "single-reg.json"))
	regCfg.DupThreshold = 0
	regA, err := NewWithExtractor(regCfg, &fakeExtractor{fpBytes: queryFP}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor single failed: %v", err)
	}
	defer regA.Close()
	created, err := regA.Register(context.Background(), AudioSource{Data: []byte("a"), SourceName: "a"}, "clean", RegisterOptions{})
	if err != nil {
		t.Fatalf("Register single failed: %v", err)
	}
	regOut, _ := json.Marshal(created)
	if strings.Contains(string(regOut), `"store"`) {
		t.Fatalf("Register output must not contain store field: %s", regOut)
	}
}

func TestAnalyze_DistinctLabelMarginJSON(t *testing.T) {
	queryFP := []uint32{11, 22, 33, 44, 55, 66, 77, 88, 99, 110, 121, 132}
	otherFP := make([]uint32, len(queryFP))
	for i, v := range queryFP {
		otherFP[i] = v ^ 0xffff
	}

	cases := []struct {
		name string
		sigs []fingerprint.Signature
		want string
	}{
		{
			name: "single label",
			sigs: []fingerprint.Signature{
				{ID: "hit-1", Label: "hit", Variant: "original", CreatedAt: "2026-12-02T00:00:00Z", Fingerprint: queryFP},
				{ID: "hit-2", Label: "hit", Variant: "pitch:+2", CreatedAt: "2026-12-02T00:00:00Z", Fingerprint: otherFP},
			},
			want: `"distinct_label_margin":null`,
		},
		{
			name: "two labels",
			sigs: []fingerprint.Signature{
				{ID: "hit-1", Label: "hit", Variant: "original", CreatedAt: "2026-12-02T00:00:00Z", Fingerprint: queryFP},
				{ID: "other-1", Label: "other", Variant: "original", CreatedAt: "2026-12-02T00:00:00Z", Fingerprint: otherFP},
			},
			want: `"distinct_label_margin":0.3665`, // 1.0 - 0.6335 (best "other" alignment)
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			storePath := filepath.Join(t.TempDir(), "s.json")
			s, err := store.NewWithOptionsAndFormat(storePath, store.FormatJSON, time.Second)
			if err != nil {
				t.Fatalf("open store failed: %v", err)
			}
			if err := s.AddBatch(tc.sigs); err != nil {
				t.Fatalf("seed store failed: %v", err)
			}
			_ = s.Close()

			cfg := config.Default()
			cfg.Stores = []config.StoreSpec{{Name: "main", Path: storePath}}
			a, err := NewWithExtractor(cfg, &fakeExtractor{fpBytes: queryFP}, nil)
			if err != nil {
				t.Fatalf("NewWithExtractor failed: %v", err)
			}
			defer a.Close()

			res, err := a.AnalyzeBytes(context.Background(), []byte("q"), 5)
			if err != nil {
				t.Fatalf("AnalyzeBytes failed: %v", err)
			}
			out, err := json.Marshal(res)
			if err != nil {
				t.Fatalf("marshal failed: %v", err)
			}
			if !strings.Contains(string(out), tc.want) {
				t.Fatalf("expected %s in JSON, got %s", tc.want, out)
			}
		})
	}
}

func TestRegisterWithWarnings_LowInformationReference(t *testing.T) {
	cases := []struct {
		name     string
		fp       []uint32
		wantWarn bool
	}{
		// High bits always off: the fingerprint of a steady sound.
		{name: "steady sound warns", fp: []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, wantWarn: true},
		{name: "balanced bits do not warn", fp: []uint32{0x9e3779b9, 0x3c6ef372, 0xdaa66d2b, 0x78dde6e4, 0x1715609d, 0xb54cda56, 0x5384540f, 0xf1bbcdc8, 0x8ff34781, 0x2e2ac13a}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "s.json"))
			a, err := NewWithExtractor(cfg, &fakeExtractor{fpBytes: tc.fp}, nil)
			if err != nil {
				t.Fatalf("NewWithExtractor failed: %v", err)
			}
			defer a.Close()

			created, w, err := a.RegisterWithWarnings(context.Background(), AudioSource{Data: []byte("a"), SourceName: "a"}, "ref", RegisterOptions{})
			if err != nil || len(created) != 1 {
				t.Fatalf("register must still succeed, got created=%d err=%v", len(created), err)
			}
			got := len(w) == 1 && w[0].Code == WarnLowInformationReference && w[0].BitBias >= lowInformationBitBias
			if got != tc.wantWarn || (!tc.wantWarn && len(w) != 0) {
				t.Fatalf("wantWarn=%v, got warnings=%+v", tc.wantWarn, w)
			}
		})
	}
}

func TestMinCoverageValidation(t *testing.T) {
	for _, v := range []float64{-0.1, 1.1} {
		cfg := config.Default()
		cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "s.json"))
		cfg.MinCoverage = v
		if _, err := New(cfg, nil); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
			t.Fatalf("min coverage %v: expected %s, got %v", v, serrors.CodeInvalidConfig, err)
		}
		_, err := CompareStores(CompareOptions{PathA: "a.json", PathB: "b.json", Threshold: 0.5, MinOverlapFrames: 8, MinCoverage: v, Concurrency: 1})
		if serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
			t.Fatalf("compare min coverage %v: expected %s, got %v", v, serrors.CodeInvalidConfig, err)
		}
	}
}
