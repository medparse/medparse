package medparse

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	maxSetFieldIndex        = 1_000
	maxSetComponentIndex    = 1_000
	maxSetSubComponentIndex = 1_000
)

// Set modifies a value in the message using terser-style path notation.
//
// Path format: SEGMENT-FIELD[-COMPONENT[-SUBCOMPONENT]]
//
// Both dash (-) and dot (.) notations are supported (e.g. "PID-5-1" or "PID-5.1" or "PID.5.1").
//
// Field repetitions can be specified with parentheses:
//   - msg.Set("PID-3(1)-1", "DEA123")
//
// If the target index is beyond the current length, empty fields/components
// are auto-created to reach the specified position up to safety bounds.
//
// Examples:
//
//	msg.Set("PID-5-1", "SMITH")     // modify last name
//	msg.Set("PID-5.1", "SMITH")     // dot notation
//	msg.Set("PID-8", "F")           // set gender
//	msg.Set("PID-3(1)-1", "DEA123") // set second repetition of PID-3
func (m *Message) Set(path, value string) error {
	parts := splitTerserPath(path)
	if len(parts) < 2 {
		return &ParseError{Msg: "set path must include at least SEGMENT-FIELD"}
	}
	if len(parts) > 4 {
		return &ParseError{
			Code:         ErrCodeInvalidPath,
			Msg:          "invalid terser path: too many levels",
			SegmentIndex: -1,
		}
	}

	// Parse segment name and optional repetition index.
	segName, segRep := parseSegmentRef(parts[0])

	// Find matching segments.
	var matching []*Segment
	for i := range m.Segments {
		if m.Segments[i].Name == segName {
			matching = append(matching, &m.Segments[i])
		}
	}

	if len(matching) == 0 {
		return &KeyError{Name: segName}
	}

	if segRep < 0 || segRep >= len(matching) {
		return &IndexError{
			Type:  "segment repetition",
			Index: segRep,
			Max:   len(matching),
		}
	}

	seg := matching[segRep]

	// Parse field index and optional field repetition index.
	fieldIdx, fieldRep, err := parseFieldRef(parts[1])
	if err != nil {
		return err
	}
	if fieldIdx < 1 {
		return &IndexError{Type: "field", Index: fieldIdx, Max: len(seg.Fields)}
	}
	if fieldIdx > maxSetFieldIndex && fieldIdx > len(seg.Fields) {
		return &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("field index %d exceeds maximum %d", fieldIdx, maxSetFieldIndex),
			SegmentIndex: -1,
		}
	}

	// Auto-extend fields if needed.
	for len(seg.Fields) < fieldIdx {
		seg.Fields = append(seg.Fields, emptyField())
	}
	field := &seg.Fields[fieldIdx-1]

	// Determine target field (either base field or a specific repetition).
	targetField := field
	if fieldRep >= 0 {
		if fieldRep >= defaultMaxRepetitions && fieldRep >= len(field.Repetitions) {
			return &ParseError{
				Code:         ErrCodeLimitExceeded,
				Msg:          fmt.Sprintf("field repetition index %d exceeds maximum %d", fieldRep, defaultMaxRepetitions-1),
				SegmentIndex: -1,
			}
		}
		if len(field.Repetitions) == 0 {
			// Initialize repetitions with the existing field as repetition 0.
			field.Repetitions = []Field{cloneField(field)}
		}
		for len(field.Repetitions) <= fieldRep {
			field.Repetitions = append(field.Repetitions, emptyField())
		}
		targetField = &field.Repetitions[fieldRep]
	} else if len(field.Repetitions) > 0 {
		// No repetition specified, but repetitions exist — update repetition 0.
		targetField = &field.Repetitions[0]
	}

	// Field-level set.
	if len(parts) == 2 {
		st := classifyRawState(value)
		if fieldRep < 0 {
			targetField = field
			field.Repetitions = nil
		}
		targetField.Value = value
		targetField.State = st
		targetField.Components = []Component{{
			Value:         value,
			State:         st,
			SubComponents: []string{value},
			SubStates:     []FieldState{st},
		}}
		rebuildFieldValue(field, m.Enc)
		return nil
	}

	// Parse component index.
	compIdx, err := strconv.Atoi(parts[2])
	if err != nil {
		return &ParseError{Msg: "invalid component index: '" + parts[2] + "'"}
	}
	if compIdx < 1 {
		return &IndexError{Type: "component", Index: compIdx, Max: len(targetField.Components)}
	}
	if compIdx > maxSetComponentIndex && compIdx > len(targetField.Components) {
		return &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("component index %d exceeds maximum %d", compIdx, maxSetComponentIndex),
			SegmentIndex: -1,
		}
	}

	// Auto-extend components if needed.
	for len(targetField.Components) < compIdx {
		targetField.Components = append(targetField.Components, emptyComponent())
	}
	comp := &targetField.Components[compIdx-1]

	// Component-level set.
	if len(parts) == 3 {
		st := classifyRawState(value)
		comp.Value = value
		comp.State = st
		comp.SubComponents = []string{value}
		comp.SubStates = []FieldState{st}
		rebuildSingleFieldValue(targetField, m.Enc)
		rebuildFieldValue(field, m.Enc)
		return nil
	}

	// Parse sub-component index.
	subIdx, err := strconv.Atoi(parts[3])
	if err != nil {
		return &ParseError{Msg: "invalid sub-component index: '" + parts[3] + "'"}
	}
	if subIdx < 1 {
		return &IndexError{Type: "sub-component", Index: subIdx, Max: len(comp.SubComponents)}
	}
	if subIdx > maxSetSubComponentIndex && subIdx > len(comp.SubComponents) {
		return &ParseError{
			Code:         ErrCodeLimitExceeded,
			Msg:          fmt.Sprintf("sub-component index %d exceeds maximum %d", subIdx, maxSetSubComponentIndex),
			SegmentIndex: -1,
		}
	}

	// Backfill SubStates for any existing SubComponents before extending.
	for len(comp.SubStates) < len(comp.SubComponents) {
		comp.SubStates = append(comp.SubStates, classifyRawState(comp.SubComponents[len(comp.SubStates)]))
	}

	// Auto-extend sub-components if needed.
	for len(comp.SubComponents) < subIdx {
		comp.SubComponents = append(comp.SubComponents, "")
		comp.SubStates = append(comp.SubStates, StateEmpty)
	}

	comp.SubComponents[subIdx-1] = value
	comp.SubStates[subIdx-1] = classifyRawState(value)
	rebuildComponentValue(comp, m.Enc)
	rebuildSingleFieldValue(targetField, m.Enc)
	rebuildFieldValue(field, m.Enc)
	return nil
}

