package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

func TestFormat_ParseAndResolveExtensions(t *testing.T) {
	if _, err := ParseFormat("yaml"); serrors.ExtractCode(err) != serrors.CodeInvalidConfig {
		t.Fatalf("expected ERR_INVALID_CONFIG for unknown format, got %v", err)
	}

	cases := []struct {
		path string
		want Format
	}{
		{"a.json", FormatJSON},
		{"a.jsonl", FormatJSONL},
		{"a.db", FormatSQLite},
		{"a.sqlite", FormatSQLite},
		{"a.sqlite3", FormatSQLite},
		{"a.custom", FormatJSON},
		{"noext", FormatJSON},
	}
	for _, tc := range cases {
		got, err := ResolveFormat(FormatAuto, tc.path)
		if err != nil || got != tc.want {
			t.Fatalf("ResolveFormat(auto, %q) = (%q, %v), want %q", tc.path, got, err, tc.want)
		}
	}
}

func TestFormats_RoundTripJSON_JSONL_SQLite_ExactEquality(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "step1.json")
	jsonlPath := filepath.Join(dir, "step2.jsonl")
	sqlitePath := filepath.Join(dir, "step3.db")
	jsonBackPath := filepath.Join(dir, "step4.json")

	orig := []fingerprint.Signature{
		{
			ID:              "sig-p2",
			Label:           "alert",
			Variant:         "pitch:+2",
			CreatedAt:       "2026-11-28T12:00:00Z",
			DurationSeconds: 5.5,
			Fingerprint:     []uint32{0, 1, 42, math.MaxUint32, 987654321},
		},
		{
			ID:              "sig-m2",
			Label:           "alert",
			Variant:         "pitch:-2",
			CreatedAt:       "2026-11-28T12:00:00Z",
			DurationSeconds: 5.5,
			Fingerprint:     []uint32{math.MaxUint32, 0, 123456, 789},
		},
		{
			ID:              "sig-orig",
			Label:           "alert",
			Variant:         "original",
			CreatedAt:       "2026-11-28T12:00:00Z",
			DurationSeconds: 5.5,
			Fingerprint:     []uint32{10, 20, 30, 40},
		},
	}

	copyBetween := func(srcPath string, srcFmt Format, dstPath string, dstFmt Format) []fingerprint.Signature {
		s1, err := NewWithOptionsAndFormat(srcPath, srcFmt, defaultLockTimeout)
		if err != nil {
			t.Fatalf("open src failed: %v", err)
		}
		defer s1.Close()
		items, err := s1.List()
		if err != nil {
			t.Fatalf("list src failed: %v", err)
		}

		s2, err := NewWithOptionsAndFormat(dstPath, dstFmt, defaultLockTimeout)
		if err != nil {
			t.Fatalf("open dst failed: %v", err)
		}
		defer s2.Close()
		if err := s2.AddBatch(items); err != nil {
			t.Fatalf("add dst failed: %v", err)
		}
		out, err := s2.List()
		if err != nil {
			t.Fatalf("list dst failed: %v", err)
		}
		return out
	}

	sJSON, err := NewWithOptionsAndFormat(jsonPath, FormatJSON, defaultLockTimeout)
	if err != nil {
		t.Fatalf("New JSON failed: %v", err)
	}
	if err := sJSON.AddBatch(orig); err != nil {
		t.Fatalf("AddBatch JSON failed: %v", err)
	}
	_ = sJSON.Close()

	afterJSONL := copyBetween(jsonPath, FormatJSON, jsonlPath, FormatJSONL)
	if !reflect.DeepEqual(afterJSONL, orig) {
		t.Fatalf("JSON -> JSONL mismatch:\ngot:  %+v\nwant: %+v", afterJSONL, orig)
	}

	afterSQLite := copyBetween(jsonlPath, FormatJSONL, sqlitePath, FormatSQLite)
	if !reflect.DeepEqual(afterSQLite, orig) {
		t.Fatalf("JSONL -> SQLite mismatch:\ngot:  %+v\nwant: %+v", afterSQLite, orig)
	}

	afterJSON := copyBetween(sqlitePath, FormatSQLite, jsonBackPath, FormatJSON)
	if !reflect.DeepEqual(afterJSON, orig) {
		t.Fatalf("SQLite -> JSON mismatch:\ngot:  %+v\nwant: %+v", afterJSON, orig)
	}
}

