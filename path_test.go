package medparse

import (
	"testing"
)

func TestCompiledPath_SegmentPredicates(t *testing.T) {
	raw := "MSH|^~\\&|SEND|FAC|RECV|FAC|20230101120000||ORU^R01|MSG1|P|2.5\r" +
		"PID|1||MRN1^^^FAC^MR~ALT2^^^STATE^PI||DOE^JANE\r" +
		"DG1|1||I10^Hypertension^ICD10|||W\r" +
		"DG1|2||C34.90^Lung neoplasm^ICD10|||A\r" +
		"DG1|3||E11.9^Diabetes^ICD10|||A\r" +
		"OBX|1|NM|GLU||100|mg/dL\r" +
		"OBX|2|TX|NOTE||\"\"|text\r" +
		"OBX|3|NM|A1C||6.4|%\r" +
		"OBX|4|TX|NOTE||Normal|text"

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	// Single segment predicate: DG1[6=A]-3.1 -> first admitting diagnosis (C34.90)
	v, err := msg.GetValue("DG1[6=A]-3.1")
	if err != nil || v.State != StatePresent || v.Text != "C34.90" {
		t.Fatalf("DG1[6=A]-3.1 = %+v, err=%v", v, err)
	}

	// Compound '&' segment predicate: match DG1 with field 6 = A AND field 3.1 = E11.9
	v, err = msg.GetValue("DG1[6=A & 3.1=E11.9]-3.2")
	if err != nil || v.State != StatePresent || v.Text != "Diabetes" {
		t.Fatalf("DG1[6=A & 3.1=E11.9]-3.2 = %+v, err=%v", v, err)
	}

	// Segment predicate combined with field predicate: PID[1=1]-3[5=MR]-1
	v, err = msg.GetValue("PID[1=1]-3[5=MR]-1")
	if err != nil || v.State != StatePresent || v.Text != "MRN1" {
		t.Fatalf("PID[1=1]-3[5=MR]-1 = %+v, err=%v", v, err)
	}

	// EvalAll across multiple matching segments via segment predicate
	cpAll, err := CompilePath("OBX[2=NM]-5")
	if err != nil {
		t.Fatalf("CompilePath failed: %v", err)
	}
	vals, err := cpAll.EvalAll(msg)
	if err != nil || len(vals) != 2 || vals[0].Text != "100" || vals[1].Text != "6.4" {
		t.Fatalf("OBX[2=NM]-5 EvalAll = %+v, err=%v", vals, err)
	}

	// Segment predicate matching explicit-null field value does not match literal `""`
	// because predicate matching requires StatePresent.
	v, err = msg.GetValue("OBX[2=TX & 5=Normal]-1")
	if err != nil || v.State != StatePresent || v.Text != "4" {
		t.Fatalf("OBX[2=TX & 5=Normal]-1 = %+v, err=%v", v, err)
	}
	vNull, err := msg.GetValue(`OBX[5=""]-1`)
	if err == nil && vNull.State != StateAbsent {
		t.Fatalf("expected absent or error for empty quoted predicate, got %+v", vNull)
	}

	// Unmatched segment predicate yields StateAbsent
	v, err = msg.GetValue("DG1[6=Z]-3.1")
	if err != nil || v.State != StateAbsent {
		t.Fatalf("expected StateAbsent for unmatched predicate, got %+v err=%v", v, err)
	}
}

func TestCompiledPath_InvalidSegmentPredicateSyntax(t *testing.T) {
	badPaths := []string{
		"",
		"DG1[]-3",
		"DG1[6=]-3",
		"DG1[0=A]-3",
		"DG1[1.2.3.4=A]-3",
		"DG1(0)[6=A]-3",
		"DG1[6=A](0)-3",
		"DG1[6]-3",
		"PID-3[1.2.3=A]-1",
		"PID-3(0)[5=MR]-1",
		"PID-3-0",
		"PID-3-1-0",
		"PID-3-",
		"PID[",
	}
	for _, p := range badPaths {
		if _, err := CompilePath(p); !HasErrorCode(err, ErrCodeInvalidPath) {
			t.Errorf("CompilePath(%q) expected ErrCodeInvalidPath, got %v", p, err)
		}
	}
}
