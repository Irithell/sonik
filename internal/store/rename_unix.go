//go:build unix

package store

import "os"

func renameFile(tmpPath, targetPath string) error {
	return os.Rename(tmpPath, targetPath)
}
