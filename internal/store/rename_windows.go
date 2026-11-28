//go:build windows

package store

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

func renameFile(tmpPath, targetPath string) error {
	const maxAttempts = 5
	const retryDelay = 20 * time.Millisecond

	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err = os.Rename(tmpPath, targetPath)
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
