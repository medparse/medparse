package medparse

import (
	"bytes"
	"fmt"
	"strings"
	"unicode/utf8"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// FramedMessage holds the verified wire-level framing result produced by Framer.
// Sanitization and parsing share Framer so both stages agree on segment boundaries,
// MSH-1/2 delimiters, charset normalization, and BOM/MLLP stripping.
type FramedMessage struct {
	Raw                  string
	Segments             []string
	Enc                  EncodingChars
	TranscodedFromLatin1 bool
	StrippedBOM          bool
	StrippedMLLP         bool
}

// Framer performs single-pass BOM/MLLP stripping, charset normalization,
// segment splitting, MSH delimiter extraction, and MSH boundary validation.
// Framer is immutable and safe for concurrent use.
type Framer struct {
	opts ParseOptions
}

// NewFramer validates opts and constructs an immutable Framer.
func NewFramer(opts ParseOptions) (*Framer, error) {
	norm, err := normalizeParseOptions(opts)
	if err != nil {
		return nil, err
	}
	return &Framer{opts: norm}, nil
}

// Options returns a copy of the normalized ParseOptions used by this Framer.
func (f *Framer) Options() ParseOptions {
	out, _ := normalizeParseOptions(f.opts)
	return out
}

// Frame strips BOM/MLLP wrappers, decodes charset, splits segments (without trimming
// field whitespace), validates MSH-1/2 encoding characters, and refuses multiple MSH
// segments inside a single message.
func (f *Framer) Frame(raw []byte) (FramedMessage, error) {
	if f.opts.MaxMessageBytes > 0 && len(raw) > f.opts.MaxMessageBytes {
		return FramedMessage{}, &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("message size %d exceeds max_message_bytes %d", len(raw), f.opts.MaxMessageBytes),
			SegmentIndex: -1,
		}
	}

	payload, strippedBOM, strippedMLLP, err := stripBOMAndMLLPBytes(raw)
	if err != nil {
		return FramedMessage{}, err
	}
	if len(payload) == 0 {
		return FramedMessage{}, &ParseError{
			Code:         ErrCodeEmpty,
			Msg:          "empty message",
			SegmentIndex: -1,
		}
	}

	text, transcoded, err := decodeCharset(payload, f.opts.Charset)
	if err != nil {
		return FramedMessage{}, err
	}

	segments := splitSegmentsBounded(text, f.opts.MaxSegments)
	if len(segments) == 0 {
		return FramedMessage{}, &ParseError{
			Code:         ErrCodeEmpty,
			Msg:          "no segments found",
			SegmentIndex: -1,
		}
	}
	if f.opts.MaxSegments > 0 && len(segments) > f.opts.MaxSegments {
		return FramedMessage{}, &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("segment count exceeds max_segments %d", f.opts.MaxSegments),
			SegmentIndex: f.opts.MaxSegments,
		}
	}

	enc, err := validateMSHHeader(segments[0])
	if err != nil {
		return FramedMessage{}, err
	}

	for i := 1; i < len(segments); i++ {
		if isMSHSegment(segments[i]) {
			return FramedMessage{}, &ParseError{
				Code:         ErrCodeMultipleMSH,
				Msg:          "multiple MSH segments in single message",
				Segment:      "MSH",
				SegmentIndex: i,
			}
		}
	}

	return FramedMessage{
		Raw:                  text,
		Segments:             segments,
		Enc:                  enc,
		TranscodedFromLatin1: transcoded,
		StrippedBOM:          strippedBOM,
		StrippedMLLP:         strippedMLLP,
	}, nil
}

