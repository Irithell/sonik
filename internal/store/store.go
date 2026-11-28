// Package store persists [fingerprint.Signature] records behind a [Backend] interface.
package store

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

const defaultLockTimeout = 5 * time.Second

// Store caches [fingerprint.Signature] records in memory and delegates persistence to a [Backend].
type Store struct {
	backend    Backend
	mu         sync.RWMutex
	signatures []fingerprint.Signature
	loaded     bool
}

// New returns a [Store] backed by a JSON file at filePath with the default lock timeout.
func New(filePath string) *Store {
	return NewWithOptions(filePath, defaultLockTimeout)
}

// NewWithOptions returns a [Store] backed by filePath (format auto-detected by extension) with lockTimeout.
func NewWithOptions(filePath string, lockTimeout time.Duration) *Store {
	backend, err := NewBackend(filePath, FormatAuto, lockTimeout)
	if err != nil {
		backend = newJSONBackend(filePath, lockTimeout)
	}
	return NewWithBackend(backend)
}

// NewWithOptionsAndFormat returns a [Store] using the explicit format and lockTimeout.
func NewWithOptionsAndFormat(filePath string, format Format, lockTimeout time.Duration) (*Store, error) {
	backend, err := NewBackend(filePath, format, lockTimeout)
	if err != nil {
		return nil, err
	}
	return NewWithBackend(backend), nil
}

// NewWithBackend returns a [Store] using the provided [Backend].
func NewWithBackend(backend Backend) *Store {
	return &Store{
		backend: backend,
	}
}

// Load reads signatures from the backend into memory. Missing or empty files initialize an empty store.
func (s *Store) Load() error {
	sigs, err := s.backend.Load(context.Background())
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.signatures = sigs
	s.loaded = true
	s.mu.Unlock()
	return nil
}

// List returns a copy of all signatures currently in the store, reloading if the backend changed.
func (s *Store) List() ([]fingerprint.Signature, error) {
	if err := s.ensureFresh(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]fingerprint.Signature, len(s.signatures))
	copy(out, s.signatures)
	return out, nil
}

// Add assigns an ID and timestamp to sig, appends it to the store, and persists via the backend.
func (s *Store) Add(sig fingerprint.Signature) (fingerprint.Signature, error) {
	if err := s.ensureFresh(); err != nil {
		return fingerprint.Signature{}, err
	}

	id, err := newID()
	if err != nil {
		return fingerprint.Signature{}, serrors.Wrap(serrors.CodeStoreIO, "failed to generate signature ID", err)
	}

	sig.ID = id
	sig.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	if err := s.backend.Add(context.Background(), []fingerprint.Signature{sig}); err != nil {
		return fingerprint.Signature{}, err
	}

	if err := s.Load(); err != nil {
		return fingerprint.Signature{}, err
	}

	return sig, nil
}

// AddBatch persists sigs atomically via the backend, generating missing IDs and timestamps.
func (s *Store) AddBatch(sigs []fingerprint.Signature) error {
	if len(sigs) == 0 {
		return nil
	}
	if err := s.ensureFresh(); err != nil {
		return err
	}

	now := time.Now().UTC().Format(time.RFC3339)
	prepared := make([]fingerprint.Signature, len(sigs))
	copy(prepared, sigs)

	for i := range prepared {
		if prepared[i].ID == "" {
			id, err := newID()
			if err != nil {
				return serrors.Wrap(serrors.CodeStoreIO, "failed to generate signature ID", err)
			}
			prepared[i].ID = id
		}
		if prepared[i].CreatedAt == "" {
			prepared[i].CreatedAt = now
		}
	}

	if err := s.backend.Add(context.Background(), prepared); err != nil {
		return err
	}
	return s.Load()
}

// AddSkipExisting inserts non-conflicting signatures and returns added and skipped counts.
func (s *Store) AddSkipExisting(sigs []fingerprint.Signature) (int, int, error) {
	if len(sigs) == 0 {
		return 0, 0, nil
	}
	if err := s.ensureFresh(); err != nil {
		return 0, 0, err
	}

	added, skipped, err := s.backend.AddSkipExisting(context.Background(), sigs)
	if err != nil {
		return 0, 0, err
	}
	if added > 0 {
		if loadErr := s.Load(); loadErr != nil {
			return 0, 0, loadErr
		}
	}
	return added, skipped, nil
}

// Remove deletes the signature with the given id and persists via the backend.
func (s *Store) Remove(id string) error {
	if err := s.ensureFresh(); err != nil {
		return err
	}

	removed, err := s.backend.Remove(context.Background(), []string{id})
	if err != nil {
		return err
	}
	if len(removed) == 0 {
		return serrors.New(serrors.CodeSignatureNotFound, fmt.Sprintf("signature %s not found", id))
	}

	return s.Load()
}

// RemoveByLabel deletes all signatures matching label atomically and returns their IDs.
func (s *Store) RemoveByLabel(label string) ([]string, error) {
	if err := s.ensureFresh(); err != nil {
		return nil, err
	}

	removed, err := s.backend.RemoveByLabel(context.Background(), label)
	if err != nil {
		return nil, err
	}
	if len(removed) == 0 {
		return nil, serrors.New(serrors.CodeSignatureNotFound, fmt.Sprintf("no signatures found with label %q", label))
	}

	if err := s.Load(); err != nil {
		return nil, err
	}
	return removed, nil
}

// Close releases resources held by the underlying backend.
func (s *Store) Close() error {
	return s.backend.Close()
}

func (s *Store) ensureFresh() error {
	s.mu.RLock()
	loaded := s.loaded
	s.mu.RUnlock()

	if !loaded {
		return s.Load()
	}

	changed, err := s.backend.Changed(context.Background())
	if err != nil {
		return err
	}
	if changed {
		return s.Load()
	}
	return nil
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
