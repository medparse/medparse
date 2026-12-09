package medparse

import (
	"fmt"
	"strconv"
	"strings"
)

// PathPredicate matches an element value relative to a candidate segment or field repetition.
// For a segment selector (e.g. DG1[6=A]-3.1), Field > 0 specifies the segment field.
// For a field selector (e.g. PID-3[5=MR]-1), Field is unused and Comp (> 0) / Sub (> 0)
// inspect the candidate field repetition.
type PathPredicate struct {
	Field int
	Comp  int
	Sub   int
	Value string
}

// CompiledPath is a pre-parsed, immutable Terser path supporting both dash (-) and
// dot (.) separators, 0-based repetition indices SEG(n) / FIELD(n), and filtered
// predicates SEG[field=val] / FIELD[comp[.sub]=val & ...].
type CompiledPath struct {
	raw        string
	segName    string
	segRep     int // -1 unless explicit (n)
	segPreds   []PathPredicate
	hasField   bool
	fieldIdx   int // 1-based
	fieldRep   int // -1 unless explicit (n)
	fieldPreds []PathPredicate
	compIdx    int // 0 if omitted, else 1-based
	subIdx     int // 0 if omitted, else 1-based
}

// String returns the original path expression.
func (cp *CompiledPath) String() string {
	return cp.raw
}

// CompilePath parses and validates a Terser path expression.
func CompilePath(expr string) (*CompiledPath, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, &ParseError{
			Code:         ErrCodeInvalidPath,
			Msg:          "empty terser path",
			SegmentIndex: -1,
		}
	}

	parts, err := tokenizePath(expr)
	if err != nil {
		return nil, err
	}
	if len(parts) == 0 || len(parts) > 4 {
		return nil, &ParseError{
			Code:         ErrCodeInvalidPath,
			Msg:          "invalid terser path structure",
			SegmentIndex: -1,
		}
	}

	cp := &CompiledPath{
		raw:      expr,
		segRep:   -1,
		fieldRep: -1,
	}

	segName, segRep, segPreds, err := parseSegmentSelector(parts[0])
	if err != nil {
		return nil, err
	}
	cp.segName = segName
	cp.segRep = segRep
	cp.segPreds = segPreds

	if len(parts) == 1 {
		return cp, nil
	}

	fieldIdx, fieldRep, fieldPreds, err := parseFieldSelector(parts[1])
	if err != nil {
		return nil, err
	}
	cp.hasField = true
	cp.fieldIdx = fieldIdx
	cp.fieldRep = fieldRep
	cp.fieldPreds = fieldPreds

	if len(parts) >= 3 {
		compIdx, err := strconv.Atoi(parts[2])
		if err != nil || compIdx < 1 {
			return nil, &ParseError{
				Code:         ErrCodeInvalidPath,
				Msg:          fmt.Sprintf("invalid component index in path %q", parts[2]),
				SegmentIndex: -1,
			}
		}
		cp.compIdx = compIdx
	}

	if len(parts) == 4 {
		subIdx, err := strconv.Atoi(parts[3])
		if err != nil || subIdx < 1 {
			return nil, &ParseError{
				Code:         ErrCodeInvalidPath,
				Msg:          fmt.Sprintf("invalid sub-component index in path %q", parts[3]),
				SegmentIndex: -1,
			}
		}
		cp.subIdx = subIdx
	}

	return cp, nil
}

// Eval evaluates cp against msg, returning StateAbsent if no matching element exists.
func (cp *CompiledPath) Eval(msg *Message) (Value, error) {
	if msg == nil {
		return Value{State: StateAbsent}, nil
	}
	ptrs := make([]*Segment, len(msg.Segments))
	for i := range msg.Segments {
		ptrs[i] = &msg.Segments[i]
	}
	return cp.EvalSegments(ptrs)
}

// EvalAll evaluates cp across all matching segments and field repetitions in msg.
func (cp *CompiledPath) EvalAll(msg *Message) ([]Value, error) {
	if msg == nil {
		return nil, nil
	}
	ptrs := make([]*Segment, len(msg.Segments))
	for i := range msg.Segments {
		ptrs[i] = &msg.Segments[i]
	}
	return cp.EvalAllSegments(ptrs)
}

