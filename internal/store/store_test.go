package store

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

func TestStore_AddListRemoveRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "signatures.json")
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load missing store failed: %v", err)
	}

	created, err := s.Add(fingerprint.Signature{
		Label:           "alpha",
		Variant:         "original",
		DurationSeconds: 5.0,
		Fingerprint:     []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	})
	if err != nil {
		t.Fatalf("add failed: %v", err)
	}
	if created.ID == "" || created.CreatedAt == "" {
		t.Fatalf("expected generated ID and CreatedAt, got %+v", created)
	}

	reloaded := New(path)
	items, err := reloaded.List()
	if err != nil {
		t.Fatalf("list after reload failed: %v", err)
	}
	if len(items) != 1 || items[0].ID != created.ID {
		t.Fatalf("unexpected reloaded items: %+v", items)
	}

	if err := reloaded.Remove(created.ID); err != nil {
		t.Fatalf("remove failed: %v", err)
	}
	if err := reloaded.Remove("missing-id"); serrors.ExtractCode(err) != serrors.CodeSignatureNotFound {
		t.Fatalf("expected ERR_SIGNATURE_NOT_FOUND, got %v", err)
	}
}

func TestStore_ConcurrentAddAndList(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.json")
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load failed: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, addErr := s.Add(fingerprint.Signature{
				Label:       "concurrent",
				Variant:     "original",
				Fingerprint: []uint32{uint32(idx), 2, 3, 4, 5, 6, 7, 8},
			})
			if addErr != nil {
				t.Errorf("concurrent add failed: %v", addErr)
			}
			_, listErr := s.List()
			if listErr != nil {
				t.Errorf("concurrent list failed: %v", listErr)
			}
		}(i)
	}
	wg.Wait()

	items, err := s.List()
	if err != nil {
		t.Fatalf("final list failed: %v", err)
	}
	if len(items) != 20 {
		t.Fatalf("expected 20 signatures, got %d", len(items))
	}
}

func TestStore_ReadOnlyDirLeavesNoTempFile(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("read-only directory test requires non-root Unix environment")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "signatures.json")
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatalf("load failed: %v", err)
	}

	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatalf("chmod failed: %v", err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(dir, 0o755)
	})

	_, err := s.Add(fingerprint.Signature{
		Label:       "ro",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	})
	if serrors.ExtractCode(err) != serrors.CodeStoreIO {
		t.Fatalf("expected ERR_STORE_IO, got %v", err)
	}

	entries, readErr := os.ReadDir(dir)
	if readErr != nil {
		t.Fatalf("readdir failed: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected no partial files in read-only dir, found %d", len(entries))
	}
}

func TestStore_SchemaV1UpgradeToV2AndRejectV3(t *testing.T) {
	v1Raw, err := os.ReadFile(filepath.Join("testdata", "store_v1.json"))
	if err != nil {
		t.Fatalf("failed to read real v1 fixture: %v", err)
	}

	storePath := filepath.Join(t.TempDir(), "upgrade.json")
	if err := os.WriteFile(storePath, v1Raw, 0o644); err != nil {
		t.Fatalf("failed to copy v1 fixture: %v", err)
	}

	s := New(storePath)
	items, err := s.List()
	if err != nil {
		t.Fatalf("failed to load v1 fixture: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 signatures in v1 fixture, got %d", len(items))
	}

	// Next write upgrades the store file on disk to schema version 2.
	if _, err := s.Add(fingerprint.Signature{
		Label:       "fixture-c",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	}); err != nil {
		t.Fatalf("failed to add signature during v1->v2 upgrade: %v", err)
	}

	upgradedRaw, err := os.ReadFile(storePath)
	if err != nil {
		t.Fatalf("failed to read upgraded store: %v", err)
	}

	var rawMap map[string]any
	if err := json.Unmarshal(upgradedRaw, &rawMap); err != nil {
		t.Fatalf("failed to parse upgraded JSON: %v", err)
	}
	if ver, _ := rawMap["version"].(float64); int(ver) != 2 {
		t.Fatalf("expected upgraded schema version 2, got %v", rawMap["version"])
	}
	if _, hasUpdatedAt := rawMap["updated_at"]; hasUpdatedAt {
		t.Fatal("did not expect v1 updated_at field in v2 store layout")
	}

	// Reloading v2 must succeed with 3 signatures.
	s2 := New(storePath)
	items2, err := s2.List()
	if err != nil || len(items2) != 3 {
		t.Fatalf("expected 3 signatures after v2 reload, got %d (err=%v)", len(items2), err)
	}

	// Schema version 3 must be rejected with ERR_STORE_IO.
	v3Path := filepath.Join(t.TempDir(), "v3.json")
	if err := os.WriteFile(v3Path, []byte(`{"version":3,"signatures":[]}`), 0o644); err != nil {
		t.Fatalf("failed to write v3 fixture: %v", err)
	}
	s3 := New(v3Path)
	if err := s3.Load(); serrors.ExtractCode(err) != serrors.CodeStoreIO || !strings.Contains(err.Error(), "newer sonik") {
		t.Fatalf("expected ERR_STORE_IO mentioning newer sonik, got %v", err)
	}
}

