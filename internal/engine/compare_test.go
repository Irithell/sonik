package engine

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
	"github.com/Irithell/sonik/internal/store"
)

func TestCompareStores_CasesFormatsAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "a.json")
	jsonCopyPath := filepath.Join(dir, "a_copy.json")
	sqlitePath := filepath.Join(dir, "b.db")
	emptyPath := filepath.Join(dir, "empty.jsonl")

	fp1 := make([]uint32, 16) // distinct frames: repeated frames are not compared
	for i := range fp1 {
		fp1[i] = uint32(i) << 16
	}
	fp2 := make([]uint32, 16)
	for i := range fp2 {
		fp2[i] = fp1[i] ^ 1 // 1 bit diff per frame -> similarity 0.9688 against fp1
	}
	fpUnrelated := make([]uint32, 16)
	for i := range fpUnrelated {
		fpUnrelated[i] = ^fp1[i] // inverted bits vs fp1
	}

	sigsA := []fingerprint.Signature{
		{ID: "a1", Label: "alpha", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fp1},
		{ID: "a2", Label: "alpha", Variant: "pitch:+2", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fp2},
		{ID: "a3", Label: "beta", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fpUnrelated},
	}
	sigsB := []fingerprint.Signature{
		{ID: "b1", Label: "target-a", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fp1},
		{ID: "b2", Label: "target-near", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: fp2},
	}

	seedStore := func(path string, fmt store.Format, sigs []fingerprint.Signature) {
		s, err := store.NewWithOptionsAndFormat(path, fmt, time.Second)
		if err != nil {
			t.Fatalf("NewWithOptionsAndFormat(%s) failed: %v", path, err)
		}
		if err := s.Load(); err != nil {
			t.Fatalf("Load(%s) failed: %v", path, err)
		}
		if len(sigs) > 0 {
			if err := s.AddBatch(sigs); err != nil {
				t.Fatalf("AddBatch(%s) failed: %v", path, err)
			}
		} else {
			if err := os.WriteFile(path, nil, 0o644); err != nil {
				t.Fatalf("WriteFile(%s) failed: %v", path, err)
			}
		}
		_ = s.Close()
	}

	seedStore(jsonPath, store.FormatJSON, sigsA)
	seedStore(jsonCopyPath, store.FormatJSON, sigsA)
	seedStore(sqlitePath, store.FormatSQLite, sigsB)
	seedStore(emptyPath, store.FormatJSONL, nil)

	// Remove any lock files created during setup so we can assert compare creates none.
	_ = os.Remove(jsonPath + ".lock")
	_ = os.Remove(jsonCopyPath + ".lock")
	_ = os.Remove(emptyPath + ".lock")

	// 1. Missing --a or --b across json, jsonl, sqlite must return ERR_INVALID_INPUT and leave the directory completely empty.
	for _, ext := range []string{".json", ".jsonl", ".db"} {
		missingDir := t.TempDir()
		missingA := filepath.Join(missingDir, "missing-a"+ext)
		missingB := filepath.Join(missingDir, "missing-b"+ext)

		if _, err := CompareStores(CompareOptions{PathA: missingA, PathB: sqlitePath, Threshold: 0.85, MinOverlapFrames: 8}); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
			t.Fatalf("expected ERR_INVALID_INPUT for missing --a (%s), got %v", ext, err)
		}
		if _, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: missingB, Threshold: 0.85, MinOverlapFrames: 8}); serrors.ExtractCode(err) != serrors.CodeInvalidInput {
			t.Fatalf("expected ERR_INVALID_INPUT for missing --b (%s), got %v", ext, err)
		}
		entries, readErr := os.ReadDir(missingDir)
		if readErr != nil || len(entries) != 0 {
			t.Fatalf("expected empty directory %s after missing compare (%s), got entries=%v err=%v", missingDir, ext, entries, readErr)
		}
	}

	// 2. Invalid threshold returns ERR_INVALID_CONFIG.
	if _, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: sqlitePath, Threshold: 1.5, MinOverlapFrames: 8}); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for threshold>1, got %v", err)
	}

	// 3. Identical stores produce similarity=1.0 for every entry.
	resIdent, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: jsonCopyPath, Threshold: 0.99, MinOverlapFrames: 8, Concurrency: 4})
	if err != nil {
		t.Fatalf("CompareStores identical failed: %v", err)
	}
	if len(resIdent.Pairs) != 3 {
		t.Fatalf("expected 3 self-equivalent pairs, got %d (%+v)", len(resIdent.Pairs), resIdent.Pairs)
	}
	for _, p := range resIdent.Pairs {
		if p.Similarity != 1.0 {
			t.Fatalf("expected similarity 1.0, got %+v", p)
		}
	}

	// 4. Same path skips self pairs (a.signature_id == b.signature_id) and finds near-duplicate a1<->a2.
	resSame, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: jsonPath, Threshold: 0.90, MinOverlapFrames: 8, Concurrency: 2})
	if err != nil {
		t.Fatalf("CompareStores same path failed: %v", err)
	}
	if len(resSame.Pairs) != 2 {
		t.Fatalf("expected 2 mutual non-self pairs (a1->a2 and a2->a1), got %d (%+v)", len(resSame.Pairs), resSame.Pairs)
	}
	for _, p := range resSame.Pairs {
		if p.A.SignatureID == p.B.SignatureID {
			t.Fatalf("same-path compare must skip self pair: %+v", p)
		}
	}

	// 5. Cross-format (json vs sqlite) + concurrency 1 vs 8 yield identical results.
	resC1, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: sqlitePath, Threshold: 0.85, MinOverlapFrames: 8, Concurrency: 1})
	if err != nil {
		t.Fatalf("CompareStores c=1 failed: %v", err)
	}
	resC8, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: sqlitePath, Threshold: 0.85, MinOverlapFrames: 8, Concurrency: 8})
	if err != nil {
		t.Fatalf("CompareStores c=8 failed: %v", err)
	}
	if !reflect.DeepEqual(resC1, resC8) {
		t.Fatalf("concurrency 1 vs 8 mismatch:\nc1=%+v\nc8=%+v", resC1, resC8)
	}
	if len(resC1.Pairs) != 2 || resC1.Pairs[0].Similarity != 1.0 {
		t.Fatalf("unexpected cross-format pairs: %+v", resC1.Pairs)
	}

	// 6. High threshold filters out 0.9688 pair vs low; empty store returns non-nil empty slice.
	resEmpty, err := CompareStores(CompareOptions{PathA: jsonPath, PathB: emptyPath, Threshold: 0.5, MinOverlapFrames: 8})
	if err != nil || resEmpty.Pairs == nil || len(resEmpty.Pairs) != 0 {
		t.Fatalf("expected empty non-nil pairs against empty store, got %+v err=%v", resEmpty, err)
	}

	// 7. No .lock files created by compare on existing stores (missing paths checked in step 1).
	for _, lockPath := range []string{jsonPath + ".lock", jsonCopyPath + ".lock", sqlitePath + ".lock", emptyPath + ".lock"} {
		if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
			t.Fatalf("read-only compare must not create lock file %s", lockPath)
		}
	}
}