// FrameMany frames one or more HL7v2 messages from a payload that may contain
// FHS/BHS/BTS/FTS batch wrappers or multiple MSH segments.
// If MultiMSHPolicy is MultiMSHRefuse and more than one MSH is present, ErrCodeMultipleMSH is returned.
func (f *Framer) FrameMany(raw []byte) ([]FramedMessage, error) {
	if f.opts.MaxMessageBytes > 0 && len(raw) > f.opts.MaxMessageBytes {
		return nil, &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("message size %d exceeds max_message_bytes %d", len(raw), f.opts.MaxMessageBytes),
			SegmentIndex: -1,
		}
	}

	payload, strippedBOM, strippedMLLP, err := stripBOMAndMLLPBytes(raw)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		return nil, &ParseError{
			Code:         ErrCodeEmpty,
			Msg:          "empty message",
			SegmentIndex: -1,
		}
	}

	text, transcoded, err := decodeCharset(payload, f.opts.Charset)
	if err != nil {
		return nil, err
	}

	allSegs := splitSegmentsBounded(text, 0)
	if len(allSegs) == 0 {
		return nil, &ParseError{
			Code:         ErrCodeEmpty,
			Msg:          "no segments found",
			SegmentIndex: -1,
		}
	}

	var batches [][]string
	var cur []string
	for i, seg := range allSegs {
		if isBlankString(seg) {
			continue
		}
		if isBatchWrapperSegment(seg) {
			continue
		}
		if isMSHSegment(seg) {
			if len(cur) > 0 {
				if f.opts.MultiMSH == MultiMSHRefuse {
					return nil, &ParseError{
						Code:         ErrCodeMultipleMSH,
						Msg:          "multiple MSH segments in single message",
						Segment:      "MSH",
						SegmentIndex: i,
					}
				}
				batches = append(batches, cur)
				cur = nil
			}
			cur = append(cur, seg)
			continue
		}
		if len(cur) == 0 {
			return nil, &ParseError{
				Code:         ErrCodeNoMSH,
				Msg:          "message must start with MSH segment",
				SegmentIndex: i,
			}
		}
		if f.opts.MaxSegments > 0 && len(cur)+1 > f.opts.MaxSegments {
			return nil, &ParseError{
				Code:         ErrCodeLimitExceeded,
				Msg:          fmt.Sprintf("segment count exceeds max_segments %d", f.opts.MaxSegments),
				SegmentIndex: len(cur),
			}
		}
		cur = append(cur, seg)
	}
	if len(cur) > 0 {
		batches = append(batches, cur)
	}

	if len(batches) == 0 {
		return nil, &ParseError{
			Code:         ErrCodeEmpty,
			Msg:          "no segments found",
			SegmentIndex: -1,
		}
	}

	out := make([]FramedMessage, len(batches))
	for i, segs := range batches {
		enc, err := validateMSHHeader(segs[0])
		if err != nil {
			return nil, err
		}
		out[i] = FramedMessage{
			Raw:                  strings.Join(segs, "\r"),
			Segments:             segs,
			Enc:                  enc,
			TranscodedFromLatin1: transcoded,
			StrippedBOM:          strippedBOM,
			StrippedMLLP:         strippedMLLP,
		}
	}
	return out, nil
}

func stripBOMAndMLLPBytes(raw []byte) (payload []byte, strippedBOM, strippedMLLP bool, err error) {
	payload = raw

	if bytes.HasPrefix(payload, utf8BOM) {
		payload = payload[len(utf8BOM):]
		strippedBOM = true
	}

	if len(payload) > 0 && payload[0] == mllpStart {
		strippedMLLP = true
		payload = payload[1:]

		// Trim optional trailing CR or CRLF only if immediately preceded by FS.
		if bytes.HasSuffix(payload, []byte{mllpEnd, '\r', '\n'}) {
			payload = payload[:len(payload)-3]
		} else if bytes.HasSuffix(payload, []byte{mllpEnd, '\r'}) {
			payload = payload[:len(payload)-2]
		} else if bytes.HasSuffix(payload, []byte{mllpEnd}) {
			payload = payload[:len(payload)-1]
		} else {
			return nil, strippedBOM, strippedMLLP, &ParseError{
				Code:         ErrCodeTruncatedMLLP,
				Msg:          "truncated MLLP frame: missing closing FS byte",
				SegmentIndex: -1,
			}
		}
	} else {
		// Also strip stray trailing MLLP FS trailer when VT was stripped upstream.
		if bytes.HasSuffix(payload, []byte{mllpEnd, '\r', '\n'}) {
			payload = payload[:len(payload)-3]
			strippedMLLP = true
		} else if bytes.HasSuffix(payload, []byte{mllpEnd, '\r'}) {
			payload = payload[:len(payload)-2]
			strippedMLLP = true
		} else if bytes.HasSuffix(payload, []byte{mllpEnd}) {
			payload = payload[:len(payload)-1]
			strippedMLLP = true
		}
	}

	if bytes.HasPrefix(payload, utf8BOM) {
		payload = payload[len(utf8BOM):]
		strippedBOM = true
	}

	return payload, strippedBOM, strippedMLLP, nil
}