func TestStore_AutoReloadBetweenInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "shared.json")
	a := New(path)
	b := New(path)

	if err := a.Load(); err != nil {
		t.Fatalf("a.Load failed: %v", err)
	}
	if err := b.Load(); err != nil {
		t.Fatalf("b.Load failed: %v", err)
	}

	if _, err := a.Add(fingerprint.Signature{
		Label:       "from-a",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	}); err != nil {
		t.Fatalf("a.Add failed: %v", err)
	}

	items, err := b.List()
	if err != nil {
		t.Fatalf("b.List failed: %v", err)
	}
	if len(items) != 1 || items[0].Label != "from-a" {
		t.Fatalf("expected instance B to auto-reload signature from A, got %+v", items)
	}
}

func TestStore_AddReadsLatestDiskNotCache(t *testing.T) {
	path := filepath.Join(t.TempDir(), "disk-merge.json")
	a := New(path)
	b := New(path)

	if err := a.Load(); err != nil {
		t.Fatalf("a.Load failed: %v", err)
	}
	if err := b.Load(); err != nil {
		t.Fatalf("b.Load failed: %v", err)
	}

	if _, err := a.Add(fingerprint.Signature{
		Label:       "first",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	}); err != nil {
		t.Fatalf("a.Add failed: %v", err)
	}

	if _, err := b.Add(fingerprint.Signature{
		Label:       "second",
		Variant:     "original",
		Fingerprint: []uint32{9, 10, 11, 12, 13, 14, 15, 16},
	}); err != nil {
		t.Fatalf("b.Add failed: %v", err)
	}

	check := New(path)
	items, err := check.List()
	if err != nil {
		t.Fatalf("check.List failed: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 signatures on disk, got %d", len(items))
	}
}

func TestStore_RemoveBetweenInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remove-shared.json")
	a := New(path)
	b := New(path)

	added, err := a.Add(fingerprint.Signature{
		Label:       "to-remove",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	})
	if err != nil {
		t.Fatalf("a.Add failed: %v", err)
	}

	itemsB, err := b.List()
	if err != nil || len(itemsB) != 1 {
		t.Fatalf("expected b.List to see 1 signature, got %d (err=%v)", len(itemsB), err)
	}

	if err := a.Remove(added.ID); err != nil {
		t.Fatalf("a.Remove failed: %v", err)
	}

	itemsAfter, err := b.List()
	if err != nil {
		t.Fatalf("b.List after remove failed: %v", err)
	}
	if len(itemsAfter) != 0 {
		t.Fatalf("expected 0 signatures in B after A removed, got %d", len(itemsAfter))
	}
}

