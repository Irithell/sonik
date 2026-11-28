package store

import (
	"context"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
	_ "modernc.org/sqlite"
)

type sqliteBackend struct {
	path            string
	lockTimeout     time.Duration
	mu              sync.Mutex
	db              *sql.DB
	lastDataVersion int64
	hasLoaded       bool
}

func newSQLiteBackend(filePath string, lockTimeout time.Duration) *sqliteBackend {
	return &sqliteBackend{
		path:        filePath,
		lockTimeout: lockTimeout,
	}
}

func (b *sqliteBackend) busyTimeoutMs() int {
	if b.lockTimeout <= 0 {
		return 60000
	}
	ms := int(b.lockTimeout / time.Millisecond)
	if ms < 1 {
		return 1
	}
	return ms
}

func (b *sqliteBackend) verifyHeaderIfExists() (bool, error) {
	info, err := os.Stat(b.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, serrors.Wrap(serrors.CodeStoreIO, "failed to stat SQLite store", err)
	}
	if info.Size() == 0 {
		return true, nil
	}

	f, err := os.Open(b.path)
	if err != nil {
		return false, serrors.Wrap(serrors.CodeStoreIO, "failed to open SQLite store header", err)
	}
	defer f.Close()

	var hdr [16]byte
	n, err := f.Read(hdr[:])
	if err != nil || n < len(sqliteHeaderMagic) || string(hdr[:len(sqliteHeaderMagic)]) != string(sqliteHeaderMagic) {
		return false, serrors.New(serrors.CodeStoreIO, "file is not a SQLite database")
	}
	return true, nil
}

func (b *sqliteBackend) ensureOpen(ctx context.Context) (*sql.DB, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.db != nil {
		return b.db, nil
	}

	if _, err := b.verifyHeaderIfExists(); err != nil {
		return nil, err
	}

	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to create SQLite store directory", err)
	}

	absPath, absErr := filepath.Abs(b.path)
	if absErr != nil {
		absPath = b.path
	}
	dsn := fmt.Sprintf("file:%s?_pragma=busy_timeout(%d)&_pragma=journal_mode(WAL)", filepath.ToSlash(absPath), b.busyTimeoutMs())

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to open SQLite database", err)
	}
	// data_version is tracked per connection; keep a single persistent connection so own writes never bump it.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)

	if err := b.initSchema(ctx, db); err != nil {
		_ = db.Close()
		return nil, err
	}

	b.db = db
	return b.db, nil
}

func acquireSQLiteConn(ctx context.Context, db *sql.DB, lockTimeout time.Duration) (*sql.Conn, error) {
	deadline := time.Time{}
	if lockTimeout > 0 {
		deadline = time.Now().Add(lockTimeout)
	}
	for {
		conn, err := db.Conn(ctx)
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, serrors.Wrap(serrors.CodeStoreLocked, "SQLite connection interrupted by context", ctx.Err())
		}
		if !isSQLiteBusyErr(err) {
			return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to acquire SQLite connection", err)
		}
		if lockTimeout > 0 && !time.Now().Before(deadline) {
			return nil, serrors.Wrap(serrors.CodeStoreLocked, fmt.Sprintf("timed out waiting %v for SQLite lock", lockTimeout), err)
		}
		select {
		case <-ctx.Done():
			return nil, serrors.Wrap(serrors.CodeStoreLocked, "SQLite connection interrupted by context", ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func (b *sqliteBackend) initSchema(ctx context.Context, db *sql.DB) error {
	conn, err := acquireSQLiteConn(ctx, db, b.lockTimeout)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Fast path: skip write lock if schema is already initialized.
	var rawVersion string
	if err := conn.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&rawVersion); err == nil {
		return checkSchemaVersion(rawVersion)
	}

	if err := beginImmediate(ctx, conn, b.lockTimeout); err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	ddl := `
CREATE TABLE IF NOT EXISTS signatures (
  id TEXT PRIMARY KEY,
  label TEXT NOT NULL,
  variant TEXT NOT NULL,
  created_at TEXT NOT NULL,
  duration_seconds REAL NOT NULL,
  fingerprint BLOB NOT NULL
);
CREATE TABLE IF NOT EXISTS meta (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
INSERT OR IGNORE INTO meta (key, value) VALUES ('schema_version', '2');`
	if _, err := conn.ExecContext(ctx, ddl); err != nil {
		return mapSQLiteErr(err, "failed to initialize SQLite schema")
	}

	if err := conn.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&rawVersion); err != nil {
		return mapSQLiteErr(err, "failed to read SQLite schema_version")
	}
	if err := checkSchemaVersion(rawVersion); err != nil {
		return err
	}

	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return mapSQLiteErr(err, "failed to commit SQLite schema initialization")
	}
	committed = true
	return nil
}

