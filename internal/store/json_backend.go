package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

const currentSchemaVersion = 2

type jsonPayload struct {
	Version    int                     `json:"version"`
	Signatures []fingerprint.Signature `json:"signatures"`
}

type jsonBackend struct {
	path        string
	lockPath    string
	lockTimeout time.Duration
	infoMu      sync.Mutex
	lastInfo    os.FileInfo
}

func newJSONBackend(filePath string, lockTimeout time.Duration) *jsonBackend {
	return &jsonBackend{
		path:        filePath,
		lockPath:    filePath + ".lock",
		lockTimeout: lockTimeout,
	}
}

func (b *jsonBackend) Load(_ context.Context) ([]fingerprint.Signature, error) {
	sigs, info, err := b.readFromDisk()
	if err != nil {
		return nil, err
	}

	b.infoMu.Lock()
	b.lastInfo = info
	b.infoMu.Unlock()

	return sigs, nil
}

func (b *jsonBackend) Add(ctx context.Context, sigs []fingerprint.Signature) error {
	unlock, err := acquireFileLock(ctx, b.lockPath, b.lockTimeout)
	if err != nil {
		return err
	}
	defer unlock()

	existing, _, err := b.readFromDisk()
	if err != nil {
		return err
	}

	existingIDs := make(map[string]struct{}, len(existing)+len(sigs))
	for _, s := range existing {
		existingIDs[s.ID] = struct{}{}
	}
	for _, s := range sigs {
		if _, exists := existingIDs[s.ID]; exists {
			return serrors.New(serrors.CodeIDConflict, fmt.Sprintf("signature ID %q already exists in store", s.ID))
		}
		existingIDs[s.ID] = struct{}{}
	}

	updated := make([]fingerprint.Signature, 0, len(existing)+len(sigs))
	updated = append(updated, existing...)
	updated = append(updated, sigs...)

	info, err := b.writeAtomic(updated)
	if err != nil {
		return err
	}

	b.infoMu.Lock()
	b.lastInfo = info
	b.infoMu.Unlock()
	return nil
}

func (b *jsonBackend) Remove(ctx context.Context, ids []string) ([]string, error) {
	unlock, err := acquireFileLock(ctx, b.lockPath, b.lockTimeout)
	if err != nil {
		return nil, err
	}
	defer unlock()

	existing, _, err := b.readFromDisk()
	if err != nil {
		return nil, err
	}

	removeSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		removeSet[id] = struct{}{}
	}

	kept := make([]fingerprint.Signature, 0, len(existing))
	removed := make([]string, 0, len(ids))
	for _, sig := range existing {
		if _, drop := removeSet[sig.ID]; drop {
			removed = append(removed, sig.ID)
			continue
		}
		kept = append(kept, sig)
	}

	if len(removed) == 0 {
		return nil, nil
	}

	info, err := b.writeAtomic(kept)
	if err != nil {
		return nil, err
	}

	b.infoMu.Lock()
	b.lastInfo = info
	b.infoMu.Unlock()
	return removed, nil
}

func (b *jsonBackend) RemoveByLabel(ctx context.Context, label string) ([]string, error) {
	unlock, err := acquireFileLock(ctx, b.lockPath, b.lockTimeout)
	if err != nil {
		return nil, err
	}
	defer unlock()

	existing, _, err := b.readFromDisk()
	if err != nil {
		return nil, err
	}

	kept := make([]fingerprint.Signature, 0, len(existing))
	var removed []string
	for _, sig := range existing {
		if sig.Label == label {
			removed = append(removed, sig.ID)
			continue
		}
		kept = append(kept, sig)
	}

	if len(removed) == 0 {
		return nil, nil
	}

	info, err := b.writeAtomic(kept)
	if err != nil {
		return nil, err
	}

	b.infoMu.Lock()
	b.lastInfo = info
	b.infoMu.Unlock()
	return removed, nil
}

func (b *jsonBackend) Changed(_ context.Context) (bool, error) {
	b.infoMu.Lock()
	saved := b.lastInfo
	b.infoMu.Unlock()

	info, err := os.Stat(b.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, serrors.Wrap(serrors.CodeStoreIO, "failed to stat signature store", err)
	}

	if saved == nil {
		return true, nil
	}

	changed := !info.ModTime().Equal(saved.ModTime()) ||
		info.Size() != saved.Size() ||
		!os.SameFile(info, saved)
	return changed, nil
}

func (b *jsonBackend) Close() error {
	return nil
}

func (b *jsonBackend) readFromDisk() ([]fingerprint.Signature, os.FileInfo, error) {
	data, err := os.ReadFile(b.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []fingerprint.Signature{}, nil, nil
		}
		return nil, nil, serrors.Wrap(serrors.CodeStoreIO, "failed to read signature store", err)
	}

	info, statErr := os.Stat(b.path)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, nil, serrors.Wrap(serrors.CodeStoreIO, "failed to stat signature store", statErr)
	}

	if len(bytes.TrimSpace(data)) == 0 {
		return []fingerprint.Signature{}, info, nil
	}

	var decoded jsonPayload
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, nil, serrors.Wrap(serrors.CodeStoreIO, "failed to parse signature store JSON", err)
	}

	if decoded.Version > currentSchemaVersion {
		return nil, nil, serrors.New(
			serrors.CodeStoreIO,
			fmt.Sprintf("store schema version %d was written by a newer sonik", decoded.Version),
		)
	}

	if decoded.Signatures == nil {
		return []fingerprint.Signature{}, info, nil
	}
	return decoded.Signatures, info, nil
}

func (b *jsonBackend) writeAtomic(snapshot []fingerprint.Signature) (os.FileInfo, error) {
	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to create store directory", err)
	}

	body, err := json.MarshalIndent(jsonPayload{
		Version:    currentSchemaVersion,
		Signatures: snapshot,
	}, "", "  ")
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to serialize signature store", err)
	}

	tmpFile, err := os.CreateTemp(dir, ".sonik-store-*.tmp")
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to create temporary store file", err)
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(body); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to write temporary store file", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to close temporary store file", err)
	}

	if err := renameFile(tmpPath, b.path); err != nil {
		_ = os.Remove(tmpPath)
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to atomically replace store file", err)
	}

	info, err := os.Stat(b.path)
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to stat replaced store file", err)
	}
	return info, nil
}