func TestJSONL_BlankLinesMalformedLineAndOver64KB(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lines.jsonl")

	// Build a valid JSONL record > 70 KB to prove there is no 64 KB scanner limit.
	hugeFP := make([]uint32, 20000) // ~110 KB when decimal-encoded in JSON
	for i := range hugeFP {
		hugeFP[i] = uint32(i + 1)
	}
	s, err := NewWithOptionsAndFormat(path, FormatJSONL, defaultLockTimeout)
	if err != nil {
		t.Fatalf("NewWithOptionsAndFormat failed: %v", err)
	}
	if err := s.AddBatch([]fingerprint.Signature{
		{ID: "huge", Label: "big", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: hugeFP},
	}); err != nil {
		t.Fatalf("AddBatch >64KB failed: %v", err)
	}
	_ = s.Close()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	if len(raw) < 70*1024 {
		t.Fatalf("expected >70KB JSONL line, got %d", len(raw))
	}
	// Prepend blank lines and verify Load ignores them.
	if err := os.WriteFile(path, append([]byte("\n   \n"), raw...), 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	s2, err := NewWithOptionsAndFormat(path, FormatJSONL, defaultLockTimeout)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	items, err := s2.List()
	if err != nil || len(items) != 1 || len(items[0].Fingerprint) != len(hugeFP) {
		t.Fatalf("expected huge JSONL line loaded intact, got len=%d err=%v", len(items), err)
	}

	// Append malformed line and verify error cites line number.
	badData := append([]byte("\n"), raw...)
	badData = append(badData, []byte("{bad-json\n")...)
	if err := os.WriteFile(path, badData, 0o644); err != nil {
		t.Fatalf("WriteFile bad JSONL failed: %v", err)
	}
	if err := s2.Load(); serrors.ExtractCode(err) != serrors.CodeStoreIO || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("expected ERR_STORE_IO citing line 3, got %v", err)
	}
}

