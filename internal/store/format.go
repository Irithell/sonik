package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

// Format identifies a signature store serialization backend.
type Format string

const (
	FormatAuto   Format = "auto"
	FormatJSON   Format = "json"
	FormatJSONL  Format = "jsonl"
	FormatSQLite Format = "sqlite"
)

// ParseFormat validates a user-supplied store format name.
func ParseFormat(raw string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(FormatAuto):
		return FormatAuto, nil
	case string(FormatJSON):
		return FormatJSON, nil
	case string(FormatJSONL):
		return FormatJSONL, nil
	case string(FormatSQLite):
		return FormatSQLite, nil
	default:
		return "", serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("unsupported store format %q (must be auto, json, jsonl, or sqlite)", raw))
	}
}

// ResolveFormat resolves FormatAuto using the extension of filePath.
func ResolveFormat(format Format, filePath string) (Format, error) {
	parsed, err := ParseFormat(string(format))
	if err != nil {
		return "", err
	}
	if parsed != FormatAuto {
		return parsed, nil
	}
	switch strings.ToLower(filepath.Ext(filePath)) {
	case ".jsonl":
		return FormatJSONL, nil
	case ".db", ".sqlite", ".sqlite3":
		return FormatSQLite, nil
	default:
		return FormatJSON, nil
	}
}

// NewBackend constructs a Backend for filePath using the specified format and lockTimeout.
func NewBackend(filePath string, format Format, lockTimeout time.Duration) (Backend, error) {
	resolved, err := ResolveFormat(format, filePath)
	if err != nil {
		return nil, err
	}
	switch resolved {
	case FormatJSON:
		return newJSONBackend(filePath, lockTimeout), nil
	case FormatJSONL:
		return newJSONLBackend(filePath, lockTimeout), nil
	case FormatSQLite:
		return newSQLiteBackend(filePath, lockTimeout), nil
	default:
		return nil, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("unsupported store format %q", resolved))
	}
}

// ReadOnlySignatures loads signatures from an existing store file without creating files or .lock sidecars.
func ReadOnlySignatures(filePath string, format Format) ([]fingerprint.Signature, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("store file %s does not exist", filePath))
		}
		return nil, serrors.Wrap(serrors.CodeInvalidInput, fmt.Sprintf("failed to stat store file %s", filePath), err)
	}
	if info.IsDir() {
		return nil, serrors.New(serrors.CodeInvalidInput, fmt.Sprintf("store path %s is a directory", filePath))
	}

	resolved, err := ResolveFormat(format, filePath)
	if err != nil {
		return nil, err
	}
	switch resolved {
	case FormatJSON:
		sigs, _, err := newJSONBackend(filePath, 0).readFromDisk()
		return sigs, err
	case FormatJSONL:
		sigs, _, err := newJSONLBackend(filePath, 0).readFromDisk()
		return sigs, err
	case FormatSQLite:
		return readOnlySQLiteSignatures(filePath)
	default:
		return nil, serrors.New(serrors.CodeInvalidConfig, fmt.Sprintf("unsupported store format %q", resolved))
	}
}
