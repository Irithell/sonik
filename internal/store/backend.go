package store

import (
	"context"

	"github.com/Irithell/sonik/internal/fingerprint"
)

// Backend defines persistence operations for signature storage.
type Backend interface {
	Load(ctx context.Context) ([]fingerprint.Signature, error)
	Add(ctx context.Context, sigs []fingerprint.Signature) error
	AddSkipExisting(ctx context.Context, sigs []fingerprint.Signature) (added int, skipped int, err error)
	Remove(ctx context.Context, ids []string) (removed []string, err error)
	RemoveByLabel(ctx context.Context, label string) (removed []string, err error)
	Changed(ctx context.Context) (bool, error)
	Close() error
}