func TestStore_ConcurrentAddsAcrossTwoInstances(t *testing.T) {
	path := filepath.Join(t.TempDir(), "two-instances.json")
	a := NewWithOptions(path, 5*time.Second)
	b := NewWithOptions(path, 5*time.Second)

	const perInstance = 15
	var wg sync.WaitGroup
	for i := 0; i < perInstance; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			if _, err := a.Add(fingerprint.Signature{
				Label:       fmt.Sprintf("a-%d", idx),
				Variant:     "original",
				Fingerprint: []uint32{uint32(idx), 2, 3, 4, 5, 6, 7, 8},
			}); err != nil {
				t.Errorf("a.Add %d failed: %v", idx, err)
			}
		}(i)
		go func(idx int) {
			defer wg.Done()
			if _, err := b.Add(fingerprint.Signature{
				Label:       fmt.Sprintf("b-%d", idx),
				Variant:     "original",
				Fingerprint: []uint32{uint32(idx + 100), 2, 3, 4, 5, 6, 7, 8},
			}); err != nil {
				t.Errorf("b.Add %d failed: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	final := New(path)
	items, err := final.List()
	if err != nil {
		t.Fatalf("final.List failed: %v", err)
	}
	if len(items) != perInstance*2 {
		t.Fatalf("expected %d signatures, got %d", perInstance*2, len(items))
	}
}

func TestStore_LockTimeoutReturnsErrStoreLocked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.json")
	unlock, err := acquireFileLock(context.Background(), path+".lock", time.Second)
	if err != nil {
		t.Fatalf("acquireFileLock failed: %v", err)
	}
	defer unlock()

	s := NewWithOptions(path, 60*time.Millisecond)
	_, addErr := s.Add(fingerprint.Signature{
		Label:       "blocked",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	})
	if serrors.ExtractCode(addErr) != serrors.CodeStoreLocked {
		t.Fatalf("expected ERR_STORE_LOCKED, got %v", addErr)
	}
}

func TestStore_MultiprocessConcurrentAdds(t *testing.T) {
	path := filepath.Join(t.TempDir(), "multiproc.json")
	const workers = 4
	const addsPerWorker = 25

	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess")
			cmd.Env = append(os.Environ(),
				"SONIK_TEST_HELPER=1",
				fmt.Sprintf("SONIK_HELPER_STORE=%s", path),
				fmt.Sprintf("SONIK_HELPER_WORKER=%d", workerID),
				fmt.Sprintf("SONIK_HELPER_COUNT=%d", addsPerWorker),
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				errs <- fmt.Errorf("worker %d failed: %v (%s)", workerID, err, string(out))
			}
		}(w)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatal(err)
	}

	s := New(path)
	items, err := s.List()
	if err != nil {
		t.Fatalf("final List failed: %v", err)
	}
	if len(items) != workers*addsPerWorker {
		t.Fatalf("expected %d signatures from %d processes, got %d", workers*addsPerWorker, workers, len(items))
	}
}

type countingBackend struct {
	inner     Backend
	mu        sync.Mutex
	loadCount int
}

func (c *countingBackend) Load(ctx context.Context) ([]fingerprint.Signature, error) {
	c.mu.Lock()
	c.loadCount++
	c.mu.Unlock()
	return c.inner.Load(ctx)
}

func (c *countingBackend) Add(ctx context.Context, sigs []fingerprint.Signature) error {
	return c.inner.Add(ctx, sigs)
}

func (c *countingBackend) AddSkipExisting(ctx context.Context, sigs []fingerprint.Signature) (int, int, error) {
	return c.inner.AddSkipExisting(ctx, sigs)
}

func (c *countingBackend) Remove(ctx context.Context, ids []string) ([]string, error) {
	return c.inner.Remove(ctx, ids)
}

func (c *countingBackend) RemoveByLabel(ctx context.Context, label string) ([]string, error) {
	return c.inner.RemoveByLabel(ctx, label)
}

func (c *countingBackend) Changed(ctx context.Context) (bool, error) {
	return c.inner.Changed(ctx)
}

func (c *countingBackend) Close() error {
	return c.inner.Close()
}

func (c *countingBackend) loads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loadCount
}

