package medparse

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// ParseBatch parses a batch of HL7v2 messages from a raw string.
//
// Handles:
//   - FHS/BHS/BTS/FTS wrapped files (batch headers/trailers are stripped)
//   - Multiple messages separated by MSH segment headers
//
// Returns a slice of parsed Message objects.
func ParseBatch(raw string) ([]*Message, error) {
	raw = strings.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}

	return ParseBatchReader(strings.NewReader(raw))
}

// ParseBatchReader parses all HL7v2 messages from an io.Reader stream.
// Supports large batches with low memory overhead.
func ParseBatchReader(r io.Reader) ([]*Message, error) {
	return defaultParser.ParseBatchReader(r)
}

// BatchScanner scans messages sequentially from an io.Reader stream.
// It handles FHS/BHS/BTS/FTS batch wrappers and splits on MSH boundaries.
type BatchScanner struct {
	br       *bufio.Reader
	parser   *Parser
	maxBytes int
	current  strings.Builder
	msg      *Message
	err      error
	done     bool
}

// NewBatchScanner creates a new BatchScanner for the provided io.Reader using
// default ParseOptions (including the default 10 MiB per-message bound).
func NewBatchScanner(r io.Reader) *BatchScanner {
	return defaultParser.NewBatchScanner(r)
}

// Scan advances to the next message in the batch.
// Returns false when the batch is finished or an error occurs.
func (s *BatchScanner) Scan() bool {
	if s.done || s.err != nil {
		return false
	}

	for {
		line, eof, err := readHL7Line(s.br, s.maxBytes)
		if err != nil {
			if err == io.EOF {
				break
			}
			s.err = err
			return false
		}
		if isBlankString(line) {
			if eof {
				break
			}
			continue
		}

		switch {
		case isBatchWrapperSegment(line):
			// Skip batch and file headers/trailers.
			if eof {
				break
			}
			continue
		case isMSHSegment(line):
			if s.current.Len() > 0 {
				msg, parseErr := s.parser.ParseString(s.current.String())
				if parseErr != nil {
					s.err = parseErr
					return false
				}
				s.msg = msg
				s.current.Reset()
				if s.maxBytes > 0 && len(line) > s.maxBytes {
					s.err = &ParseError{
						Code:         ErrCodeLimitExceeded,
						Msg:          fmt.Sprintf("batch message exceeds max_message_bytes %d", s.maxBytes),
						SegmentIndex: -1,
					}
					return false
				}
				s.current.WriteString(line)
				if eof {
					// Next Scan() will observe io.EOF and flush this single-line MSH message.
					return true
				}
				return true
			}
			if s.maxBytes > 0 && len(line) > s.maxBytes {
				s.err = &ParseError{
					Code:         ErrCodeLimitExceeded,
					Msg:          fmt.Sprintf("batch message exceeds max_message_bytes %d", s.maxBytes),
					SegmentIndex: -1,
				}
				return false
			}
			s.current.WriteString(line)
		default:
			added := len(line)
			if s.current.Len() > 0 {
				added++
			}
			if s.maxBytes > 0 && s.current.Len()+added > s.maxBytes {
				s.err = &ParseError{
					Code:         ErrCodeLimitExceeded,
					Msg:          fmt.Sprintf("batch message exceeds max_message_bytes %d", s.maxBytes),
					SegmentIndex: -1,
				}
				return false
			}
			if s.current.Len() > 0 {
				s.current.WriteByte('\r')
			}
			s.current.WriteString(line)
		}

		if eof {
			break
		}
	}

	if s.current.Len() > 0 {
		msg, err := s.parser.ParseString(s.current.String())
		s.current.Reset()
		s.done = true
		if err != nil {
			s.err = err
			return false
		}
		s.msg = msg
		return true
	}

	s.done = true
	return false
}

// Message returns the most recently scanned message.
func (s *BatchScanner) Message() *Message {
	return s.msg
}

// Err returns the first non-EOF error encountered by the scanner.
func (s *BatchScanner) Err() error {
	return s.err
}

func readHL7Line(br *bufio.Reader, maxLineBytes int) (string, bool, error) {
	var buf []byte
	for {
		b, err := br.ReadByte()
		if err != nil {
			if err == io.EOF {
				if len(buf) == 0 {
					return "", true, io.EOF
				}
				return string(buf), true, nil
			}
			return "", false, err
		}
		if b == '\r' {
			if next, peekErr := br.Peek(1); peekErr == nil && len(next) == 1 && next[0] == '\n' {
				_, _ = br.ReadByte()
			}
			return string(buf), false, nil
		}
		if b == '\n' {
			return string(buf), false, nil
		}
		if maxLineBytes > 0 && len(buf) >= maxLineBytes {
			return "", false, &ParseError{
				Code:         ErrCodeLimitExceeded,
				Msg:          fmt.Sprintf("batch line exceeds max_message_bytes %d", maxLineBytes),
				SegmentIndex: -1,
			}
		}
		buf = append(buf, b)
	}
}
