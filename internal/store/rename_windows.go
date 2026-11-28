//go:build windows

package store

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func renameFile(tmpPath, targetPath string) error {
	return retryWindowsSharingError(func() error {
		return os.Rename(tmpPath, targetPath)
	})
}

func readFileShared(path string) ([]byte, error) {
	var data []byte
	err := retryWindowsSharingError(func() error {
		var readErr error
		data, readErr = os.ReadFile(path)
		return readErr
	})
	return data, err
}

func retryWindowsSharingError(op func() error) error {
	const maxAttempts = 8
	const retryDelay = 15 * time.Millisecond

	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = op()
		if err == nil {
			return nil
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return err
		}
		if attempt < maxAttempts-1 {
			time.Sleep(retryDelay)
		}
	}
	return err
}
