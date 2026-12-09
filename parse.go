package medparse

import (
	"fmt"
	"io"
	"strings"
)

// Parse parses a raw HL7v2 message string into a Message using DefaultParseOptions.
//
// Handles MLLP framing, UTF-8 BOM, ISO-8859-1 (Latin-1) fallback, \r / \n / \r\n
// segment delimiters, dynamic MSH-1/2 encoding characters, and refuses multiple
// MSH segments in a single message.
func Parse(raw string) (*Message, error) {
	return defaultParser.ParseString(raw)
}

// ParseBytes parses raw HL7v2 bytes into a Message using DefaultParseOptions.
func ParseBytes(raw []byte) (*Message, error) {
	return defaultParser.ParseBytes(raw)
}

// ParseReader reads a bounded HL7v2 message from an io.Reader and parses it into a Message.
func ParseReader(r io.Reader) (*Message, error) {
	return defaultParser.ParseReader(r)
}

func classifyRawState(raw string) FieldState {
	switch raw {
	case "":
		return StateEmpty
	case `""`:
		return StateExplicitNull
	default:
		return StatePresent
	}
}

func parseSegmentWithOptions(segStr string, segIdx int, enc *EncodingChars, opts *ParseOptions) (Segment, error) {
	isMSH := isMSHSegment(segStr)
	sep := enc.FieldSep

	idx := strings.IndexByte(segStr, sep)
	if idx < 0 {
		return Segment{Name: segStr, Fields: nil}, nil
	}

	name := segStr[:idx]
	fieldsStr := segStr[idx+1:]

	var fields []Field

	if isMSH {
		// MSH-1 = field separator itself.
		sepStr := string(sep)
		sepField := Field{
			Value: sepStr,
			State: StatePresent,
			Components: []Component{{
				Value:         sepStr,
				State:         StatePresent,
				SubComponents: []string{sepStr},
				SubStates:     []FieldState{StatePresent},
			}},
		}

		rawFields := strings.Split(fieldsStr, sepStr)
		fields = make([]Field, 0, len(rawFields)+1)
		fields = append(fields, sepField)

		// MSH-2 = literal encoding characters; do NOT split on ^/~ or decode escapes.
		if len(rawFields) > 0 {
			encRaw := rawFields[0]
			encState := classifyRawState(encRaw)
			encField := Field{
				Value: encRaw,
				State: encState,
				Components: []Component{{
					Value:         encRaw,
					State:         encState,
					SubComponents: []string{encRaw},
					SubStates:     []FieldState{encState},
				}},
			}
			fields = append(fields, encField)
			rawFields = rawFields[1:]
		}

		for i, rf := range rawFields {
			f, err := parseFieldWithOptions(rf, enc, opts, name, segIdx, i+3)
			if err != nil {
				return Segment{}, err
			}
			fields = append(fields, f)
		}
	} else {
		rawFields := strings.Split(fieldsStr, string(sep))
		fields = make([]Field, len(rawFields))
		for i, rf := range rawFields {
			f, err := parseFieldWithOptions(rf, enc, opts, name, segIdx, i+1)
			if err != nil {
				return Segment{}, err
			}
			fields[i] = f
		}
	}

	return Segment{Name: name, Fields: fields}, nil
}

// parseField parses a single field using lenient defaults (for Message builder helpers).
func parseField(raw string, enc *EncodingChars) Field {
	opts := DefaultParseOptions()
	f, _ := parseFieldWithOptions(raw, enc, &opts, "", -1, 0)
	return f
}

func parseFieldWithOptions(raw string, enc *EncodingChars, opts *ParseOptions, segName string, segIdx, fieldIdx int) (Field, error) {
	repSep := enc.RepetitionSep

	if strings.IndexByte(raw, repSep) < 0 {
		return parseSingleFieldWithOptions(raw, enc, opts, segName, segIdx, fieldIdx)
	}

	repParts := strings.Split(raw, string(repSep))
	if opts.MaxRepetitions > 0 && len(repParts) > opts.MaxRepetitions {
		return Field{}, &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("field repetition count %d exceeds max_repetitions %d", len(repParts), opts.MaxRepetitions),
			Segment:      segName,
			SegmentIndex: segIdx,
			Field:        fieldIdx,
		}
	}

	repetitions := make([]Field, len(repParts))
	allEmpty := true
	totalLen := len(repParts) - 1
	for i, r := range repParts {
		rep, err := parseSingleFieldWithOptions(r, enc, opts, segName, segIdx, fieldIdx)
		if err != nil {
			return Field{}, err
		}
		repetitions[i] = rep
		totalLen += len(rep.Value)
		if rep.State != StateEmpty && rep.State != StateAbsent {
			allEmpty = false
		}
	}

	var b strings.Builder
	b.Grow(totalLen)
	for i := range repetitions {
		if i > 0 {
			b.WriteByte(repSep)
		}
		b.WriteString(repetitions[i].Value)
	}

	field := repetitions[0]
	field.Repetitions = repetitions
	field.Value = b.String()
	if allEmpty {
		field.State = StateEmpty
	} else if raw == `""` {
		field.State = StateExplicitNull
	} else {
		field.State = StatePresent
	}
	return field, nil
}