func TestSQLite_SchemaVersionAndSecurityHeaderMismatch(t *testing.T) {
	dir := t.TempDir()

	// 1. Future schema version (>2) must fail with ERR_STORE_IO.
	futureDB := filepath.Join(dir, "future.db")
	db, err := sql.Open("sqlite", futureDB)
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE signatures (id TEXT PRIMARY KEY, label TEXT, variant TEXT, created_at TEXT, duration_seconds REAL, fingerprint BLOB); CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT); INSERT INTO meta VALUES ('schema_version', '99');`); err != nil {
		t.Fatalf("seed future DB failed: %v", err)
	}
	_ = db.Close()

	sFuture, err := NewWithOptionsAndFormat(futureDB, FormatSQLite, defaultLockTimeout)
	if err != nil {
		t.Fatalf("NewWithOptionsAndFormat failed: %v", err)
	}
	if err := sFuture.Load(); serrors.ExtractCode(err) != serrors.CodeStoreIO {
		t.Fatalf("expected ERR_STORE_IO for schema version 99, got %v", err)
	}
	_ = sFuture.Close()

	// 2. Non-SQLite file opened as SQLite must fail without modifying SHA-256 hash.
	jsonPath := filepath.Join(dir, "real.json")
	jsonBytes := []byte(`{"version":2,"signatures":[]}`)
	if err := os.WriteFile(jsonPath, jsonBytes, 0o644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}
	jsonHashBefore := sha256.Sum256(jsonBytes)
	sAsSQLite, _ := NewWithOptionsAndFormat(jsonPath, FormatSQLite, defaultLockTimeout)
	if err := sAsSQLite.Load(); serrors.ExtractCode(err) != serrors.CodeStoreIO || !strings.Contains(err.Error(), "not a SQLite database") {
		t.Fatalf("expected ERR_STORE_IO 'not a SQLite database', got %v", err)
	}
	_ = sAsSQLite.Close()
	afterJSON, _ := os.ReadFile(jsonPath)
	if sha256.Sum256(afterJSON) != jsonHashBefore {
		t.Fatalf("JSON file SHA-256 changed when opened with FormatSQLite")
	}

	// 3. SQLite file opened as FormatJSON must fail on Load and Add without modifying SHA-256 hash.
	realDB := filepath.Join(dir, "real.db")
	sDB, _ := NewWithOptionsAndFormat(realDB, FormatSQLite, defaultLockTimeout)
	if err := sDB.AddBatch([]fingerprint.Signature{{ID: "k1", Label: "l", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 4}}}); err != nil {
		t.Fatalf("seed SQLite failed: %v", err)
	}
	_ = sDB.Close()
	origDBBytes, err := os.ReadFile(realDB)
	if err != nil {
		t.Fatalf("ReadFile realDB failed: %v", err)
	}
	dbHashBefore := sha256.Sum256(origDBBytes)

	sAsJSON, _ := NewWithOptionsAndFormat(realDB, FormatJSON, defaultLockTimeout)
	if err := sAsJSON.Load(); serrors.ExtractCode(err) != serrors.CodeStoreIO {
		t.Fatalf("expected ERR_STORE_IO loading SQLite as JSON, got %v", err)
	}
	if err := sAsJSON.AddBatch([]fingerprint.Signature{{ID: "k2", Label: "l2", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{5, 6, 7, 8}}}); serrors.ExtractCode(err) != serrors.CodeStoreIO {
		t.Fatalf("expected ERR_STORE_IO adding to SQLite as JSON, got %v", err)
	}
	afterDBBytes, _ := os.ReadFile(realDB)
	if sha256.Sum256(afterDBBytes) != dbHashBefore {
		t.Fatalf("SQLite file SHA-256 changed when opened with FormatJSON")
	}
}

func TestSQLite_LockTimeoutReturnsErrStoreLocked(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "locked.db")

	seed, err := NewWithOptionsAndFormat(dbPath, FormatSQLite, time.Second)
	if err != nil {
		t.Fatalf("NewWithOptionsAndFormat failed: %v", err)
	}
	if err := seed.Load(); err != nil {
		t.Fatalf("seed Load failed: %v", err)
	}
	_ = seed.Close()

	// Hold an exclusive write transaction in a second sql.DB connection.
	holderDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open holder failed: %v", err)
	}
	defer holderDB.Close()
	conn, err := holderDB.Conn(context.Background())
	if err != nil {
		t.Fatalf("holder Conn failed: %v", err)
	}
	if _, err := conn.ExecContext(context.Background(), `BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("holder BEGIN IMMEDIATE failed: %v", err)
	}

	contender, err := NewWithOptionsAndFormat(dbPath, FormatSQLite, 60*time.Millisecond)
	if err != nil {
		t.Fatalf("NewWithOptionsAndFormat contender failed: %v", err)
	}
	defer contender.Close()

	err = contender.AddBatch([]fingerprint.Signature{
		{ID: "x1", Label: "x", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 4}},
	})
	if serrors.ExtractCode(err) != serrors.CodeStoreLocked {
		t.Fatalf("expected ERR_STORE_LOCKED while write tx held, got %v", err)
	}

	_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
	_ = conn.Close()
}

func TestJSONLAndSQLite_ChangedAndOwnWriteNoReload(t *testing.T) {
	for _, tc := range []struct {
		name   string
		format Format
		ext    string
	}{
		{"jsonl", FormatJSONL, ".jsonl"},
		{"sqlite", FormatSQLite, ".db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "reload"+tc.ext)
			rawA, err := NewBackend(path, tc.format, time.Second)
			if err != nil {
				t.Fatalf("NewBackend A failed: %v", err)
			}
			cbA := &countingBackend{inner: rawA}
			sA := NewWithBackend(cbA)
			defer sA.Close()

			sB, err := NewWithOptionsAndFormat(path, tc.format, time.Second)
			if err != nil {
				t.Fatalf("NewWithOptionsAndFormat B failed: %v", err)
			}
			defer sB.Close()

			if err := sA.Load(); err != nil {
				t.Fatalf("Load A failed: %v", err)
			}
			if err := sB.Load(); err != nil {
				t.Fatalf("Load B failed: %v", err)
			}

			// Own write on A followed by List on A must not trigger an extra Load.
			if err := sA.AddBatch([]fingerprint.Signature{{ID: "a1", Label: "a", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 4}}}); err != nil {
				t.Fatalf("Add A failed: %v", err)
			}
			changedAfterOwn, err := cbA.Changed(context.Background())
			if err != nil || changedAfterOwn {
				t.Fatalf("expected Changed()==false after own write in %s, got changed=%v err=%v", tc.name, changedAfterOwn, err)
			}
			loadsAfterOwn := cbA.loads()
			itemsA, err := sA.List()
			if err != nil || len(itemsA) != 1 {
				t.Fatalf("List A failed: len=%d err=%v", len(itemsA), err)
			}
			if cbA.loads() != loadsAfterOwn {
				t.Fatalf("expected 0 extra Loads after own write in %s, got %d -> %d", tc.name, loadsAfterOwn, cbA.loads())
			}

			// External write on B must be picked up by A on next List.
			if err := sB.AddBatch([]fingerprint.Signature{{ID: "b1", Label: "b", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{5, 6, 7, 8}}}); err != nil {
				t.Fatalf("Add B failed: %v", err)
			}
			itemsA, err = sA.List()
			if err != nil || len(itemsA) != 2 {
				t.Fatalf("expected A to reload B's write (len=2), got len=%d err=%v", len(itemsA), err)
			}
		})
	}
}

