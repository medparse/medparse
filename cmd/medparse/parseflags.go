package main

import (
	"flag"

	"github.com/medparse/medparse"
)

type parseFlags struct {
	strictUTF8    bool
	strictEscapes bool
	tz            string
	maxBytes      int
}

func registerParseFlags(fs *flag.FlagSet) *parseFlags {
	pf := &parseFlags{}
	fs.BoolVar(&pf.strictUTF8, "strict-utf8", false, "Reject inputs containing invalid UTF-8 bytes")
	fs.BoolVar(&pf.strictEscapes, "strict-escapes", false, "Reject malformed or unrecognized HL7 escape sequences")
	fs.StringVar(&pf.tz, "tz", "", "Default IANA timezone for timestamps without offsets (e.g. America/New_York)")
	fs.IntVar(&pf.maxBytes, "max-bytes", 0, "Maximum HL7 message size in bytes (0 uses default 10 MiB)")
	return pf
}

func (pf *parseFlags) hasOverrides() bool {
	return pf.strictUTF8 || pf.strictEscapes || pf.tz != "" || pf.maxBytes != 0
}

func (pf *parseFlags) options() medparse.ParseOptions {
	opts := medparse.DefaultParseOptions()
	if pf.strictUTF8 {
		opts.Charset = medparse.CharsetStrictUTF8
	}
	if pf.strictEscapes {
		opts.Escapes = medparse.EscapeStrict
	}
	if pf.tz != "" {
		opts.DefaultLocationName = pf.tz
	}
	if pf.maxBytes != 0 {
		opts.MaxMessageBytes = pf.maxBytes
	}
	return opts
}

func (pf *parseFlags) parser() (*medparse.Parser, error) {
	return medparse.NewParser(pf.options())
}

func (pf *parseFlags) applyExplicit(fs *flag.FlagSet, dst *medparse.ParseOptions) {
	if fs == nil {
		return
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "strict-utf8":
			if pf.strictUTF8 {
				dst.Charset = medparse.CharsetStrictUTF8
			} else {
				dst.Charset = medparse.CharsetUTF8WithLatin1Fallback
			}
		case "strict-escapes":
			if pf.strictEscapes {
				dst.Escapes = medparse.EscapeStrict
			} else {
				dst.Escapes = medparse.EscapeLenient
			}
		case "tz":
			dst.DefaultLocationName = pf.tz
			dst.DefaultLocation = nil
		case "max-bytes":
			dst.MaxMessageBytes = pf.maxBytes
		}
	})
}
