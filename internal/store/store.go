// Package store persists [fingerprint.Signature] records in JSON with atomic file replacement.
package store

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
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

type payload struct {
	Version    int                     `json:"version"`
	UpdatedAt  string                  `json:"updated_at"`
	Signatures []fingerprint.Signature `json:"signatures"`
}

// Store caches [fingerprint.Signature] records in memory and serializes atomic writes to disk.
type Store struct {
	path       string
	mu         sync.RWMutex
	writeMu    sync.Mutex
	signatures []fingerprint.Signature
	loaded     bool
}

// New returns a [Store] backed by filePath.
func New(filePath string) *Store {
	return &Store{
		path: filePath,
	}
}

// Load reads signatures from disk into memory. Missing or empty files initialize an empty store.
func (s *Store) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.signatures = []fingerprint.Signature{}
			s.loaded = true
			return nil
		}
		return serrors.Wrap(serrors.CodeStoreIO, "failed to read signature store", err)
	}

	if len(bytes.TrimSpace(data)) == 0 {
		s.signatures = []fingerprint.Signature{}
		s.loaded = true
		return nil
	}

	var decoded payload
	if err := json.Unmarshal(data, &decoded); err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to parse signature store JSON", err)
	}

	if decoded.Signatures == nil {
		s.signatures = []fingerprint.Signature{}
	} else {
		s.signatures = decoded.Signatures
	}
	s.loaded = true
	return nil
}

// List returns a copy of all signatures currently in the store.
func (s *Store) List() ([]fingerprint.Signature, error) {
	if err := s.ensureLoaded(); err != nil {
		return nil, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]fingerprint.Signature, len(s.signatures))
	copy(out, s.signatures)
	return out, nil
}

// Add assigns an ID and timestamp to sig, appends it to the store, and persists to disk.
func (s *Store) Add(sig fingerprint.Signature) (fingerprint.Signature, error) {
	if err := s.ensureLoaded(); err != nil {
		return fingerprint.Signature{}, err
	}

	id, err := newID()
	if err != nil {
		return fingerprint.Signature{}, serrors.Wrap(serrors.CodeStoreIO, "failed to generate signature ID", err)
	}

	sig.ID = id
	sig.CreatedAt = time.Now().UTC().Format(time.RFC3339)

	s.mu.Lock()
	s.signatures = append(s.signatures, sig)
	snapshot := make([]fingerprint.Signature, len(s.signatures))
	copy(snapshot, s.signatures)
	s.mu.Unlock()

	if err := s.persist(snapshot); err != nil {
		return fingerprint.Signature{}, err
	}

	return sig, nil
}

// Remove deletes the signature with the given id and persists the updated store.
func (s *Store) Remove(id string) error {
	if err := s.ensureLoaded(); err != nil {
		return err
	}

	s.mu.Lock()
	idx := -1
	for i, sig := range s.signatures {
		if sig.ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		s.mu.Unlock()
		return serrors.New(serrors.CodeSignatureNotFound, fmt.Sprintf("signature %s not found", id))
	}

	s.signatures = append(s.signatures[:idx], s.signatures[idx+1:]...)
	snapshot := make([]fingerprint.Signature, len(s.signatures))
	copy(snapshot, s.signatures)
	s.mu.Unlock()

	return s.persist(snapshot)
}

func (s *Store) ensureLoaded() error {
	s.mu.RLock()
	loaded := s.loaded
	s.mu.RUnlock()
	if loaded {
		return nil
	}
	return s.Load()
}

func (s *Store) persist(snapshot []fingerprint.Signature) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to create store directory", err)
	}

	body, err := json.MarshalIndent(payload{
		Version:    1,
		UpdatedAt:  time.Now().UTC().Format(time.RFC3339),
		Signatures: snapshot,
	}, "", "  ")
	if err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to serialize signature store", err)
	}

	tmpFile, err := os.CreateTemp(dir, ".sonik-store-*.tmp")
	if err != nil {
		return serrors.Wrap(serrors.CodeStoreIO, "failed to create temporary store file", err)
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(body); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to write temporary store file", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to close temporary store file", err)
	}

	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return serrors.Wrap(serrors.CodeStoreIO, "failed to atomically replace store file", err)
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
