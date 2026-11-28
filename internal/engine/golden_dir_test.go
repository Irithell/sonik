package engine

import (
	"context"
	"encoding/json"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Irithell/sonik/internal/config"
)

type goldenExpectedFile struct {
	Tolerance float64                        `json:"tolerance"`
	Files     map[string]goldenExpectedEntry `json:"files"`
}

type goldenExpectedEntry struct {
	TopLabel      string  `json:"top_label"`
	Similarity    float64 `json:"similarity"`
	OffsetFrames  int     `json:"offset_frames"`
	OverlapFrames int     `json:"overlap_frames"`
}

func TestGoldenDirIntegration(t *testing.T) {
	dir := os.Getenv("SONIK_GOLDEN_DIR")
	if dir == "" {
		t.Skip("SONIK_GOLDEN_DIR is not set")
	}

	expBytes, err := os.ReadFile(filepath.Join(dir, "golden-expected.json"))
	if err != nil {
		t.Fatalf("failed to read golden-expected.json: %v", err)
	}
	var expected goldenExpectedFile
	if err := json.Unmarshal(expBytes, &expected); err != nil {
		t.Fatalf("invalid golden-expected.json: %v", err)
	}
	tol := expected.Tolerance
	if tol <= 0 {
		tol = 1e-4
	}

	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(dir, "golden-store.json"))
	analyzer, err := New(cfg, nil)
	if err != nil {
		t.Fatalf("engine.New failed: %v", err)
	}
	defer analyzer.Close()

	checked := 0
	walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		switch ext {
		case ".ogg", ".mp3", ".wav", ".flac", ".m4a", ".opus":
		default:
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		want, ok := expected.Files[filepath.ToSlash(rel)]
		if !ok {
			t.Fatalf("no entry for %s in golden-expected.json", rel)
		}
		res, err := analyzer.AnalyzeFile(context.Background(), path, 1)
		if err != nil {
			t.Fatalf("AnalyzeFile(%s) failed: %v", rel, err)
		}
		if res.TopMatch == nil || res.TopMatch.Label != want.TopLabel {
			t.Fatalf("%s: got top match %+v, want label %q", rel, res.TopMatch, want.TopLabel)
		}
		if math.Abs(res.TopMatch.Similarity-want.Similarity) > tol {
			t.Fatalf("%s: similarity=%v, want %v (±%v)", rel, res.TopMatch.Similarity, want.Similarity, tol)
		}
		if res.TopMatch.OffsetFrames != want.OffsetFrames || res.TopMatch.OverlapFrames != want.OverlapFrames {
			t.Fatalf("%s: offset=%d overlap=%d, want %d/%d", rel, res.TopMatch.OffsetFrames, res.TopMatch.OverlapFrames, want.OffsetFrames, want.OverlapFrames)
		}
		checked++
		return nil
	})
	if walkErr != nil {
		t.Fatalf("WalkDir failed: %v", walkErr)
	}
	if checked == 0 {
		t.Fatalf("expected at least 1 audio file in SONIK_GOLDEN_DIR=%s", dir)
	}
}
