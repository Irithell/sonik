package store

import (
	"bytes"
	"encoding/json"
	"fmt"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

const currentSchemaVersion = 2

var sqliteHeaderMagic = []byte("SQLite format 3\x00")

type jsonPayload struct {
	Version    int                     `json:"version"`
	Signatures []fingerprint.Signature `json:"signatures"`
}

type jsonCodec struct{}

func newJSONBackend(filePath string, lockTimeout time.Duration) *fileBackend {
	return newFileBackend(filePath, lockTimeout, jsonCodec{})
}

func (jsonCodec) Decode(data []byte) ([]fingerprint.Signature, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []fingerprint.Signature{}, nil
	}
	if bytes.HasPrefix(data, sqliteHeaderMagic) {
		return nil, serrors.New(serrors.CodeStoreIO, "store file is a SQLite database, expected JSON")
	}

	var decoded jsonPayload
	if err := json.Unmarshal(data, &decoded); err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to parse signature store JSON", err)
	}

	if decoded.Version > currentSchemaVersion {
		return nil, serrors.New(
			serrors.CodeStoreIO,
			fmt.Sprintf("store schema version %d was written by a newer sonik", decoded.Version),
		)
	}

	if decoded.Signatures == nil {
		return []fingerprint.Signature{}, nil
	}
	return decoded.Signatures, nil
}

func (jsonCodec) Encode(snapshot []fingerprint.Signature) ([]byte, error) {
	body, err := json.MarshalIndent(jsonPayload{
		Version:    currentSchemaVersion,
		Signatures: snapshot,
	}, "", "  ")
	if err != nil {
		return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to serialize signature store", err)
	}
	return body, nil
}
