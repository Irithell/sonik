package engine

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/Irithell/sonik/internal/config"
	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
	"github.com/Irithell/sonik/internal/store"
)

func TestComputeCalibrateStats_NearestRankPercentiles(t *testing.T) {
	// 10 known elements: [0.10, 0.20, ..., 1.00]
	// ceil(0.05*10)=1 -> 0.10; ceil(0.50*10)=5 -> 0.50; ceil(0.95*10)=10 -> 1.00
	sims := []float64{0.9, 0.2, 0.7, 0.1, 0.5, 0.8, 0.4, 1.0, 0.3, 0.6}
	st := ComputeCalibrateStats(sims, 2)
	if st.Count != 10 || st.InsufficientFingerprint != 2 {
		t.Fatalf("unexpected counts: %+v", st)
	}
	if st.Min != 0.1 || st.P05 != 0.1 || st.P50 != 0.5 || st.P95 != 1.0 || st.Max != 1.0 {
		t.Fatalf("unexpected nearest-rank stats: %+v", st)
	}
}

func TestOptimizeThreshold_OptimalAndTieBreak(t *testing.T) {
	// Positives >= 0.74, Negatives <= 0.71 -> thresholds 0.72, 0.73, 0.74 all have 100% balanced accuracy; tie selects highest 0.74.
	pos := []float64{0.74, 0.81, 0.93, 0.98, 1.0}
	neg := []float64{0.52, 0.55, 0.61, 0.67, 0.71}
	thresh, conf := OptimizeThreshold(pos, neg)
	if thresh == nil || *thresh != 0.74 {
		t.Fatalf("expected tie-broken threshold 0.74, got %v", thresh)
	}
	if conf == nil || conf.TruePositives != 5 || conf.FalseNegatives != 0 || conf.TrueNegatives != 5 || conf.FalsePositives != 0 {
		t.Fatalf("unexpected confusion matrix: %+v", conf)
	}

	if thNil, cfNil := OptimizeThreshold(nil, neg); thNil != nil || cfNil != nil {
		t.Fatalf("expected nil threshold when positives empty, got %v %v", thNil, cfNil)
	}
}

func TestOptimizeThreshold_BalancedAccuracyVsMinErrorsImbalanced(t *testing.T) {
	// 10 positives in [0.60, 0.90] vs 200 negatives in [0.50, 0.70]:
	// Balanced accuracy must select 0.60 (balAcc=0.95: TP=10, FN=0, TN=180, FP=20),
	// whereas minimizing FP+FN selects a higher threshold (0.72 with FP+FN=6).
	pos := []float64{0.60, 0.61, 0.63, 0.65, 0.67, 0.69, 0.72, 0.78, 0.84, 0.90}
	neg := make([]float64, 0, 200)
	for i := 0; i < 18; i++ {
		for step := 50; step <= 59; step++ {
			neg = append(neg, float64(step)/100.0)
		}
	}
	for i := 0; i < 2; i++ {
		for step := 61; step <= 70; step++ {
			neg = append(neg, float64(step)/100.0)
		}
	}
	if len(pos) != 10 || len(neg) != 200 {
		t.Fatalf("unexpected sample sizes pos=%d neg=%d", len(pos), len(neg))
	}

	gotThresh, gotConf := OptimizeThreshold(pos, neg)
	if gotThresh == nil || *gotThresh != 0.60 {
		t.Fatalf("expected balanced accuracy threshold 0.60, got %v", gotThresh)
	}
	wantConf := CalibrateConfusion{
		TruePositives:  10,
		FalseNegatives: 0,
		TrueNegatives:  180,
		FalsePositives: 20,
	}
	if gotConf == nil || *gotConf != wantConf {
		t.Fatalf("expected confusion %+v, got %+v", wantConf, gotConf)
	}

	// Cross-check minimizing total error count (FP+FN) picks strictly higher threshold.
	minErr := len(pos) + len(neg) + 1
	minErrThresh := 0.0
	for step := 0; step <= 100; step++ {
		cand := float64(step) / 100.0
		fn := 0
		for _, s := range pos {
			if s < cand {
				fn++
			}
		}
		fp := 0
		for _, s := range neg {
			if s >= cand {
				fp++
			}
		}
		if fn+fp <= minErr {
			minErr = fn + fp
			minErrThresh = cand
		}
	}
	if minErr != 6 || minErrThresh != 0.72 {
		t.Fatalf("expected min FP+FN=6 at highest tie 0.72, got err=%d at %.2f", minErr, minErrThresh)
	}
	if minErrThresh <= *gotThresh {
		t.Fatalf("expected min-error threshold %.2f > balanced-accuracy threshold %.2f", minErrThresh, *gotThresh)
	}
}

