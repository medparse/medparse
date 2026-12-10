package medparse

import (
	"errors"
	"testing"
)

func TestSegmentGroup_ScopeAndPatientGroups(t *testing.T) {
	raw := "MSH|^~\\&|LAB|H|R|F|20230615100000||ORU^R01|1|P|2.5\r" +
		"PID|1||MRN1^^^FAC^MR||FIRST^ALICE||19800101|F\r" +
		"PD1|||CLINIC_A\r" +
		"PV1|1|O|OPD\r" +
		"NTE|1||Patient-level note 1\r" +
		"ORC|RE|ORD1\r" +
		"OBR|1|ORD1||CBC|||20230615101500\r" +
		"OBX|1|NM|WBC||7.2\r" +
		"NTE|1||Order 1 note\r" +
		"ZTX|1|Custom order detail\r" +
		"ORC|RE|ORD2\r" +
		"OBX|1|TX|NOTE||\"\"\r" +
		"PID|2||MRN2^^^FAC^MR||SECOND^BOB||19750505|M\r" +
		"OBR|1|ORD3||CMP|||\"\"\r" +
		"OBX|1|NM|GLU||95"

	p, err := NewParser(ParseOptions{DefaultLocationName: "America/New_York"})
	if err != nil {
		t.Fatalf("NewParser failed: %v", err)
	}
	msg, err := p.ParseString(raw)
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}

	// Message.Scope bounds and accessors
	if _, err := msg.Scope(-1, 1); !errors.Is(err, ErrIndex) {
		t.Fatalf("Scope(-1,1) expected ErrIndex, got %v", err)
	}
	if _, err := msg.Scope(2, 1); !errors.Is(err, ErrIndex) {
		t.Fatalf("Scope(2,1) expected ErrIndex, got %v", err)
	}
	if _, err := msg.Scope(0, len(msg.Segments)+1); !errors.Is(err, ErrIndex) {
		t.Fatalf("Scope past end expected ErrIndex, got %v", err)
	}

	sc, err := msg.Scope(1, 5)
	if err != nil {
		t.Fatalf("Scope(1,5) failed: %v", err)
	}
	if _, err := sc.Segment("PID"); err != nil {
		t.Errorf("sc.Segment(PID) failed: %v", err)
	}
	if _, err := sc.Segment("ZZZ"); !errors.Is(err, ErrNotFound) {
		t.Errorf("sc.Segment(ZZZ) expected ErrNotFound, got %v", err)
	}
	if ntes := sc.SegmentsByName("NTE"); len(ntes) != 1 {
		t.Errorf("expected 1 NTE in scope, got %d", len(ntes))
	}
	if got, err := sc.Get("PID-5-1"); err != nil || got != "FIRST" {
		t.Errorf("sc.Get(PID-5-1) = %q, err=%v", got, err)
	}
	if _, err := sc.Get("PID-99"); !errors.Is(err, ErrNotFound) {
		t.Errorf("sc.Get(PID-99) expected ErrNotFound, got %v", err)
	}

	// PatientGroups
	groups, err := msg.PatientGroups()
	if err != nil {
		t.Fatalf("PatientGroups failed: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("expected 2 patient groups, got %d", len(groups))
	}

	g0 := groups[0]
	if g0.PD1 == nil || g0.PV1 == nil {
		t.Fatalf("expected PD1 and PV1 on group 0")
	}
	if len(g0.NTEs) != 1 || len(g0.Orders) != 2 {
		t.Fatalf("expected 1 patient NTE and 2 orders on group 0, got ntes=%d orders=%d", len(g0.NTEs), len(g0.Orders))
	}
	if len(g0.Orders[0].NTEs) != 1 || g0.Orders[0].ORC == nil || g0.Orders[0].OBR == nil || len(g0.Orders[0].OBXs) != 1 {
		t.Fatalf("unexpected order 0 shape: %+v", g0.Orders[0])
	}
	if _, err := g0.Orders[0].Group.Segment("ZTX"); err != nil {
		t.Errorf("expected ZTX attached to order 0 group: %v", err)
	}
	if g0.Orders[1].ORC == nil || g0.Orders[1].OBR != nil || len(g0.Orders[1].OBXs) != 1 {
		t.Fatalf("unexpected ORC-only order 1 shape: %+v", g0.Orders[1])
	}

	// Group-scoped GetAllValues, GetTimestamp
	obxVals, err := g0.Group.GetAllValues("OBX-5")
	if err != nil || len(obxVals) != 2 {
		t.Fatalf("g0 GetAllValues(OBX-5) = %+v err=%v", obxVals, err)
	}
	ts, err := g0.Orders[0].Group.GetTimestamp("OBR-7")
	if err != nil || !ts.HasTime() {
		t.Fatalf("order 0 OBR-7 GetTimestamp failed: %+v err=%v", ts, err)
	}

	g1 := groups[1]
	if len(g1.Orders) != 1 || g1.Orders[0].OBR == nil || len(g1.Orders[0].OBXs) != 1 {
		t.Fatalf("unexpected group 1 order shape: %+v", g1.Orders)
	}
	if _, err := g1.Orders[0].Group.GetTimestamp("OBR-7"); !HasErrorCode(err, ErrCodeExplicitNull) {
		t.Fatalf("expected ErrCodeExplicitNull for OBR-7 in group 1, got %v", err)
	}
	if _, err := g1.Orders[0].Group.GetTimestamp("OBR-8"); !HasErrorCode(err, ErrCodeInvalidTimestamp) {
		t.Fatalf("expected ErrCodeInvalidTimestamp for absent OBR-8, got %v", err)
	}

	// Nil / empty message returns nil, nil
	var nilMsg *Message
	if pg, err := nilMsg.PatientGroups(); err != nil || pg != nil {
		t.Fatalf("nil Message.PatientGroups = %v, %v", pg, err)
	}
	if pg, err := (&Message{}).PatientGroups(); err != nil || pg != nil {
		t.Fatalf("empty Message.PatientGroups = %v, %v", pg, err)
	}

	// Clinical segment before PID returns ErrCodeAmbiguousPatient
	ambiguous, err := Parse("MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rORC|RE|ORD1\rOBR|1\rOBX|1|NM|GLU||100")
	if err != nil {
		t.Fatalf("Parse ambiguous failed: %v", err)
	}
	if _, err := ambiguous.PatientGroups(); !HasErrorCode(err, ErrCodeAmbiguousPatient) {
		t.Fatalf("expected ErrCodeAmbiguousPatient, got %v", err)
	}
}
