//go:build unix

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
)

const lockPollInterval = 15 * time.Millisecond

func acquireFileLock(ctx context.Context, lockPath string, timeout time.Duration) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to create lock directory", err)
	}

	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to open store lock file", err)
	}

	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}

	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}

		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to acquire store lock", err)
		}

		if !deadline.IsZero() && !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, serrors.New(serrors.CodeStoreLocked, "timed out waiting for store lock")
		}

		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, serrors.Wrap(serrors.CodeStoreLocked, "context cancelled while waiting for store lock", ctx.Err())
		case <-time.After(lockPollInterval):
		}
	}
}