// rebuildFieldValue reconstructs the field's Value and State from its components or repetitions.
func rebuildFieldValue(f *Field, enc EncodingChars) {
	if len(f.Repetitions) > 0 {
		sep := string(enc.RepetitionSep)
		parts := make([]string, len(f.Repetitions))
		allEmpty := true
		for i := range f.Repetitions {
			rebuildSingleFieldValue(&f.Repetitions[i], enc)
			parts[i] = f.Repetitions[i].Value
			if f.Repetitions[i].State != StateEmpty && f.Repetitions[i].State != StateAbsent {
				allEmpty = false
			}
		}
		f.Value = strings.Join(parts, sep)
		f.Components = f.Repetitions[0].Components
		if len(f.Repetitions) == 1 {
			f.State = f.Repetitions[0].State
		} else if allEmpty {
			f.State = StateEmpty
		} else {
			f.State = StatePresent
		}
		return
	}
	rebuildSingleFieldValue(f, enc)
}

// rebuildSingleFieldValue reconstructs a single field Value and State from its components.
func rebuildSingleFieldValue(f *Field, enc EncodingChars) {
	if len(f.Components) == 0 {
		f.Value = ""
		f.State = StateEmpty
		return
	}
	sep := string(enc.ComponentSep)
	parts := make([]string, len(f.Components))
	allEmpty := true
	for i, c := range f.Components {
		parts[i] = c.Value
		st := c.State
		if st == 0 {
			st = classifyRawState(c.Value)
		}
		if st != StateEmpty && st != StateAbsent {
			allEmpty = false
		}
	}
	f.Value = strings.Join(parts, sep)
	if len(f.Components) == 1 {
		st := f.Components[0].State
		if st == 0 {
			st = classifyRawState(f.Components[0].Value)
		}
		f.State = st
	} else if allEmpty {
		f.State = StateEmpty
	} else {
		f.State = StatePresent
	}
}

// rebuildComponentValue reconstructs the component's Value and State from its sub-components.
func rebuildComponentValue(c *Component, enc EncodingChars) {
	if len(c.SubComponents) == 0 {
		c.Value = ""
		c.State = StateEmpty
		return
	}
	sep := string(enc.SubComponentSep)
	c.Value = strings.Join(c.SubComponents, sep)
	if len(c.SubComponents) == 1 {
		if len(c.SubStates) == 1 && c.SubStates[0] != 0 {
			c.State = c.SubStates[0]
		} else {
			c.State = classifyRawState(c.Value)
		}
		return
	}
	allEmpty := true
	for i, sub := range c.SubComponents {
		var st FieldState
		if i < len(c.SubStates) && c.SubStates[i] != 0 {
			st = c.SubStates[i]
		} else {
			st = classifyRawState(sub)
		}
		if st != StateEmpty && st != StateAbsent {
			allEmpty = false
			break
		}
	}
	if allEmpty {
		c.State = StateEmpty
	} else {
		c.State = StatePresent
	}
}

// emptyField creates an empty field with a single empty component.
func emptyField() Field {
	return Field{
		Value:      "",
		State:      StateEmpty,
		Components: []Component{emptyComponent()},
	}
}

// emptyComponent creates an empty component.
func emptyComponent() Component {
	return Component{
		Value:         "",
		State:         StateEmpty,
		SubComponents: []string{""},
		SubStates:     []FieldState{StateEmpty},
	}
}
