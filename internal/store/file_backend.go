package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

type fileCodec interface {
	Decode(data []byte) ([]fingerprint.Signature, error)
	Encode(snapshot []fingerprint.Signature) ([]byte, error)
}

// fileBackend shares locking, fresh disk reads, atomic temp-file writes, and os.Stat
// change detection across line- and document-oriented file codecs (json and jsonl).
type fileBackend struct {
	path        string
	lockPath    string
	lockTimeout time.Duration
	codec       fileCodec
	infoMu      sync.Mutex
	lastInfo    os.FileInfo
}

func newFileBackend(filePath string, lockTimeout time.Duration, codec fileCodec) *fileBackend {
	return &fileBackend{
		path:        filePath,
		lockPath:    filePath + ".lock",
		lockTimeout: lockTimeout,
		codec:       codec,
	}
}

func (b *fileBackend) Load(_ context.Context) ([]fingerprint.Signature, error) {
	sigs, info, err := b.readFromDisk()
	if err != nil {
		return nil, err
	}

	b.infoMu.Lock()
	b.lastInfo = info
	b.infoMu.Unlock()

	return sigs, nil
}

func (b *fileBackend) Add(ctx context.Context, sigs []fingerprint.Signature) error {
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

func (b *fileBackend) AddSkipExisting(ctx context.Context, sigs []fingerprint.Signature) (int, int, error) {
	unlock, err := acquireFileLock(ctx, b.lockPath, b.lockTimeout)
	if err != nil {
		return 0, 0, err
	}
	defer unlock()

	existing, _, err := b.readFromDisk()
	if err != nil {
		return 0, 0, err
	}

	existingIDs := make(map[string]struct{}, len(existing)+len(sigs))
	for _, s := range existing {
		existingIDs[s.ID] = struct{}{}
	}

	toAdd := make([]fingerprint.Signature, 0, len(sigs))
	skipped := 0
	for _, s := range sigs {
		if _, exists := existingIDs[s.ID]; exists {
			skipped++
			continue
		}
		existingIDs[s.ID] = struct{}{}
		toAdd = append(toAdd, s)
	}

	if len(toAdd) == 0 {
		return 0, skipped, nil
	}

	updated := make([]fingerprint.Signature, 0, len(existing)+len(toAdd))
	updated = append(updated, existing...)
	updated = append(updated, toAdd...)

	info, err := b.writeAtomic(updated)
	if err != nil {
		return 0, 0, err
	}

	b.infoMu.Lock()
	b.lastInfo = info
	b.infoMu.Unlock()
	return len(toAdd), skipped, nil
}

func (b *fileBackend) Remove(ctx context.Context, ids []string) ([]string, error) {
	removeSet := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		removeSet[id] = struct{}{}
	}
	return b.removeWhere(ctx, func(sig fingerprint.Signature) bool {
		_, drop := removeSet[sig.ID]
		return drop
	})
}

func (b *fileBackend) RemoveByLabel(ctx context.Context, label string) ([]string, error) {
	return b.removeWhere(ctx, func(sig fingerprint.Signature) bool {
		return sig.Label == label
	})
}

func (b *fileBackend) removeWhere(ctx context.Context, match func(fingerprint.Signature) bool) ([]string, error) {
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
		if match(sig) {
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

func (b *fileBackend) Changed(_ context.Context) (bool, error) {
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

func (b *fileBackend) Close() error {
	return nil
}

func (b *fileBackend) readFromDisk() ([]fingerprint.Signature, os.FileInfo, error) {
	data, err := readFileShared(b.path)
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

	sigs, err := b.codec.Decode(data)
	if err != nil {
		return nil, nil, err
	}
	return sigs, info, nil
}

func (b *fileBackend) writeAtomic(snapshot []fingerprint.Signature) (os.FileInfo, error) {
	dir := filepath.Dir(b.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to create store directory", err)
	}

	body, err := b.codec.Encode(snapshot)
	if err != nil {
		return nil, err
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
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to replace signature store", err)
	}

	info, err := os.Stat(b.path)
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to stat signature store after write", err)
	}
	return info, nil
}

// RenameAtomic atomically replaces dst with src using platform-appropriate retry semantics.
func RenameAtomic(src, dst string) error {
	return renameFile(src, dst)
}