func parseSingleFieldWithOptions(raw string, enc *EncodingChars, opts *ParseOptions, segName string, segIdx, fieldIdx int) (Field, error) {
	compSep := enc.ComponentSep

	if strings.IndexByte(raw, compSep) < 0 {
		comp, err := parseComponentWithOptions(raw, enc, opts.Escapes, segName, segIdx, fieldIdx, 1)
		if err != nil {
			return Field{}, err
		}
		return Field{
			Value:      comp.Value,
			State:      comp.State,
			Components: []Component{comp},
		}, nil
	}

	compParts := strings.Split(raw, string(compSep))
	components := make([]Component, len(compParts))
	allEmpty := true
	totalLen := len(compParts) - 1
	for i, c := range compParts {
		comp, err := parseComponentWithOptions(c, enc, opts.Escapes, segName, segIdx, fieldIdx, i+1)
		if err != nil {
			return Field{}, err
		}
		components[i] = comp
		totalLen += len(comp.Value)
		if comp.State != StateEmpty && comp.State != StateAbsent {
			allEmpty = false
		}
	}

	var b strings.Builder
	b.Grow(totalLen)
	for i := range components {
		if i > 0 {
			b.WriteByte(compSep)
		}
		b.WriteString(components[i].Value)
	}

	state := StatePresent
	if allEmpty {
		state = StateEmpty
	}

	return Field{
		Value:      b.String(),
		State:      state,
		Components: components,
	}, nil
}

func parseComponentWithOptions(raw string, enc *EncodingChars, policy EscapePolicy, segName string, segIdx, fieldIdx, compIdx int) (Component, error) {
	subSep := enc.SubComponentSep

	if strings.IndexByte(raw, subSep) < 0 {
		state := classifyRawState(raw)
		if state == StateEmpty {
			return Component{
				Value:         "",
				State:         StateEmpty,
				SubComponents: []string{""},
				SubStates:     []FieldState{StateEmpty},
			}, nil
		}
		if state == StateExplicitNull {
			return Component{
				Value:         `""`,
				State:         StateExplicitNull,
				SubComponents: []string{`""`},
				SubStates:     []FieldState{StateExplicitNull},
			}, nil
		}
		val, err := decodeEscapesWithPolicy(raw, enc, policy)
		if err != nil {
			return Component{}, annotateErrorCoords(err, segName, segIdx, fieldIdx, compIdx)
		}
		return Component{
			Value:         val,
			State:         StatePresent,
			SubComponents: []string{val},
			SubStates:     []FieldState{StatePresent},
		}, nil
	}

	subParts := strings.Split(raw, string(subSep))
	subs := make([]string, len(subParts))
	subStates := make([]FieldState, len(subParts))
	allEmpty := true
	totalLen := len(subParts) - 1
	for i, s := range subParts {
		st := classifyRawState(s)
		subStates[i] = st
		if st != StateEmpty {
			allEmpty = false
		}
		if st == StateEmpty {
			subs[i] = ""
		} else if st == StateExplicitNull {
			subs[i] = `""`
		} else {
			val, err := decodeEscapesWithPolicy(s, enc, policy)
			if err != nil {
				return Component{}, annotateErrorCoords(err, segName, segIdx, fieldIdx, compIdx)
			}
			subs[i] = val
		}
		totalLen += len(subs[i])
	}

	var b strings.Builder
	b.Grow(totalLen)
	for i := range subs {
		if i > 0 {
			b.WriteByte(subSep)
		}
		b.WriteString(subs[i])
	}

	compState := StatePresent
	if allEmpty {
		compState = StateEmpty
	}

	return Component{
		Value:         b.String(),
		State:         compState,
		SubComponents: subs,
		SubStates:     subStates,
	}, nil
}

func annotateErrorCoords(err error, segName string, segIdx, fieldIdx, compIdx int) error {
	if pe, ok := err.(*ParseError); ok {
		cp := *pe
		if segName != "" {
			cp.Segment = segName
		}
		if segIdx >= 0 {
			cp.SegmentIndex = segIdx
		}
		if fieldIdx > 0 {
			cp.Field = fieldIdx
		}
		if compIdx > 0 {
			cp.Component = compIdx
		}
		return &cp
	}
	return err
}