func decodeCharset(payload []byte, policy CharsetPolicy) (string, bool, error) {
	if utf8.Valid(payload) {
		return string(payload), false, nil
	}
	if policy == CharsetStrictUTF8 {
		return "", false, &ParseError{
			Code:         ErrCodeInvalidUTF8,
			Msg:          "invalid UTF-8 byte sequence",
			SegmentIndex: -1,
		}
	}
	return transcodeLatin1ToUTF8(payload), true, nil
}

func transcodeLatin1ToUTF8(data []byte) string {
	var b strings.Builder
	b.Grow(len(data) * 2)
	for _, ch := range data {
		b.WriteRune(rune(ch))
	}
	return b.String()
}

func splitSegmentsBounded(raw string, maxSegments int) []string {
	var result []string
	start := 0
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\r' || raw[i] == '\n' {
			if i > start {
				result = append(result, raw[start:i])
				if maxSegments > 0 && len(result) > maxSegments {
					return result
				}
			}
			start = i + 1
		}
	}
	if start < len(raw) {
		result = append(result, raw[start:])
	}
	return result
}

func validateMSHHeader(first string) (EncodingChars, error) {
	if !strings.HasPrefix(first, "MSH") {
		return EncodingChars{}, &ParseError{
			Code:         ErrCodeNoMSH,
			Msg:          "message must start with MSH segment",
			SegmentIndex: 0,
		}
	}
	if len(first) < 8 {
		return EncodingChars{}, &ParseError{
			Code:         ErrCodeInvalidEncoding,
			Msg:          "MSH segment too short to extract encoding characters",
			Segment:      "MSH",
			SegmentIndex: 0,
		}
	}

	chars := [5]byte{first[3], first[4], first[5], first[6], first[7]}
	for idx, ch := range chars {
		if ch < 0x21 || ch > 0x7E {
			return EncodingChars{}, &ParseError{
				Code:         ErrCodeInvalidEncoding,
				Msg:          fmt.Sprintf("invalid non-printable MSH encoding character at position %d", idx+3),
				Segment:      "MSH",
				SegmentIndex: 0,
				Field:        2,
			}
		}
		for prev := 0; prev < idx; prev++ {
			if chars[prev] == ch {
				return EncodingChars{}, &ParseError{
					Code:         ErrCodeInvalidEncoding,
					Msg:          "duplicate delimiter character in MSH-1/MSH-2",
					Segment:      "MSH",
					SegmentIndex: 0,
					Field:        2,
				}
			}
		}
	}

	fieldSep := chars[0]
	// Accept MSH-2 with 4 chars followed by fieldSep (or EOF), or 5 chars (HL7 v2.7+ truncation char) followed by fieldSep.
	validEnd := len(first) == 8 ||
		first[8] == fieldSep ||
		(len(first) >= 10 && first[8] >= 0x21 && first[8] <= 0x7E && first[9] == fieldSep) ||
		(len(first) == 9 && first[8] >= 0x21 && first[8] <= 0x7E)
	if !validEnd {
		return EncodingChars{}, &ParseError{
			Code:         ErrCodeInvalidEncoding,
			Msg:          "malformed MSH-2 encoding characters length",
			Segment:      "MSH",
			SegmentIndex: 0,
			Field:        2,
		}
	}

	return EncodingChars{
		FieldSep:        chars[0],
		ComponentSep:    chars[1],
		RepetitionSep:   chars[2],
		EscapeChar:      chars[3],
		SubComponentSep: chars[4],
	}, nil
}

func isMSHSegment(seg string) bool {
	if !strings.HasPrefix(seg, "MSH") {
		return false
	}
	return len(seg) == 3 || seg[3] < 'A' || seg[3] > 'Z'
}

func isBatchWrapperSegment(seg string) bool {
	if len(seg) < 3 {
		return false
	}
	switch seg[:3] {
	case "FHS", "BHS", "BTS", "FTS":
		return len(seg) == 3 || seg[3] < 'A' || seg[3] > 'Z'
	default:
		return false
	}
}

func isBlankString(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
		default:
			return false
		}
	}
	return true
}