func TestSQLiteAndJSONL_Multiprocess4x25Adds(t *testing.T) {
	for _, tc := range []struct {
		name string
		ext  string
	}{
		{"jsonl", ".jsonl"},
		{"sqlite", ".db"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "mp-4x25"+tc.ext)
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
						"SONIK_HELPER_STORE="+path,
						fmt.Sprintf("SONIK_HELPER_WORKER=%d", workerID),
						fmt.Sprintf("SONIK_HELPER_COUNT=%d", addsPerWorker),
					)
					out, err := cmd.CombinedOutput()
					if err != nil {
						errs <- fmt.Errorf("worker %d (%s) failed: %v (%s)", workerID, tc.name, err, string(out))
					}
				}(w)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				t.Fatal(err)
			}

			s := New(path)
			defer s.Close()
			items, err := s.List()
			if err != nil {
				t.Fatalf("final List failed: %v", err)
			}
			if len(items) != workers*addsPerWorker {
				t.Fatalf("expected %d signatures in %s, got %d", workers*addsPerWorker, tc.name, len(items))
			}
			seenIDs := make(map[string]struct{}, len(items))
			seenLabels := make(map[string]struct{}, len(items))
			for _, it := range items {
				if _, dup := seenIDs[it.ID]; dup {
					t.Fatalf("duplicate signature ID %q in %s", it.ID, tc.name)
				}
				seenIDs[it.ID] = struct{}{}
				if _, dup := seenLabels[it.Label]; dup {
					t.Fatalf("duplicate label %q in %s", it.Label, tc.name)
				}
				seenLabels[it.Label] = struct{}{}
			}
		})
	}
}

func TestTwoIndependentStores_ReloadOnlyChangedStore(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.json")
	extraPath := filepath.Join(dir, "extra.db")

	rawMain, _ := NewBackend(mainPath, FormatJSON, time.Second)
	rawExtra, _ := NewBackend(extraPath, FormatSQLite, time.Second)
	cbMain := &countingBackend{inner: rawMain}
	cbExtra := &countingBackend{inner: rawExtra}
	sMain := NewWithBackend(cbMain)
	sExtra := NewWithBackend(cbExtra)
	defer sMain.Close()
	defer sExtra.Close()

	if err := sMain.Load(); err != nil {
		t.Fatalf("Load main failed: %v", err)
	}
	if err := sExtra.Load(); err != nil {
		t.Fatalf("Load extra failed: %v", err)
	}
	mainLoadsBase := cbMain.loads()
	extraLoadsBase := cbExtra.loads()

	extExtra, _ := NewWithOptionsAndFormat(extraPath, FormatSQLite, time.Second)
	defer extExtra.Close()
	if err := extExtra.AddBatch([]fingerprint.Signature{{
		ID: "ext-1", Label: "fresh", Variant: "original", CreatedAt: "2026-11-28T00:00:00Z", Fingerprint: []uint32{1, 2, 3, 4},
	}}); err != nil {
		t.Fatalf("external AddBatch failed: %v", err)
	}

	if _, err := sMain.List(); err != nil {
		t.Fatalf("List main failed: %v", err)
	}
	itemsExtra, err := sExtra.List()
	if err != nil || len(itemsExtra) != 1 {
		t.Fatalf("List extra failed: len=%d err=%v", len(itemsExtra), err)
	}
	if cbMain.loads() != mainLoadsBase {
		t.Fatalf("expected 0 extra Loads on untouched main store, got %d -> %d", mainLoadsBase, cbMain.loads())
	}
	if cbExtra.loads() != extraLoadsBase+1 {
		t.Fatalf("expected +1 Load on modified extra store, got %d -> %d", extraLoadsBase, cbExtra.loads())
	}
}
