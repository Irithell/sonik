package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Irithell/sonik/internal/audio"
	"github.com/Irithell/sonik/internal/config"
	"github.com/Irithell/sonik/internal/engine"
	serrors "github.com/Irithell/sonik/internal/errors"
)

// failingFakeExtractor fails for any file named bad.ogg.
type failingFakeExtractor struct{ workerFakeExtractor }

func (f *failingFakeExtractor) ExtractFromFile(ctx context.Context, path string) (audio.Features, error) {
	if filepath.Base(path) == "bad.ogg" {
		return audio.Features{}, serrors.New(serrors.CodeInvalidInput, "cannot decode")
	}
	return f.workerFakeExtractor.ExtractFromFile(ctx, path)
}

func TestAnalyzeBatch_OrderAndFailure(t *testing.T) {
	cfg := config.Default()
	cfg.Stores = config.SingleStore(filepath.Join(t.TempDir(), "s.json"))
	analyzer, err := engine.NewWithExtractor(cfg, &failingFakeExtractor{}, nil)
	if err != nil {
		t.Fatalf("NewWithExtractor failed: %v", err)
	}

	files := []string{"a.ogg", "bad.ogg", "c.ogg", "d.ogg"}
	var out bytes.Buffer
	if analyzeBatch(context.Background(), analyzer, files, 3, 2, &out) {
		t.Fatal("expected the batch to report a failure")
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != len(files) {
		t.Fatalf("expected %d lines, got %d: %q", len(files), len(lines), out.String())
	}
	for i, l := range lines {
		var got batchLine
		if err := json.Unmarshal([]byte(l), &got); err != nil {
			t.Fatalf("line %d is not JSON: %v", i, err)
		}
		if got.File != files[i] {
			t.Fatalf("line %d: expected file %s, got %s", i, files[i], got.File)
		}
		wantOK := files[i] != "bad.ogg"
		if got.OK != wantOK || (got.Data != nil) != wantOK || (got.Error != nil) == wantOK {
			t.Fatalf("line %d: unexpected result %s", i, l)
		}
		if !wantOK && got.Error.Code != serrors.CodeInvalidInput {
			t.Fatalf("line %d: expected %s, got %s", i, serrors.CodeInvalidInput, got.Error.Code)
		}
	}
}

func TestExpandAnalyzeTargets(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"x.ogg", "notes.txt", filepath.Join("sub", "y.mp3")} {
		full := filepath.Join(dir, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	flat, err := expandAnalyzeTargets([]string{dir, "missing.ogg"}, false)
	if err != nil || len(flat) != 2 || filepath.Base(flat[0]) != "x.ogg" || flat[1] != "missing.ogg" {
		t.Fatalf("non-recursive: got %v, %v", flat, err)
	}
	deep, err := expandAnalyzeTargets([]string{dir}, true)
	if err != nil || len(deep) != 2 {
		t.Fatalf("recursive: got %v, %v", deep, err)
	}

	if _, err := expandAnalyzeTargets([]string{"a.ogg", "-"}, false); serrors.ExtractCode(err) != serrors.CodeInvalidRequest {
		t.Fatalf("expected stdin mixed with files to be rejected, got %v", err)
	}
	if _, err := expandAnalyzeTargets([]string{t.TempDir()}, true); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected an empty directory to fail, got %v", err)
	}
}

func TestRunAnalyze_HelpListsRecursive(t *testing.T) {
	cfg := config.Default()
	var err error
	out := captureStdout(t, func() { err = runAnalyze(&cfg, nil, []string{"-h"}) })
	if !errors.Is(err, errHelpShown) || !strings.Contains(out, "-recursive") {
		t.Fatalf("expected -h to list -recursive, got err=%v out=%q", err, out)
	}
}
