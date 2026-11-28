package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

// Inspection summarizes read-only metadata about a single store file.
type Inspection struct {
	Format        Format `json:"format"`
	Exists        bool   `json:"exists"`
	Readable      bool   `json:"readable"`
	SchemaVersion *int   `json:"schema_version,omitempty"`
	Signatures    int    `json:"signatures"`
	Error         string `json:"error,omitempty"`
}

// InspectReadOnly inspects a store file without creating any missing files or locks.
func InspectReadOnly(filePath string, format Format) Inspection {
	resolved, err := ResolveFormat(format, filePath)
	if err != nil {
		return Inspection{Error: err.Error()}
	}
	out := Inspection{Format: resolved}

	info, err := os.Stat(filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return out
		}
		out.Error = err.Error()
		return out
	}
	out.Exists = true
	if info.IsDir() {
		out.Error = "path is a directory"
		return out
	}

	switch resolved {
	case FormatJSON:
		data, readErr := os.ReadFile(filePath)
		if readErr != nil {
			out.Error = readErr.Error()
			return out
		}
		if len(bytes.TrimSpace(data)) == 0 {
			out.Readable = true
			return out
		}
		if bytes.HasPrefix(data, sqliteHeaderMagic) {
			out.Error = "store file is a SQLite database, expected JSON"
			return out
		}
		var decoded jsonPayload
		if err := json.Unmarshal(data, &decoded); err != nil {
			out.Error = err.Error()
			return out
		}
		ver := decoded.Version
		if ver == 0 {
			ver = 1
		}
		out.SchemaVersion = &ver
		if decoded.Version > currentSchemaVersion {
			out.Error = fmt.Sprintf("store schema version %d was written by a newer sonik", decoded.Version)
			return out
		}
		out.Readable = true
		out.Signatures = len(decoded.Signatures)
		return out
	case FormatJSONL:
		data, readErr := os.ReadFile(filePath)
		if readErr != nil {
			out.Error = readErr.Error()
			return out
		}
		sigs, decErr := (jsonlCodec{}).Decode(data)
		if decErr != nil {
			out.Error = decErr.Error()
			return out
		}
		out.Readable = true
		out.Signatures = len(sigs)
		return out
	case FormatSQLite:
		sigs, ver, sqErr := readOnlySQLiteInspect(filePath)
		if sqErr != nil {
			out.Error = sqErr.Error()
			return out
		}
		out.Readable = true
		out.SchemaVersion = &ver
		out.Signatures = len(sigs)
		return out
	default:
		out.Error = fmt.Sprintf("unsupported store format %q", resolved)
		return out
	}
}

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
