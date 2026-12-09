package medparse

import (
	"fmt"
	"time"
)

const (
	defaultMaxMessageBytes = 10 << 20 // 10 MiB
	defaultMaxSegments     = 100_000
	defaultMaxRepetitions  = 1_000
)

// CharsetPolicy controls how non-UTF-8 wire bytes are handled during framing.
type CharsetPolicy string

const (
	// CharsetUTF8WithLatin1Fallback accepts valid UTF-8 and transcodes invalid
	// UTF-8 byte sequences as ISO-8859-1 (Latin-1). This is the zero-value default.
	CharsetUTF8WithLatin1Fallback CharsetPolicy = "utf8_latin1_fallback"

	// CharsetStrictUTF8 rejects inputs containing invalid UTF-8 sequences.
	CharsetStrictUTF8 CharsetPolicy = "strict_utf8"
)

// MultiMSHPolicy controls behavior when an input contains more than one MSH segment.
type MultiMSHPolicy string

const (
	// MultiMSHRefuse rejects inputs with more than one MSH segment when parsing a
	// single message. This is the zero-value default.
	MultiMSHRefuse MultiMSHPolicy = "refuse"

	// MultiMSHSplit permits splitting batches of MSH-delimited messages in FrameMany/ParseMany.
	MultiMSHSplit MultiMSHPolicy = "split"
)

// EscapePolicy controls how unrecognized or malformed HL7 escape sequences are handled.
type EscapePolicy string

const (
	// EscapeLenient preserves unknown or malformed escape sequences literally.
	// This is the zero-value default.
	EscapeLenient EscapePolicy = "lenient"

	// EscapeStrict rejects unterminated, empty, invalid hex, or unknown escapes.
	EscapeStrict EscapePolicy = "strict"
)

// ParseOptions configures an immutable Framer or Parser instance for a single
// tenant, connection, or customer profile.
//
// All zero values select safe defaults. Negative resource limits disable the
// corresponding limit; 0 selects the built-in default bound.
type ParseOptions struct {
	Charset             CharsetPolicy       `json:"charset,omitempty"`
	MultiMSH            MultiMSHPolicy      `json:"multi_msh,omitempty"`
	Escapes             EscapePolicy        `json:"escapes,omitempty"`
	DefaultLocationName string              `json:"default_timezone,omitempty"`
	DefaultLocation     *time.Location      `json:"-"`
	MaxMessageBytes     int                 `json:"max_message_bytes,omitempty"`
	MaxSegments         int                 `json:"max_segments,omitempty"`
	MaxRepetitions      int                 `json:"max_repetitions,omitempty"`
	RequiredSegments    map[string][]string `json:"required_segments,omitempty"`
}

// DefaultParseOptions returns the default multi-tenant ParseOptions.
func DefaultParseOptions() ParseOptions {
	return ParseOptions{
		Charset:         CharsetUTF8WithLatin1Fallback,
		MultiMSH:        MultiMSHRefuse,
		Escapes:         EscapeLenient,
		MaxMessageBytes: defaultMaxMessageBytes,
		MaxSegments:     defaultMaxSegments,
		MaxRepetitions:  defaultMaxRepetitions,
	}
}

func normalizeParseOptions(opts ParseOptions) (ParseOptions, error) {
	out := opts

	switch out.Charset {
	case "", CharsetUTF8WithLatin1Fallback:
		out.Charset = CharsetUTF8WithLatin1Fallback
	case CharsetStrictUTF8:
	default:
		return ParseOptions{}, &ParseError{
			Code: ErrCodeConfig,
			Msg:  fmt.Sprintf("unsupported charset policy %q", out.Charset),
		}
	}

	switch out.MultiMSH {
	case "", MultiMSHRefuse:
		out.MultiMSH = MultiMSHRefuse
	case MultiMSHSplit:
	default:
		return ParseOptions{}, &ParseError{
			Code: ErrCodeConfig,
			Msg:  fmt.Sprintf("unsupported multi_msh policy %q", out.MultiMSH),
		}
	}

	switch out.Escapes {
	case "", EscapeLenient:
		out.Escapes = EscapeLenient
	case EscapeStrict:
	default:
		return ParseOptions{}, &ParseError{
			Code: ErrCodeConfig,
			Msg:  fmt.Sprintf("unsupported escape policy %q", out.Escapes),
		}
	}

	if out.DefaultLocation == nil && out.DefaultLocationName != "" {
		loc, err := time.LoadLocation(out.DefaultLocationName)
		if err != nil {
			return ParseOptions{}, &ParseError{
				Code: ErrCodeConfig,
				Msg:  fmt.Sprintf("invalid default_timezone %q", out.DefaultLocationName),
			}
		}
		out.DefaultLocation = loc
	}

	if out.MaxMessageBytes == 0 {
		out.MaxMessageBytes = defaultMaxMessageBytes
	}
	if out.MaxSegments == 0 {
		out.MaxSegments = defaultMaxSegments
	}
	if out.MaxRepetitions == 0 {
		out.MaxRepetitions = defaultMaxRepetitions
	}

	if len(opts.RequiredSegments) > 0 {
		cloned := make(map[string][]string, len(opts.RequiredSegments))
		for k, segs := range opts.RequiredSegments {
			cp := make([]string, len(segs))
			copy(cp, segs)
			cloned[k] = cp
		}
		out.RequiredSegments = cloned
	}

	return out, nil
}