func checkSchemaVersion(rawVersion string) error {
	ver, err := strconv.Atoi(strings.TrimSpace(rawVersion))
	if err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, fmt.Sprintf("invalid SQLite schema_version %q", rawVersion), err)
	}
	if ver > currentSchemaVersion {
		return serrors.New(
			serrors.CodeStoreIO,
			fmt.Sprintf("store schema version %d was written by a newer sonik", ver),
		)
	}
	return nil
}

func (b *sqliteBackend) Load(ctx context.Context) ([]fingerprint.Signature, error) {
	if _, err := b.verifyHeaderIfExists(); err != nil {
		return nil, err
	}

	db, err := b.ensureOpen(ctx)
	if err != nil {
		return nil, err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, mapSQLiteErr(err, "failed to acquire SQLite connection")
	}
	defer conn.Close()

	var dataVer int64
	if err := conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&dataVer); err != nil {
		return nil, mapSQLiteErr(err, "failed to query PRAGMA data_version")
	}

	rows, err := conn.QueryContext(ctx, `SELECT id, label, variant, created_at, duration_seconds, fingerprint FROM signatures ORDER BY rowid ASC`)
	if err != nil {
		return nil, mapSQLiteErr(err, "failed to query SQLite signatures")
	}
	defer rows.Close()

	sigs := make([]fingerprint.Signature, 0)
	for rows.Next() {
		var sig fingerprint.Signature
		var blob []byte
		if err := rows.Scan(&sig.ID, &sig.Label, &sig.Variant, &sig.CreatedAt, &sig.DurationSeconds, &blob); err != nil {
			return nil, mapSQLiteErr(err, "failed to scan SQLite signature")
		}
		fp, fpErr := unpackFingerprint(blob)
		if fpErr != nil {
			return nil, fpErr
		}
		sig.Fingerprint = fp
		sigs = append(sigs, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteErr(err, "failed to iterate SQLite signatures")
	}

	b.mu.Lock()
	b.lastDataVersion = dataVer
	b.hasLoaded = true
	b.mu.Unlock()
	return sigs, nil
}

func (b *sqliteBackend) Add(ctx context.Context, sigs []fingerprint.Signature) error {
	added, skipped, err := b.insertBatch(ctx, sigs, false)
	_ = added
	_ = skipped
	return err
}

func (b *sqliteBackend) AddSkipExisting(ctx context.Context, sigs []fingerprint.Signature) (int, int, error) {
	return b.insertBatch(ctx, sigs, true)
}