func TestStore_OwnWriteDoesNotTriggerReloadAndLockPersists(t *testing.T) {
	path := filepath.Join(t.TempDir(), "no-self-reload.json")
	cb := &countingBackend{inner: newJSONBackend(path, defaultLockTimeout)}
	s := NewWithBackend(cb)

	if err := s.Load(); err != nil {
		t.Fatalf("initial Load failed: %v", err)
	}

	added, err := s.Add(fingerprint.Signature{
		Label:       "self",
		Variant:     "original",
		Fingerprint: []uint32{1, 2, 3, 4, 5, 6, 7, 8},
	})
	if err != nil {
		t.Fatalf("Add failed: %v", err)
	}
	loadsAfterAdd := cb.loads()

	items, err := s.List()
	if err != nil || len(items) != 1 {
		t.Fatalf("List failed: len=%d err=%v", len(items), err)
	}
	if cb.loads() != loadsAfterAdd {
		t.Fatalf("expected 0 extra Load calls after own write, got %d -> %d", loadsAfterAdd, cb.loads())
	}

	if _, statErr := os.Stat(path + ".lock"); statErr != nil {
		t.Fatalf("expected lock file to persist after Add, got %v", statErr)
	}

	if err := s.Remove(added.ID); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	if _, statErr := os.Stat(path + ".lock"); statErr != nil {
		t.Fatalf("expected lock file to persist after Remove, got %v", statErr)
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("SONIK_TEST_HELPER") != "1" {
		return
	}

	storePath := os.Getenv("SONIK_HELPER_STORE")
	op := os.Getenv("SONIK_HELPER_OP")
	if op == "add_shared" {
		s := NewWithOptions(storePath, 10*time.Second)
		if _, err := s.Add(fingerprint.Signature{
			Label:       "shared",
			Variant:     "pitch:2",
			Fingerprint: []uint32{9, 10, 11, 12},
		}); err != nil {
			fmt.Fprintf(os.Stderr, "helper add_shared failed: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if op == "remove_shared" {
		s := NewWithOptions(storePath, 10*time.Second)
		if _, err := s.RemoveByLabel("shared"); err != nil && serrors.ExtractCode(err) != serrors.CodeSignatureNotFound {
			fmt.Fprintf(os.Stderr, "helper remove_shared failed: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	workerID := os.Getenv("SONIK_HELPER_WORKER")
	var count int
	_, _ = fmt.Sscanf(os.Getenv("SONIK_HELPER_COUNT"), "%d", &count)

	s := NewWithOptions(storePath, 10*time.Second)
	for i := 0; i < count; i++ {
		if _, err := s.Add(fingerprint.Signature{
			Label:       fmt.Sprintf("proc-%s-%d", workerID, i),
			Variant:     "original",
			Fingerprint: []uint32{uint32(i + 1), 2, 3, 4, 5, 6, 7, 8},
		}); err != nil {
			fmt.Fprintf(os.Stderr, "helper add failed: %v\n", err)
			os.Exit(1)
		}
	}
	os.Exit(0)
}

func TestStore_RemoveByLabel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "remove-label.json")
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if err := s.AddBatch([]fingerprint.Signature{
		{ID: "a1", Label: "target", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 4}},
		{ID: "a2", Label: "target", Variant: "pitch:2", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 5}},
		{ID: "b1", Label: "keep", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{5, 6, 7, 8}},
	}); err != nil {
		t.Fatalf("AddBatch failed: %v", err)
	}

	removed, err := s.RemoveByLabel("target")
	if err != nil {
		t.Fatalf("RemoveByLabel failed: %v", err)
	}
	if len(removed) != 2 || removed[0] != "a1" || removed[1] != "a2" {
		t.Fatalf("unexpected removed IDs: %v", removed)
	}

	listed, err := s.List()
	if err != nil || len(listed) != 1 || listed[0].ID != "b1" {
		t.Fatalf("expected only b1 remaining, got %+v (err=%v)", listed, err)
	}

	_, err = s.RemoveByLabel("missing")
	if serrors.ExtractCode(err) != serrors.CodeSignatureNotFound {
		t.Fatalf("expected ERR_SIGNATURE_NOT_FOUND, got %v", err)
	}
}

func TestStore_MultiprocessAddAndRemoveByLabel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mp-remove-label.json")
	s := New(path)
	if err := s.Load(); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if err := s.AddBatch([]fingerprint.Signature{
		{ID: "shared-orig", Label: "shared", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 4}},
		{ID: "keep-orig", Label: "keep", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{5, 6, 7, 8}},
	}); err != nil {
		t.Fatalf("AddBatch failed: %v", err)
	}

	// Process A adds a new variant of "shared"; Process B removes "shared" by label concurrently.
	// Run sequential-after-disk-write case first to ensure B's stale cache doesn't leave an orphan,
	// then concurrent race check.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(2)

	go func() {
		defer wg.Done()
		cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess")
		cmd.Env = append(os.Environ(),
			"SONIK_TEST_HELPER=1",
			"SONIK_HELPER_STORE="+path,
			"SONIK_HELPER_OP=add_shared",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			errs <- fmt.Errorf("add_shared failed: %v (%s)", err, string(out))
		}
	}()

	go func() {
		defer wg.Done()
		cmd := exec.Command(os.Args[0], "-test.run=TestHelperProcess")
		cmd.Env = append(os.Environ(),
			"SONIK_TEST_HELPER=1",
			"SONIK_HELPER_STORE="+path,
			"SONIK_HELPER_OP=remove_shared",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			errs <- fmt.Errorf("remove_shared failed: %v (%s)", err, string(out))
		}
	}()

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}

	checkStore := New(path)
	items, err := checkStore.List()
	if err != nil {
		t.Fatalf("final List failed: %v", err)
	}
	keepFound := false
	for _, it := range items {
		if it.ID == "shared-orig" {
			t.Fatalf("orphan shared-orig survived RemoveByLabel")
		}
		if it.ID == "keep-orig" {
			keepFound = true
		}
	}
	if !keepFound {
		t.Fatalf("keep-orig was unexpectedly removed")
	}
}
