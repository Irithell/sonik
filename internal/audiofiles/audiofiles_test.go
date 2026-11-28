package audiofiles

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	serrors "github.com/Irithell/sonik/internal/errors"
)

func TestIsSupported_CaseInsensitive(t *testing.T) {
	for _, name := range []string{"a.ogg", "B.OPUS", "c.Mp3", "d.WAV", "e.FlAc", "f.m4a", "g.AAC", "h.Wma"} {
		if !IsSupported(name) {
			t.Fatalf("expected %s to be supported", name)
		}
	}
	for _, name := range []string{"notes.txt", "store.json", "noext"} {
		if IsSupported(name) {
			t.Fatalf("expected %s not to be supported", name)
		}
	}
}

func TestExpandDir_NonRecursiveAndRecursiveSorted(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "nested")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	topB := filepath.Join(dir, "b.MP3")
	topA := filepath.Join(dir, "a.ogg")
	ignored := filepath.Join(dir, "ignore.txt")
	subC := filepath.Join(sub, "c.WAV")

	for _, p := range []string{topB, topA, ignored, subC} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatalf("WriteFile(%s) failed: %v", p, err)
		}
	}

	gotFlat, err := ExpandDir(dir, false)
	if err != nil {
		t.Fatalf("ExpandDir flat failed: %v", err)
	}
	wantFlat := []string{topA, topB}
	if !reflect.DeepEqual(gotFlat, wantFlat) {
		t.Fatalf("flat mismatch: got %v, want %v", gotFlat, wantFlat)
	}

	gotRec, err := ExpandDir(dir, true)
	if err != nil {
		t.Fatalf("ExpandDir recursive failed: %v", err)
	}
	wantRec := []string{topA, topB, subC}
	if !reflect.DeepEqual(gotRec, wantRec) {
		t.Fatalf("recursive mismatch: got %v, want %v", gotRec, wantRec)
	}

	if _, err := ExpandDir(filepath.Join(dir, "missing"), false); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for missing dir, got %v", err)
	}
	if _, err := ExpandDir(topA, false); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
		t.Fatalf("expected ERR_INVALID_INPUT for non-dir path, got %v", err)
	}
}