func (b *sqliteBackend) insertBatch(ctx context.Context, sigs []fingerprint.Signature, skipExisting bool) (int, int, error) {
	db, err := b.ensureOpen(ctx)
	if err != nil {
		return 0, 0, err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, 0, mapSQLiteErr(err, "failed to acquire SQLite connection")
	}
	defer conn.Close()

	if err := beginImmediate(ctx, conn, b.lockTimeout); err != nil {
		return 0, 0, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	existingIDs, err := loadIDsInTx(ctx, conn)
	if err != nil {
		return 0, 0, err
	}

	toInsert := make([]fingerprint.Signature, 0, len(sigs))
	skipped := 0
	for _, sig := range sigs {
		if _, exists := existingIDs[sig.ID]; exists {
			if skipExisting {
				skipped++
				continue
			}
			return 0, 0, serrors.New(serrors.CodeIDConflict, fmt.Sprintf("signature ID %q already exists in store", sig.ID))
		}
		existingIDs[sig.ID] = struct{}{}
		toInsert = append(toInsert, sig)
	}

	if len(toInsert) > 0 {
		stmt, err := conn.PrepareContext(ctx, `INSERT INTO signatures (id, label, variant, created_at, duration_seconds, fingerprint) VALUES (?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return 0, 0, mapSQLiteErr(err, "failed to prepare SQLite insert")
		}
		defer stmt.Close()

		for _, sig := range toInsert {
			if _, err := stmt.ExecContext(
				ctx,
				sig.ID,
				sig.Label,
				sig.Variant,
				sig.CreatedAt,
				sig.DurationSeconds,
				packFingerprint(sig.Fingerprint),
			); err != nil {
				return 0, 0, mapSQLiteErr(err, "failed to insert SQLite signature")
			}
		}
	}

	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return 0, 0, mapSQLiteErr(err, "failed to commit SQLite insert transaction")
	}
	committed = true
	return len(toInsert), skipped, nil
}

func readOnlySQLiteSignatures(filePath string) ([]fingerprint.Signature, error) {
	sigs, _, err := readOnlySQLiteInspect(filePath)
	return sigs, err
}

func readOnlySQLiteInspect(filePath string) ([]fingerprint.Signature, int, error) {
	b := newSQLiteBackend(filePath, 0)
	if _, err := b.verifyHeaderIfExists(); err != nil {
		return nil, 0, err
	}

	info, err := os.Stat(filePath)
	if err == nil && info.Size() == 0 {
		return []fingerprint.Signature{}, currentSchemaVersion, nil
	}

	absPath, err := filepath.Abs(filePath)
	if err != nil {
		absPath = filePath
	}
	dsn := "file:" + filepath.ToSlash(absPath) + "?mode=ro"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, 0, serrors.Wrap(serrors.CodeStoreIO, "failed to open SQLite database read-only", err)
	}
	defer db.Close()

	var rawVersion string
	if err := db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&rawVersion); err != nil {
		return nil, 0, mapSQLiteErr(err, "failed to read SQLite schema_version")
	}
	ver, err := strconv.Atoi(strings.TrimSpace(rawVersion))
	if err != nil {
		return nil, 0, serrors.Wrap(serrors.CodeStoreIO, fmt.Sprintf("invalid SQLite schema_version %q", rawVersion), err)
	}
	if ver > currentSchemaVersion {
		return nil, 0, serrors.New(
			serrors.CodeStoreIO,
			fmt.Sprintf("store schema version %d was written by a newer sonik", ver),
		)
	}

	rows, err := db.Query(`SELECT id, label, variant, created_at, duration_seconds, fingerprint FROM signatures ORDER BY rowid ASC`)
	if err != nil {
		return nil, 0, mapSQLiteErr(err, "failed to query SQLite signatures")
	}
	defer rows.Close()

	sigs := make([]fingerprint.Signature, 0)
	for rows.Next() {
		var sig fingerprint.Signature
		var blob []byte
		if err := rows.Scan(&sig.ID, &sig.Label, &sig.Variant, &sig.CreatedAt, &sig.DurationSeconds, &blob); err != nil {
			return nil, 0, mapSQLiteErr(err, "failed to scan SQLite signature")
		}
		fp, fpErr := unpackFingerprint(blob)
		if fpErr != nil {
			return nil, 0, fpErr
		}
		sig.Fingerprint = fp
		sigs = append(sigs, sig)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, mapSQLiteErr(err, "failed to iterate SQLite signatures")
	}
	return sigs, ver, nil
}

func (b *sqliteBackend) Remove(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	db, err := b.ensureOpen(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, mapSQLiteErr(err, "failed to acquire SQLite connection")
	}
	defer conn.Close()

	if err := beginImmediate(ctx, conn, b.lockTimeout); err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	existingIDs, err := loadIDsInTx(ctx, conn)
	if err != nil {
		return nil, err
	}

	var removed []string
	for _, id := range ids {
		if _, ok := existingIDs[id]; ok {
			if _, err := conn.ExecContext(ctx, `DELETE FROM signatures WHERE id = ?`, id); err != nil {
				return nil, mapSQLiteErr(err, "failed to delete SQLite signature")
			}
			removed = append(removed, id)
			delete(existingIDs, id)
		}
	}
	if len(removed) == 0 {
		return nil, nil
	}

	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return nil, mapSQLiteErr(err, "failed to commit SQLite delete transaction")
	}
	committed = true
	return removed, nil
}

func (b *sqliteBackend) RemoveByLabel(ctx context.Context, label string) ([]string, error) {
	db, err := b.ensureOpen(ctx)
	if err != nil {
		return nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, mapSQLiteErr(err, "failed to acquire SQLite connection")
	}
	defer conn.Close()

	if err := beginImmediate(ctx, conn, b.lockTimeout); err != nil {
		return nil, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), `ROLLBACK`)
		}
	}()

	rows, err := conn.QueryContext(ctx, `SELECT id FROM signatures WHERE label = ? ORDER BY rowid ASC`, label)
	if err != nil {
		return nil, mapSQLiteErr(err, "failed to query SQLite signatures by label")
	}
	var removed []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, mapSQLiteErr(err, "failed to scan SQLite signature ID")
		}
		removed = append(removed, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, mapSQLiteErr(err, "failed to iterate SQLite IDs")
	}
	_ = rows.Close()

	if len(removed) == 0 {
		return nil, nil
	}

	if _, err := conn.ExecContext(ctx, `DELETE FROM signatures WHERE label = ?`, label); err != nil {
		return nil, mapSQLiteErr(err, "failed to delete SQLite signatures by label")
	}

	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		return nil, mapSQLiteErr(err, "failed to commit SQLite delete-by-label transaction")
	}
	committed = true
	return removed, nil
}

func (b *sqliteBackend) Changed(ctx context.Context) (bool, error) {
	b.mu.Lock()
	db := b.db
	savedVer := b.lastDataVersion
	hasLoaded := b.hasLoaded
	b.mu.Unlock()

	if !hasLoaded {
		if _, err := os.Stat(b.path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, nil
			}
			return false, serrors.Wrap(serrors.CodeStoreIO, "failed to stat SQLite store", err)
		}
		return true, nil
	}
	if db == nil {
		return false, nil
	}

	var currentVer int64
	if err := db.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&currentVer); err != nil {
		return false, mapSQLiteErr(err, "failed to check PRAGMA data_version")
	}
	return currentVer != savedVer, nil
}

func (b *sqliteBackend) Close() error {
	b.mu.Lock()
	db := b.db
	b.db = nil
	b.mu.Unlock()
	if db == nil {
		return nil
	}
	// Checkpoint WAL frames into the main DB file before closing so sidecars can be removed cleanly.
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return db.Close()
}

func beginImmediate(ctx context.Context, conn *sql.Conn, lockTimeout time.Duration) error {
	deadline := time.Time{}
	if lockTimeout > 0 {
		deadline = time.Now().Add(lockTimeout)
	}
	for {
		_, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`)
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return serrors.Wrap(serrors.CodeStoreLocked, "SQLite lock interrupted by context", ctx.Err())
		}
		if !isSQLiteBusyErr(err) {
			return serrors.Wrap(serrors.CodeStoreIO, "failed to start SQLite transaction", err)
		}
		if lockTimeout > 0 && !time.Now().Before(deadline) {
			return serrors.Wrap(serrors.CodeStoreLocked, fmt.Sprintf("timed out waiting %v for SQLite lock", lockTimeout), err)
		}
		select {
		case <-ctx.Done():
			return serrors.Wrap(serrors.CodeStoreLocked, "SQLite lock interrupted by context", ctx.Err())
		case <-time.After(15 * time.Millisecond):
		}
	}
}

