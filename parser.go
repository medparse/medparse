package medparse

import (
	"bufio"
	"fmt"
	"io"
)

var defaultParser = func() *Parser {
	p, err := NewParser(DefaultParseOptions())
	if err != nil {
		panic(err)
	}
	return p
}()

// Parser is an immutable, concurrency-safe HL7v2 message parser bound to a specific
// tenant/connection ParseOptions configuration and compiled Framer.
type Parser struct {
	opts   ParseOptions
	framer *Framer
}

// NewParser validates opts and creates an immutable Parser instance.
// All IANA timezone resolution (opts.DefaultLocationName) happens here rather than
// per-message, and there is no shared mutable global state.
func NewParser(opts ParseOptions) (*Parser, error) {
	framer, err := NewFramer(opts)
	if err != nil {
		return nil, err
	}
	return &Parser{
		opts:   framer.opts,
		framer: framer,
	}, nil
}

// Framer returns the immutable shared Framer used by this Parser.
func (p *Parser) Framer() *Framer {
	return p.framer
}

// Options returns a copy of this Parser's normalized ParseOptions.
func (p *Parser) Options() ParseOptions {
	return p.framer.Options()
}

// ParseBytes frames and parses a single raw HL7v2 message from bytes.
func (p *Parser) ParseBytes(raw []byte) (*Message, error) {
	framed, err := p.framer.Frame(raw)
	if err != nil {
		return nil, err
	}
	return p.ParseFramed(framed)
}

// ParseString frames and parses a single raw HL7v2 message from string.
func (p *Parser) ParseString(raw string) (*Message, error) {
	return p.ParseBytes([]byte(raw))
}

// ParseFramed parses an already-framed message produced by p.Framer().Frame.
func (p *Parser) ParseFramed(framed FramedMessage) (*Message, error) {
	segments := make([]Segment, 0, len(framed.Segments))
	enc := framed.Enc
	for idx, segStr := range framed.Segments {
		if len(segStr) == 0 {
			continue
		}
		seg, err := parseSegmentWithOptions(segStr, idx, &enc, &p.opts)
		if err != nil {
			return nil, err
		}
		segments = append(segments, seg)
	}

	return &Message{
		Raw:                  framed.Raw,
		Segments:             segments,
		Enc:                  enc,
		TranscodedFromLatin1: framed.TranscodedFromLatin1,
		defaultLocation:      p.opts.DefaultLocation,
	}, nil
}

// ParseMany parses a batch or multi-message payload according to p.Options().MultiMSH.
func (p *Parser) ParseMany(raw []byte) ([]*Message, error) {
	frames, err := p.framer.FrameMany(raw)
	if err != nil {
		return nil, err
	}
	msgs := make([]*Message, len(frames))
	for i, fm := range frames {
		m, err := p.ParseFramed(fm)
		if err != nil {
			return nil, err
		}
		msgs[i] = m
	}
	return msgs, nil
}

// ParseReader reads a bounded HL7v2 message from r and parses it.
func (p *Parser) ParseReader(r io.Reader) (*Message, error) {
	var data []byte
	var err error
	if p.opts.MaxMessageBytes > 0 {
		limit := int64(p.opts.MaxMessageBytes)
		data, err = io.ReadAll(io.LimitReader(r, limit+1))
		if err != nil {
			return nil, &ParseError{
				Code:         ErrCodeInvalidUTF8,
				Msg:          "reading message failed",
				SegmentIndex: -1,
			}
		}
		if len(data) > p.opts.MaxMessageBytes {
			return nil, &ParseError{
				Code:         ErrCodeLimitExceeded,
				Msg:          fmt.Sprintf("message exceeds max_message_bytes %d", p.opts.MaxMessageBytes),
				SegmentIndex: -1,
			}
		}
	} else {
		data, err = io.ReadAll(r)
		if err != nil {
			return nil, &ParseError{
				Msg:          "reading message failed",
				SegmentIndex: -1,
			}
		}
	}
	return p.ParseBytes(data)
}

// Validate checks a parsed Message against p.Options().RequiredSegments if configured,
// falling back to Message.Validate() when no tenant-specific rules are set.
func (p *Parser) Validate(msg *Message) error {
	if len(p.opts.RequiredSegments) == 0 {
		return msg.Validate()
	}
	eventType, trigger, err := msg.MessageType()
	if err != nil {
		return err
	}
	key := eventType + "_" + trigger
	required, ok := p.opts.RequiredSegments[key]
	if !ok {
		required, ok = p.opts.RequiredSegments[eventType]
		if !ok {
			return nil
		}
		key = eventType
	}
	present := make(map[string]bool, len(msg.Segments))
	for _, seg := range msg.Segments {
		present[seg.Name] = true
	}
	var missing []string
	for _, name := range required {
		if !present[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return &ValidationError{
			MessageType: key,
			Missing:     missing,
		}
	}
	return nil
}

// ParseTimestamp parses an HL7v2 timestamp using this Parser's configured DefaultLocation.
func (p *Parser) ParseTimestamp(raw string) (Timestamp, error) {
	return ParseHL7Timestamp(raw, p.opts.DefaultLocation)
}

// NewMLLPReader creates an MLLPReader bounded by p.Options().MaxMessageBytes.
func (p *Parser) NewMLLPReader(r io.Reader) *MLLPReader {
	return NewMLLPReaderWithMaxBytes(r, p.opts.MaxMessageBytes)
}

// NewBatchScanner creates a BatchScanner bound to this Parser's ParseOptions and MaxMessageBytes.
func (p *Parser) NewBatchScanner(r io.Reader) *BatchScanner {
	br, ok := r.(*bufio.Reader)
	if !ok {
		br = bufio.NewReader(r)
	}
	return &BatchScanner{
		br:       br,
		parser:   p,
		maxBytes: p.opts.MaxMessageBytes,
	}
}

// ParseBatchReader parses all HL7v2 messages from r using this Parser's ParseOptions.
func (p *Parser) ParseBatchReader(r io.Reader) ([]*Message, error) {
	scanner := p.NewBatchScanner(r)
	var results []*Message
	for scanner.Scan() {
		results = append(results, scanner.Message())
	}
	if err := scanner.Err(); err != nil {
		return nil, &ParseError{
			Code:         extractParseErrorCode(err),
			Msg:          "error parsing message in batch: " + err.Error(),
			SegmentIndex: -1,
		}
	}
	return results, nil
}

func extractParseErrorCode(err error) ErrorCode {
	for _, code := range []ErrorCode{
		ErrCodeLimitExceeded,
		ErrCodeInvalidUTF8,
		ErrCodeInvalidEscape,
		ErrCodeNoMSH,
		ErrCodeInvalidEncoding,
		ErrCodeMultipleMSH,
		ErrCodeEmpty,
	} {
		if HasErrorCode(err, code) {
			return code
		}
	}
	return ""
}