// EvalSegments evaluates cp within a scoped slice of segment pointers (e.g. a PatientGroup).
func (cp *CompiledPath) EvalSegments(segs []*Segment) (Value, error) {
	matching := cp.matchSegments(segs)
	if len(matching) == 0 {
		return Value{State: StateAbsent}, nil
	}

	var seg *Segment
	if cp.segRep >= 0 {
		if cp.segRep >= len(matching) {
			return Value{State: StateAbsent}, nil
		}
		seg = matching[cp.segRep]
	} else {
		seg = matching[0]
	}

	if !cp.hasField {
		return Value{
			Text:  seg.Name,
			Raw:   seg.Name,
			State: StatePresent,
		}, nil
	}

	if cp.fieldIdx < 1 || cp.fieldIdx > len(seg.Fields) {
		return Value{State: StateAbsent}, nil
	}
	field := &seg.Fields[cp.fieldIdx-1]
	targets := cp.matchFieldReps(field)
	if len(targets) == 0 {
		return Value{State: StateAbsent}, nil
	}

	return extractValueFromField(targets[0], cp.compIdx, cp.subIdx), nil
}

// EvalAllSegments evaluates cp across all matching segments and field repetitions in segs.
func (cp *CompiledPath) EvalAllSegments(segs []*Segment) ([]Value, error) {
	matching := cp.matchSegments(segs)
	if len(matching) == 0 {
		return nil, nil
	}

	if cp.segRep >= 0 {
		if cp.segRep >= len(matching) {
			return nil, nil
		}
		matching = matching[cp.segRep : cp.segRep+1]
	}

	if !cp.hasField {
		out := make([]Value, len(matching))
		for i, s := range matching {
			out[i] = Value{Text: s.Name, Raw: s.Name, State: StatePresent}
		}
		return out, nil
	}

	var out []Value
	for _, seg := range matching {
		if cp.fieldIdx < 1 || cp.fieldIdx > len(seg.Fields) {
			continue
		}
		field := &seg.Fields[cp.fieldIdx-1]
		var targets []*Field
		if len(cp.fieldPreds) > 0 || cp.fieldRep >= 0 {
			targets = cp.matchFieldReps(field)
		} else if len(field.Repetitions) > 0 {
			targets = make([]*Field, len(field.Repetitions))
			for r := range field.Repetitions {
				targets[r] = &field.Repetitions[r]
			}
		} else {
			targets = []*Field{field}
		}
		for _, tf := range targets {
			val := extractValueFromField(tf, cp.compIdx, cp.subIdx)
			if val.State != StateAbsent {
				out = append(out, val)
			}
		}
	}
	return out, nil
}

// EvalField evaluates cp against a message and returns the selected *Field when
// component/subcomponent indices are omitted, or nil when absent.
func (cp *CompiledPath) EvalField(segs []*Segment) *Field {
	matching := cp.matchSegments(segs)
	if len(matching) == 0 {
		return nil
	}
	var seg *Segment
	if cp.segRep >= 0 {
		if cp.segRep >= len(matching) {
			return nil
		}
		seg = matching[cp.segRep]
	} else {
		seg = matching[0]
	}
	if !cp.hasField || cp.fieldIdx < 1 || cp.fieldIdx > len(seg.Fields) {
		return nil
	}
	field := &seg.Fields[cp.fieldIdx-1]
	targets := cp.matchFieldReps(field)
	if len(targets) == 0 {
		return nil
	}
	return targets[0]
}

func (cp *CompiledPath) matchSegments(segs []*Segment) []*Segment {
	var matching []*Segment
	for _, seg := range segs {
		if seg == nil || seg.Name != cp.segName {
			continue
		}
		if len(cp.segPreds) > 0 && !segmentMatchesPreds(seg, cp.segPreds) {
			continue
		}
		matching = append(matching, seg)
	}
	return matching
}

func (cp *CompiledPath) matchFieldReps(field *Field) []*Field {
	if len(cp.fieldPreds) == 0 {
		if cp.fieldRep < 0 {
			return []*Field{field}
		}
		if len(field.Repetitions) > 0 {
			if cp.fieldRep >= len(field.Repetitions) {
				return nil
			}
			return []*Field{&field.Repetitions[cp.fieldRep]}
		}
		if cp.fieldRep == 0 {
			return []*Field{field}
		}
		return nil
	}

	var candidates []*Field
	if len(field.Repetitions) > 0 {
		candidates = make([]*Field, len(field.Repetitions))
		for i := range field.Repetitions {
			candidates[i] = &field.Repetitions[i]
		}
	} else {
		candidates = []*Field{field}
	}

	var matched []*Field
	for _, rep := range candidates {
		if fieldMatchesPreds(rep, cp.fieldPreds) {
			matched = append(matched, rep)
		}
	}
	if cp.fieldRep >= 0 {
		if cp.fieldRep >= len(matched) {
			return nil
		}
		return []*Field{matched[cp.fieldRep]}
	}
	return matched
}