func loadIDsInTx(ctx context.Context, conn *sql.Conn) (map[string]struct{}, error) {
	rows, err := conn.QueryContext(ctx, `SELECT id FROM signatures`)
	if err != nil {
		return nil, mapSQLiteErr(err, "failed to query existing SQLite IDs")
	}
	defer rows.Close()

	ids := make(map[string]struct{})
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, mapSQLiteErr(err, "failed to scan existing SQLite ID")
		}
		ids[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, mapSQLiteErr(err, "failed to iterate existing SQLite IDs")
	}
	return ids, nil
}

func packFingerprint(fp []uint32) []byte {
	buf := make([]byte, len(fp)*4)
	for i, v := range fp {
		binary.LittleEndian.PutUint32(buf[i*4:(i+1)*4], v)
	}
	return buf
}

func unpackFingerprint(blob []byte) ([]uint32, error) {
	if len(blob)%4 != 0 {
		return nil, serrors.New(serrors.CodeStoreIO, fmt.Sprintf("corrupt SQLite fingerprint blob length %d (not multiple of 4)", len(blob)))
	}
	fp := make([]uint32, len(blob)/4)
	for i := range fp {
		fp[i] = binary.LittleEndian.Uint32(blob[i*4 : (i+1)*4])
	}
	return fp, nil
}

func isSQLiteBusyErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLITE_BUSY") || strings.Contains(msg, "database is locked") || strings.Contains(msg, "SQLITE_LOCKED")
}

func mapSQLiteErr(err error, msg string) error {
	if isSQLiteBusyErr(err) {
		return serrors.Wrap(serrors.CodeStoreLocked, msg, err)
	}
	return serrors.Wrap(serrors.CodeStoreIO, msg, err)
}
