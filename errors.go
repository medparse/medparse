package medparse

import (
	"errors"
	"fmt"
)

// ErrorCode identifies a structured, PHI-free parse, framing, or config failure.
type ErrorCode string

const (
	ErrCodeEmpty            ErrorCode = "empty_message"
	ErrCodeNoMSH            ErrorCode = "missing_msh"
	ErrCodeInvalidEncoding  ErrorCode = "invalid_encoding"
	ErrCodeMultipleMSH      ErrorCode = "multiple_msh"
	ErrCodeInvalidUTF8      ErrorCode = "invalid_utf8"
	ErrCodeInvalidEscape    ErrorCode = "invalid_escape"
	ErrCodeLimitExceeded    ErrorCode = "limit_exceeded"
	ErrCodeTruncatedMLLP    ErrorCode = "truncated_mllp"
	ErrCodeInvalidTimestamp ErrorCode = "invalid_timestamp"
	ErrCodeInvalidNumeric   ErrorCode = "invalid_numeric"
	ErrCodeInvalidPath      ErrorCode = "invalid_path"
	ErrCodeExplicitNull     ErrorCode = "explicit_null"
	ErrCodeAmbiguousPatient ErrorCode = "ambiguous_patient"
	ErrCodeConfig           ErrorCode = "invalid_config"
)

// Sentinel errors for use with errors.Is.
var (
	// ErrParse indicates a message parsing failure.
	ErrParse = errors.New("parse error")

	// ErrNotFound indicates a segment name was not found.
	ErrNotFound = errors.New("not found")

	// ErrIndex indicates a 1-based index was out of range.
	ErrIndex = errors.New("index out of range")
)

// IndexError is returned when a 1-based index is out of range.
type IndexError struct {
	Type  string // "field", "component", or "sub-component"
	Index int
	Max   int
}

func (e *IndexError) Error() string {
	return fmt.Sprintf("%s index %d out of range (1..%d)", e.Type, e.Index, e.Max)
}

func (e *IndexError) Unwrap() error {
	return ErrIndex
}

// KeyError is returned when a segment name is not found.
type KeyError struct {
	Name string
}

func (e *KeyError) Error() string {
	return fmt.Sprintf("segment '%s' not found", e.Name)
}

func (e *KeyError) Unwrap() error {
	return ErrNotFound
}

// ParseError is returned when framing, parsing, or path compilation fails.
// It carries structured error codes and coordinates without raw PHI content.
type ParseError struct {
	Code         ErrorCode
	Msg          string
	Segment      string
	SegmentIndex int // 0-based when >= 0; unset ParseErrors constructed as &ParseError{Msg: ...} default to 0 unless Segment != ""
	Field        int // 1-based when > 0
	Component    int // 1-based when > 0
}

func (e *ParseError) Error() string {
	msg := e.Msg
	if msg == "" && e.Code != "" {
		msg = string(e.Code)
	}
	if e.Segment != "" {
		if e.Field > 0 && e.Component > 0 {
			return fmt.Sprintf("%s (at %s[%d]-%d.%d)", msg, e.Segment, e.SegmentIndex, e.Field, e.Component)
		}
		if e.Field > 0 {
			return fmt.Sprintf("%s (at %s[%d]-%d)", msg, e.Segment, e.SegmentIndex, e.Field)
		}
		return fmt.Sprintf("%s (at %s[%d])", msg, e.Segment, e.SegmentIndex)
	}
	if e.Code != "" && e.Msg != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Msg)
	}
	return msg
}

func (e *ParseError) Unwrap() error {
	return ErrParse
}

// HasErrorCode reports whether err or any wrapped error is a *ParseError with the given code.
func HasErrorCode(err error, code ErrorCode) bool {
	var pe *ParseError
	if errors.As(err, &pe) {
		return pe.Code == code
	}
	return false
}

// ValidationError describes a validation failure for a message.
type ValidationError struct {
	MessageType string
	Missing     []string // segment names that are required but missing
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("message type %s: missing required segments: %v", e.MessageType, e.Missing)
}

func (e *ValidationError) Unwrap() error {
	return ErrParse
}