func segmentMatchesPreds(seg *Segment, preds []PathPredicate) bool {
	for _, p := range preds {
		if p.Field < 1 || p.Field > len(seg.Fields) {
			return false
		}
		v := extractValueFromField(&seg.Fields[p.Field-1], p.Comp, p.Sub)
		if v.State != StatePresent || v.Text != p.Value {
			return false
		}
	}
	return true
}

func fieldMatchesPreds(f *Field, preds []PathPredicate) bool {
	for _, p := range preds {
		v := extractValueFromField(f, p.Comp, p.Sub)
		if v.State != StatePresent || v.Text != p.Value {
			return false
		}
	}
	return true
}

func extractValueFromField(f *Field, compIdx, subIdx int) Value {
	if f == nil {
		return Value{State: StateAbsent}
	}
	if compIdx == 0 {
		return valueFromTextState(f.Value, f.State)
	}
	if compIdx < 1 || compIdx > len(f.Components) {
		return Value{State: StateAbsent}
	}
	c := &f.Components[compIdx-1]
	if subIdx == 0 {
		return valueFromTextState(c.Value, c.State)
	}
	if subIdx < 1 || subIdx > len(c.SubComponents) {
		return Value{State: StateAbsent}
	}
	subState := c.SubComponentState(subIdx)
	return valueFromTextState(c.SubComponents[subIdx-1], subState)
}

func valueFromTextState(raw string, st FieldState) Value {
	if st == 0 {
		st = classifyRawState(raw)
	}
	switch st {
	case StateAbsent:
		return Value{State: StateAbsent}
	case StateEmpty:
		return Value{Text: "", Raw: "", State: StateEmpty}
	case StateExplicitNull:
		return Value{Text: "", Raw: `""`, State: StateExplicitNull}
	default:
		return Value{Text: raw, Raw: raw, State: StatePresent}
	}
}

// tokenizePath splits a Terser expression on '-' and '.' only outside '[' ']' and '(' ')'.
func tokenizePath(path string) ([]string, error) {
	var parts []string
	start := 0
	bracketDepth := 0
	parenDepth := 0

	for i := 0; i < len(path); i++ {
		switch path[i] {
		case '[':
			bracketDepth++
		case ']':
			bracketDepth--
			if bracketDepth < 0 {
				return nil, invalidPathErr("unmatched ']'")
			}
		case '(':
			if bracketDepth == 0 {
				parenDepth++
			}
		case ')':
			if bracketDepth == 0 {
				parenDepth--
				if parenDepth < 0 {
					return nil, invalidPathErr("unmatched ')'")
				}
			}
		case '-', '.':
			if bracketDepth == 0 && parenDepth == 0 {
				if i == start {
					return nil, invalidPathErr("empty path segment")
				}
				parts = append(parts, path[start:i])
				start = i + 1
			}
		}
	}

	if bracketDepth != 0 || parenDepth != 0 {
		return nil, invalidPathErr("unclosed selector bracket or parenthesis")
	}
	if start >= len(path) {
		return nil, invalidPathErr("trailing delimiter in path")
	}
	parts = append(parts, path[start:])
	return parts, nil
}

func parseSegmentSelector(tok string) (name string, rep int, preds []PathPredicate, err error) {
	rep = -1
	base := tok

	if brStart := strings.IndexByte(tok, '['); brStart >= 0 {
		if !strings.HasSuffix(tok, "]") {
			return "", -1, nil, invalidPathErr("malformed segment predicate")
		}
		if strings.IndexByte(tok[:brStart], '(') >= 0 {
			return "", -1, nil, invalidPathErr("cannot mix repetition index and predicate on segment")
		}
		base = tok[:brStart]
		preds, err = parsePredicateClauses(tok[brStart+1:len(tok)-1], true)
		if err != nil {
			return "", -1, nil, err
		}
	} else if pStart := strings.IndexByte(tok, '('); pStart >= 0 {
		if !strings.HasSuffix(tok, ")") {
			return "", -1, nil, invalidPathErr("malformed segment repetition index")
		}
		base = tok[:pStart]
		idx, convErr := strconv.Atoi(tok[pStart+1 : len(tok)-1])
		if convErr != nil || idx < 0 {
			return "", -1, nil, invalidPathErr("invalid segment repetition index")
		}
		rep = idx
	}

	if !isValidSegmentName(base) {
		return "", -1, nil, invalidPathErr(fmt.Sprintf("invalid segment name %q", base))
	}
	return base, rep, preds, nil
}

