// Package audiofiles discovers and orders supported audio files from paths and directories.
package audiofiles

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	serrors "github.com/Irithell/sonik/internal/errors"
)

// SupportedExtensions lists the lowercase audio file extensions recognized by sonik directory scans.
var SupportedExtensions = []string{
	".ogg", ".opus", ".mp3", ".wav", ".flac", ".m4a", ".aac", ".wma",
}

var supportedExtSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(SupportedExtensions))
	for _, ext := range SupportedExtensions {
		m[ext] = struct{}{}
	}
	return m
}()

// IsSupported reports whether path has a recognized audio extension (case-insensitive).
func IsSupported(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	_, ok := supportedExtSet[ext]
	return ok
}

// ExpandDir returns sorted supported audio file paths inside dir.
// If recursive is true, subdirectories are walked; otherwise only top-level entries are returned.
func ExpandDir(dir string, recursive bool) ([]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("directory %s does not exist", dir))
		}
		return nil, serrors.Wrap(serrors.CodeInvalidInput, fmt.Sprintf("failed to stat directory %s", dir), err)
	}
	if !info.IsDir() {
		return nil, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("path %s is not a directory", dir))
	}

	var files []string
	if recursive {
		walkErr := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() && IsSupported(path) {
				files = append(files, path)
			}
			return nil
		})
		if walkErr != nil {
			return nil, serrors.Wrap(serrors.CodeInvalidInput, fmt.Sprintf("failed to walk directory %s", dir), walkErr)
		}
	} else {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, serrors.Wrap(serrors.CodeInvalidInput, fmt.Sprintf("failed to read directory %s", dir), err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			p := filepath.Join(dir, entry.Name())
			if IsSupported(p) {
				files = append(files, p)
			}
		}
	}

	sort.Strings(files)
	return files, nil
}
