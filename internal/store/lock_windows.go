//go:build windows

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"golang.org/x/sys/windows"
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

	var ol windows.Overlapped
	for {
		err := windows.LockFileEx(
			windows.Handle(f.Fd()),
			windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
			0,
			1,
			0,
			&ol,
		)
		if err == nil {
			return func() {
				_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ol)
				_ = f.Close()
			}, nil
		}

		if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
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