func TestCalibrate_ValidationErrorsReadOnlyStoresConcurrencyAndFailures(t *testing.T) {
	dir := t.TempDir()
	posDir := filepath.Join(dir, "pos")
	negDir := filepath.Join(dir, "neg")
	posSub := filepath.Join(posDir, "sub")
	emptyDir := filepath.Join(dir, "empty")
	if err := os.MkdirAll(posSub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(negDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}

	p1 := filepath.Join(posDir, "p1.ogg")
	p2 := filepath.Join(posSub, "p2.OGG") // uppercase + recursive
	pBad := filepath.Join(posDir, "pbad.mp3")
	n1 := filepath.Join(negDir, "n1.WAV")
	nShort := filepath.Join(negDir, "nshort.flac")
	for _, f := range []string{p1, p2, pBad, n1, nShort} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	// 1. Missing --positives or --negatives, or same dir -> ERR_INVALID_CONFIG.
	if _, err := Calibrate(context.Background(), CalibrateOptions{Config: cfg, PositivesDir: "", NegativesDir: negDir}); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for missing positives, got %v", err)
	}
	if _, err := Calibrate(context.Background(), CalibrateOptions{Config: cfg, PositivesDir: posDir, NegativesDir: posDir}); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for same dir, got %v", err)
	}
	// 2. Empty directory -> ERR_INVALID_INPUT.
	if _, err := Calibrate(context.Background(), CalibrateOptions{Config: cfg, PositivesDir: emptyDir, NegativesDir: negDir}); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for empty dir, got %v", err)
	}

	// 3. Missing store in read-only mode -> ERR_INVALID_INPUT without creating file, .lock, -wal, or -shm.
	missingStoreDir := filepath.Join(dir, "missing-store")
	if err := os.MkdirAll(missingStoreDir, 0o755); err != nil {
		t.Fatal(err)
	}
	missingCfg := config.Default()
	missingCfg.Stores = config.SingleStore(filepath.Join(missingStoreDir, "absent.db"))
	if _, err := Calibrate(context.Background(), CalibrateOptions{
		Config:       missingCfg,
		PositivesDir: posDir,
		NegativesDir: negDir,
	}); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for missing store, got %v", err)
	}
	if entries, _ := os.ReadDir(missingStoreDir); len(entries) != 0 {
		t.Fatalf("calibrate must not create any store/lock/wal/shm files, got %v", entries)
	}

	// 4. Deterministic results between concurrency=1 and concurrency=8 with injectable AnalyzeFn, failures & insufficient fp.
	runWithConcurrency := func(conc int) CalibrateResult {
		c := config.Default()
		c.MaxConcurrency = conc
		var mu sync.Mutex
		resultsByPath := map[string]AnalysisResult{
			p1:     {HasSufficientFingerprint: true, TopMatch: &fingerprint.StoreMatch{Match: fingerprint.Match{Similarity: 0.92}}},
			p2:     {HasSufficientFingerprint: true, TopMatch: &fingerprint.StoreMatch{Match: fingerprint.Match{Similarity: 0.86}}},
			n1:     {HasSufficientFingerprint: true, TopMatch: &fingerprint.StoreMatch{Match: fingerprint.Match{Similarity: 0.60}}},
			nShort: {HasSufficientFingerprint: false, TopMatch: nil}, // counted in insufficient_fingerprint and 0.0 in stats
		}
		res, err := Calibrate(context.Background(), CalibrateOptions{
			Config:       c,
			PositivesDir: posDir,
			NegativesDir: negDir,
			Recursive:    true,
			AnalyzeFn: func(_ context.Context, path string) (AnalysisResult, error) {
				mu.Lock()
				defer mu.Unlock()
				if path == pBad {
					return AnalysisResult{}, serrors.New(serrors.CodeNoAudioStream, "no audio")
				}
				return resultsByPath[path], nil
			},
		})
		if err != nil {
			t.Fatalf("Calibrate(conc=%d) failed: %v", conc, err)
		}
		return res
	}

	r1 := runWithConcurrency(1)
	r8 := runWithConcurrency(8)
	if !reflect.DeepEqual(r1, r8) {
		t.Fatalf("concurrency 1 vs 8 mismatch:\nr1=%+v\nr8=%+v", r1, r8)
	}
	if r1.Positives.Count != 2 || r1.Negatives.Count != 2 || r1.Negatives.InsufficientFingerprint != 1 {
		t.Fatalf("unexpected counts/insufficient: %+v", r1)
	}
	if r1.Negatives.Min != 0 || len(r1.Errors) != 1 || r1.Errors[0].File != pBad || r1.Errors[0].Error.Code != serrors.CodeNoAudioStream {
		t.Fatalf("unexpected errors or negative min: %+v", r1)
	}
	if r1.SuggestedThreshold == nil || *r1.SuggestedThreshold != 0.86 {
		t.Fatalf("expected tie-broken threshold 0.86, got %v", r1.SuggestedThreshold)
	}

	// 5. Non-recursive ignores nested p2.OGG; if all positives fail, suggested_threshold serializes as null.
	noPosCfg := config.Default()
	resNoPos, err := Calibrate(context.Background(), CalibrateOptions{
		Config:       noPosCfg,
		PositivesDir: posDir,
		NegativesDir: negDir,
		Recursive:    false,
		AnalyzeFn: func(_ context.Context, path string) (AnalysisResult, error) {
			if filepath.Dir(path) == posDir {
				return AnalysisResult{}, serrors.New(serrors.CodeExtractionFailed, "fail positive")
			}
			return AnalysisResult{HasSufficientFingerprint: true, TopMatch: &fingerprint.StoreMatch{Match: fingerprint.Match{Similarity: 0.55}}}, nil
		},
	})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	if resNoPos.SuggestedThreshold != nil || resNoPos.Positives.Count != 0 {
		t.Fatalf("expected SuggestedThreshold==nil when 0 analyzable positives, got %+v", resNoPos)
	}
	rawJSON, _ := json.Marshal(resNoPos)
	if !containsSubstr(string(rawJSON), `"suggested_threshold":null`) {
		t.Fatalf("expected suggested_threshold:null in JSON, got %s", rawJSON)
	}

	// 6. Read-only multi-store Calibrate end-to-end with NewReadOnlyWithExtractor creates zero .lock files.
	stDir := t.TempDir()
	stA := filepath.Join(stDir, "a.json")
	stB := filepath.Join(stDir, "b.db")
	fpMatch := []uint32{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	fpOther := []uint32{0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff, 0xffffffff}

	s1, _ := store.NewWithOptionsAndFormat(stA, store.FormatJSON, time.Second)
	_ = s1.AddBatch([]fingerprint.Signature{{ID: "id1", Label: "yes", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fpMatch}})
	_ = s1.Close()
	_ = os.Remove(stA + ".lock")

	s2, _ := store.NewWithOptionsAndFormat(stB, store.FormatSQLite, time.Second)
	_ = s2.AddBatch([]fingerprint.Signature{{ID: "id2", Label: "no", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fpOther}})
	_ = s2.Close()

	multiCfg := config.Default()
	multiCfg.Stores = []config.StoreSpec{{Name: "a", Path: stA}, {Name: "b", Path: stB}}
	roAn, err := NewReadOnlyWithExtractor(multiCfg, &fakeExtractor{fpByPath: map[string][]uint32{
		p1:     fpMatch,
		pBad:   fpMatch,
		n1:     fpOther,
		nShort: fpOther,
	}}, nil)
	if err != nil {
		t.Fatalf("NewReadOnlyWithExtractor failed: %v", err)
	}
	resMulti, err := Calibrate(context.Background(), CalibrateOptions{
		Config:       multiCfg,
		PositivesDir: posDir,
		NegativesDir: negDir,
		Recursive:    false,
		Analyzer:     roAn,
	})
	if err != nil {
		t.Fatalf("Calibrate multi-store failed: %v", err)
	}
	if resMulti.Positives.Count != 2 || resMulti.Negatives.Count != 2 {
		t.Fatalf("unexpected multi-store counts: %+v", resMulti)
	}
	if _, statErr := os.Stat(stA + ".lock"); !os.IsNotExist(statErr) {
		t.Fatalf("read-only calibrate created lock file %s", stA+".lock")
	}
}

func containsSubstr(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
