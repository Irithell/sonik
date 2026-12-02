package errors

import (
	stderrors "errors"
	"strings"
	"testing"
)

func TestAppError_FormattingAllCatalogCodes(t *testing.T) {
	codes := []Code{
		CodeInvalidConfig,
		CodeInvalidInput,
		CodeInvalidRequest,
		CodeNoAudioStream,
		CodeExtractionFailed,
		CodeFingerprintFailed,
		CodeFingerprintTooShort,
		CodeProcessTimeout,
		CodeDependencyMissing,
		CodeStoreIO,
		CodeStoreLocked,
		CodeSignatureNotFound,
		CodeIDConflict,
		CodeShuttingDown,
		CodeUpdateManaged,
	}

	for _, code := range codes {
		err := New(code, "details")
		expectedPrefix := string(code) + ": "
		if !strings.HasPrefix(err.Error(), expectedPrefix) {
			t.Fatalf("expected prefix %q, got %q", expectedPrefix, err.Error())
		}
		if ExtractCode(err) != code {
			t.Fatalf("expected code %s, got %s", code, ExtractCode(err))
		}
	}
}

func TestExtractCode_UnknownAndWrapped(t *testing.T) {
	cause := stderrors.New("root cause")
	wrapped := Wrap(CodeStoreIO, "write failed", cause)
	if !stderrors.Is(wrapped, cause) {
		t.Fatal("expected wrapped error to unwrap to cause")
	}
	if ExtractCode(wrapped) != CodeStoreIO {
		t.Fatalf("expected %s, got %s", CodeStoreIO, ExtractCode(wrapped))
	}

	plain := stderrors.New("plain error")
	if ExtractCode(plain) != CodeInvalidRequest {
		t.Fatalf("expected fallback %s, got %s", CodeInvalidRequest, ExtractCode(plain))
	}
}