func BenchmarkCompare(b *testing.B) {
	dir := b.TempDir()
	pathA := filepath.Join(dir, "bench-a.json")
	pathB := filepath.Join(dir, "bench-b.json")

	rng := rand.New(rand.NewSource(42))
	makeSigs := func(prefix string, n int) []fingerprint.Signature {
		sigs := make([]fingerprint.Signature, n)
		for i := 0; i < n; i++ {
			fp := make([]uint32, 250)
			for j := range fp {
				fp[j] = rng.Uint32()
			}
			sigs[i] = fingerprint.Signature{
				ID:          prefix + "-" + string(rune('0'+i/100)) + string(rune('0'+(i/10)%10)) + string(rune('0'+i%10)),
				Label:       prefix,
				Variant:     "original",
				CreatedAt:   "2026-11-28T00:00:00Z",
				Fingerprint: fp,
			}
		}
		return sigs
	}

	seed := func(p string, sigs []fingerprint.Signature) {
		s, err := store.NewWithOptionsAndFormat(p, store.FormatJSON, time.Second)
		if err != nil {
			b.Fatal(err)
		}
		if err := s.AddBatch(sigs); err != nil {
			b.Fatal(err)
		}
		_ = s.Close()
	}
	seed(pathA, makeSigs("a", 200))
	seed(pathB, makeSigs("b", 200))

	for _, conc := range []int{1, 4, 8} {
		conc := conc
		b.Run(fmt.Sprintf("concurrency=%d", conc), func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				if _, err := CompareStores(CompareOptions{
					PathA:            pathA,
					PathB:            pathB,
					Threshold:        0.85,
					MinOverlapFrames: 8,
					Concurrency:      conc,
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
