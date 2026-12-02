// Package errors defines structured error codes and the [AppError] type.
package errors

import (
	"errors"
	"fmt"
)

// Code identifies an error condition in JSON responses.
type Code string

const (
	CodeInvalidConfig       Code = "ERR_INVALID_CONFIG"
	CodeInvalidInput        Code = "ERR_INVALID_INPUT"
	CodeInvalidRequest      Code = "ERR_INVALID_REQUEST"
	CodeNoAudioStream       Code = "ERR_NO_AUDIO_STREAM"
	CodeExtractionFailed    Code = "ERR_EXTRACTION_FAILED"
	CodeFingerprintFailed   Code = "ERR_FINGERPRINT_FAILED"
	CodeFingerprintTooShort Code = "ERR_FINGERPRINT_TOO_SHORT"
	CodeProcessTimeout      Code = "ERR_PROCESS_TIMEOUT"
	CodeDependencyMissing   Code = "ERR_DEPENDENCY_MISSING"
	CodeStoreIO             Code = "ERR_STORE_IO"
	CodeStoreLocked         Code = "ERR_STORE_LOCKED"
	CodeSignatureNotFound   Code = "ERR_SIGNATURE_NOT_FOUND"
	CodeIDConflict          Code = "ERR_ID_CONFLICT"
	CodeShuttingDown        Code = "ERR_SHUTTING_DOWN"
	CodeUpdateManaged       Code = "ERR_UPDATE_MANAGED"
)

// AppError pairs a [Code] with a message and an optional underlying cause.
type AppError struct {
	Code    Code   `json:"code"`
	Message string `json:"message"`
	Cause   error  `json:"-"`
}

// Error formats e as "CODE: message" or "CODE: message: cause".
func (e *AppError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Code, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// Unwrap returns the underlying cause of e.
func (e *AppError) Unwrap() error {
	return e.Cause
}

// New returns an [AppError] with the given code and message.
func New(code Code, message string) *AppError {
	return &AppError{
		Code:    code,
		Message: message,
	}
}

// Wrap returns an [AppError] wrapping cause with the given code and message.
func Wrap(code Code, message string, cause error) *AppError {
	return &AppError{
		Code:    code,
		Message: message,
		Cause:   cause,
	}
}

// ExtractCode returns the [Code] from err if it wraps an [AppError], or [CodeInvalidRequest] otherwise.
func ExtractCode(err error) Code {
	var appErr *AppError
	if errors.As(err, &appErr) {
		return appErr.Code
	}
	return CodeInvalidRequest
}
