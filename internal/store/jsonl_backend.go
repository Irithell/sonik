package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"

	serrors "github.com/Irithell/sonik/internal/errors"
	"github.com/Irithell/sonik/internal/fingerprint"
)

type jsonlCodec struct{}

func newJSONLBackend(filePath string, lockTimeout time.Duration) *fileBackend {
	return newFileBackend(filePath, lockTimeout, jsonlCodec{})
}

func (jsonlCodec) Decode(data []byte) ([]fingerprint.Signature, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return []fingerprint.Signature{}, nil
	}
	if bytes.HasPrefix(data, sqliteHeaderMagic) {
		return nil, serrors.New(serrors.CodeStoreIO, "store file is a SQLite database, expected JSONL")
	}

	reader := bufio.NewReader(bytes.NewReader(data))
	sigs := make([]fingerprint.Signature, 0)
	lineNum := 0

	for {
		line, err := reader.ReadBytes('\n')
		if len(line) > 0 {
			lineNum++
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var sig fingerprint.Signature
				if unmarshalErr := json.Unmarshal(trimmed, &sig); unmarshalErr != nil {
					return nil, serrors.Wrap(
						serrors.CodeStoreIO,
						fmt.Sprintf("invalid JSONL record at line %d", lineNum),
						unmarshalErr,
					)
				}
				sigs = append(sigs, sig)
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, serrors.Wrap(serrors.CodeStoreIO, fmt.Sprintf("failed reading JSONL at line %d", lineNum), err)
		}
	}

	return sigs, nil
}

func (jsonlCodec) Encode(snapshot []fingerprint.Signature) ([]byte, error) {
	var buf bytes.Buffer
	for _, sig := range snapshot {
		line, err := json.Marshal(sig)
		if err != nil {
			return nil, serrors.Wrap(serrors.CodeStoreIO, "failed to serialize JSONL signature", err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}
