package medparse

import "time"

// SegmentGroup represents a logical subset of segments within a parsed Message
// (such as a single PID patient group or ORC/OBR order group) so extraction is
// scoped strictly to that group rather than ambiguously scanning the whole message.
type SegmentGroup struct {
	Segments        []*Segment
	Enc             EncodingChars
	DefaultLocation *time.Location
}

// Segment returns the first segment in the group with the given name.
func (g *SegmentGroup) Segment(name string) (*Segment, error) {
	for _, s := range g.Segments {
		if s != nil && s.Name == name {
			return s, nil
		}
	}
	return nil, &KeyError{Name: name}
}

// SegmentsByName returns all segments in the group matching name.
func (g *SegmentGroup) SegmentsByName(name string) []*Segment {
	var out []*Segment
	for _, s := range g.Segments {
		if s != nil && s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

// Get returns the string value at path scoped to segments in g.
func (g *SegmentGroup) Get(path string) (string, error) {
	v, err := g.GetValue(path)
	if err != nil {
		return "", err
	}
	if v.State == StateAbsent {
		return "", &KeyError{Name: path}
	}
	return v.Raw, nil
}

// GetValue evaluates a Terser path scoped strictly to g's segments.
func (g *SegmentGroup) GetValue(path string) (Value, error) {
	cp, err := CompilePath(path)
	if err != nil {
		return Value{}, err
	}
	return cp.EvalSegments(g.Segments)
}

// GetAllValues evaluates all matches of path scoped strictly to g's segments.
func (g *SegmentGroup) GetAllValues(path string) ([]Value, error) {
	cp, err := CompilePath(path)
	if err != nil {
		return nil, err
	}
	return cp.EvalAllSegments(g.Segments)
}

// GetTimestamp parses a timestamp at path using the message/parser's DefaultLocation.
func (g *SegmentGroup) GetTimestamp(path string) (Timestamp, error) {
	v, err := g.GetValue(path)
	if err != nil {
		return Timestamp{}, err
	}
	if v.State == StateExplicitNull {
		return Timestamp{}, &ParseError{Code: ErrCodeExplicitNull, Msg: "explicit null timestamp", SegmentIndex: -1}
	}
	if v.State != StatePresent {
		return Timestamp{}, &ParseError{Code: ErrCodeInvalidTimestamp, Msg: "missing timestamp value", SegmentIndex: -1}
	}
	return ParseHL7Timestamp(v.Text, g.DefaultLocation)
}

// GetStructuredNumeric parses an SN or numeric field at path within g.
func (g *SegmentGroup) GetStructuredNumeric(path string) (StructuredNumeric, error) {
	cp, err := CompilePath(path)
	if err != nil {
		return StructuredNumeric{}, err
	}
	f := cp.EvalField(g.Segments)
	if f == nil {
		return StructuredNumeric{}, &ParseError{Code: ErrCodeInvalidNumeric, Msg: "missing numeric field", SegmentIndex: -1}
	}
	if cp.compIdx > 0 {
		v := extractValueFromField(f, cp.compIdx, cp.subIdx)
		if v.State == StateExplicitNull {
			return StructuredNumeric{}, &ParseError{Code: ErrCodeExplicitNull, Msg: "explicit null numeric value", SegmentIndex: -1}
		}
		if v.State != StatePresent {
			return StructuredNumeric{}, &ParseError{Code: ErrCodeInvalidNumeric, Msg: "missing numeric value", SegmentIndex: -1}
		}
		return ParseStructuredNumeric(v.Text)
	}
	return ParseStructuredNumericField(f)
}

// OrderGroup scopes an order (ORC and/or OBR) and its child OBX/NTE segments.
type OrderGroup struct {
	ORC   *Segment
	OBR   *Segment
	OBXs  []*Segment
	NTEs  []*Segment
	Group *SegmentGroup
}

// PatientGroup scopes a single PID segment, its patient-level segments (PD1, PV1, NTE),
// its child OrderGroups, and a SegmentGroup spanning the entire patient subtree.
type PatientGroup struct {
	PID    *Segment
	PD1    *Segment
	PV1    *Segment
	NTEs   []*Segment
	Orders []OrderGroup
	Group  *SegmentGroup
}

// Scope returns a SegmentGroup over msg.Segments[startIdx:endIdx].
func (m *Message) Scope(startIdx, endIdx int) (*SegmentGroup, error) {
	if startIdx < 0 || endIdx < startIdx || endIdx > len(m.Segments) {
		return nil, &IndexError{Type: "segment", Index: startIdx, Max: len(m.Segments)}
	}
	ptrs := make([]*Segment, endIdx-startIdx)
	for i := startIdx; i < endIdx; i++ {
		ptrs[i-startIdx] = &m.Segments[i]
	}
	return &SegmentGroup{
		Segments:        ptrs,
		Enc:             m.Enc,
		DefaultLocation: m.defaultLocation,
	}, nil
}

// PatientGroups groups message segments under their owning PID segment and ORC/OBR order
// sub-groups. If a clinical segment (ORC, OBR, or OBX) appears before any PID segment,
// PatientGroups refuses ambiguous attribution by returning ErrCodeAmbiguousPatient.
func (m *Message) PatientGroups() ([]PatientGroup, error) {
	if m == nil || len(m.Segments) == 0 {
		return nil, nil
	}

	var groups []PatientGroup
	var cur *PatientGroup
	var curOrder *OrderGroup

	flushOrder := func() {
		if cur != nil && curOrder != nil {
			cur.Orders = append(cur.Orders, *curOrder)
			curOrder = nil
		}
	}
	flushPatient := func() {
		flushOrder()
		if cur != nil {
			groups = append(groups, *cur)
			cur = nil
		}
	}

	for i := range m.Segments {
		seg := &m.Segments[i]
		switch seg.Name {
		case "MSH":
			continue
		case "PID":
			flushPatient()
			cur = &PatientGroup{
				PID: seg,
				Group: &SegmentGroup{
					Segments:        []*Segment{seg},
					Enc:             m.Enc,
					DefaultLocation: m.defaultLocation,
				},
			}
		case "ORC":
			if cur == nil {
				return nil, &ParseError{
					Code:         ErrCodeAmbiguousPatient,
					Msg:          "ORC segment precedes PID; ambiguous patient attribution",
					Segment:      seg.Name,
					SegmentIndex: i,
				}
			}
			flushOrder()
			curOrder = &OrderGroup{
				ORC: seg,
				Group: &SegmentGroup{
					Segments:        []*Segment{seg},
					Enc:             m.Enc,
					DefaultLocation: m.defaultLocation,
				},
			}
			cur.Group.Segments = append(cur.Group.Segments, seg)
		case "OBR":
			if cur == nil {
				return nil, &ParseError{
					Code:         ErrCodeAmbiguousPatient,
					Msg:          "OBR segment precedes PID; ambiguous patient attribution",
					Segment:      seg.Name,
					SegmentIndex: i,
				}
			}
			// If no open order OR the current order already owns an OBR, start a new OrderGroup.
			if curOrder == nil || curOrder.OBR != nil {
				flushOrder()
				curOrder = &OrderGroup{
					OBR: seg,
					Group: &SegmentGroup{
						Segments:        []*Segment{seg},
						Enc:             m.Enc,
						DefaultLocation: m.defaultLocation,
					},
				}
			} else {
				curOrder.OBR = seg
				curOrder.Group.Segments = append(curOrder.Group.Segments, seg)
			}
			cur.Group.Segments = append(cur.Group.Segments, seg)
		case "OBX":
			if cur == nil {
				return nil, &ParseError{
					Code:         ErrCodeAmbiguousPatient,
					Msg:          "OBX segment precedes PID; ambiguous patient attribution",
					Segment:      seg.Name,
					SegmentIndex: i,
				}
			}
			if curOrder == nil {
				curOrder = &OrderGroup{
					Group: &SegmentGroup{
						Enc:             m.Enc,
						DefaultLocation: m.defaultLocation,
					},
				}
			}
			curOrder.OBXs = append(curOrder.OBXs, seg)
			curOrder.Group.Segments = append(curOrder.Group.Segments, seg)
			cur.Group.Segments = append(cur.Group.Segments, seg)
		case "PD1":
			if cur != nil {
				if cur.PD1 == nil {
					cur.PD1 = seg
				}
				cur.Group.Segments = append(cur.Group.Segments, seg)
			}
		case "PV1":
			if cur != nil {
				if cur.PV1 == nil {
					cur.PV1 = seg
				}
				cur.Group.Segments = append(cur.Group.Segments, seg)
			}
		case "NTE":
			if cur != nil {
				if curOrder != nil {
					curOrder.NTEs = append(curOrder.NTEs, seg)
					curOrder.Group.Segments = append(curOrder.Group.Segments, seg)
				} else {
					cur.NTEs = append(cur.NTEs, seg)
				}
				cur.Group.Segments = append(cur.Group.Segments, seg)
			}
		default:
			if cur != nil {
				cur.Group.Segments = append(cur.Group.Segments, seg)
				if curOrder != nil {
					curOrder.Group.Segments = append(curOrder.Group.Segments, seg)
				}
			}
		}
	}

	flushPatient()
	return groups, nil
}