func parseFieldSelector(tok string) (fieldIdx, rep int, preds []PathPredicate, err error) {
	rep = -1
	base := tok

	if brStart := strings.IndexByte(tok, '['); brStart >= 0 {
		if !strings.HasSuffix(tok, "]") {
			return 0, -1, nil, invalidPathErr("malformed field predicate")
		}
		if strings.IndexByte(tok[:brStart], '(') >= 0 {
			return 0, -1, nil, invalidPathErr("cannot mix repetition index and predicate on field")
		}
		base = tok[:brStart]
		preds, err = parsePredicateClauses(tok[brStart+1:len(tok)-1], false)
		if err != nil {
			return 0, -1, nil, err
		}
	} else if pStart := strings.IndexByte(tok, '('); pStart >= 0 {
		if !strings.HasSuffix(tok, ")") {
			return 0, -1, nil, invalidPathErr("malformed field repetition index")
		}
		base = tok[:pStart]
		idx, convErr := strconv.Atoi(tok[pStart+1 : len(tok)-1])
		if convErr != nil || idx < 0 {
			return 0, -1, nil, invalidPathErr("invalid field repetition index")
		}
		rep = idx
	}

	fIdx, convErr := strconv.Atoi(base)
	if convErr != nil || fIdx < 1 {
		return 0, -1, nil, invalidPathErr(fmt.Sprintf("invalid field index %q", base))
	}
	return fIdx, rep, preds, nil
}

func parsePredicateClauses(expr string, isSegment bool) ([]PathPredicate, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, invalidPathErr("empty predicate expression")
	}
	rawClauses := strings.Split(expr, "&")
	preds := make([]PathPredicate, 0, len(rawClauses))

	for _, cl := range rawClauses {
		eqIdx := strings.IndexByte(cl, '=')
		if eqIdx <= 0 {
			return nil, invalidPathErr("predicate clause must be key=value")
		}
		lhs := strings.TrimSpace(cl[:eqIdx])
		rhs := strings.TrimSpace(cl[eqIdx+1:])
		if len(rhs) >= 2 && ((rhs[0] == '\'' && rhs[len(rhs)-1] == '\'') || (rhs[0] == '"' && rhs[len(rhs)-1] == '"')) {
			rhs = rhs[1 : len(rhs)-1]
		}
		if rhs == "" {
			return nil, invalidPathErr("predicate value must not be empty")
		}

		nums := strings.FieldsFunc(lhs, func(r rune) bool { return r == '.' || r == '-' })
		if len(nums) == 0 {
			return nil, invalidPathErr("empty predicate coordinate")
		}

		var p PathPredicate
		p.Value = rhs
		if isSegment {
			if len(nums) > 3 {
				return nil, invalidPathErr("too many coordinate levels in segment predicate")
			}
			fIdx, err := parsePositiveIndex(nums[0])
			if err != nil {
				return nil, err
			}
			p.Field = fIdx
			if len(nums) >= 2 {
				cIdx, err := parsePositiveIndex(nums[1])
				if err != nil {
					return nil, err
				}
				p.Comp = cIdx
			}
			if len(nums) == 3 {
				sIdx, err := parsePositiveIndex(nums[2])
				if err != nil {
					return nil, err
				}
				p.Sub = sIdx
			}
		} else {
			if len(nums) > 2 {
				return nil, invalidPathErr("too many coordinate levels in field predicate")
			}
			cIdx, err := parsePositiveIndex(nums[0])
			if err != nil {
				return nil, err
			}
			p.Comp = cIdx
			if len(nums) == 2 {
				sIdx, err := parsePositiveIndex(nums[1])
				if err != nil {
					return nil, err
				}
				p.Sub = sIdx
			}
		}
		preds = append(preds, p)
	}

	return preds, nil
}

func parsePositiveIndex(s string) (int, error) {
	v, err := strconv.Atoi(s)
	if err != nil || v < 1 {
		return 0, invalidPathErr(fmt.Sprintf("invalid positive index %q", s))
	}
	return v, nil
}

func isValidSegmentName(name string) bool {
	if len(name) != 3 {
		return false
	}
	for i := 0; i < 3; i++ {
		c := name[i]
		if !((c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func invalidPathErr(msg string) error {
	return &ParseError{
		Code:         ErrCodeInvalidPath,
		Msg:          msg,
		SegmentIndex: -1,
	}
}
