package medparse

import "testing"

func TestSetFieldLevel(t *testing.T) {
	msg, _ := Parse(sampleADT)

	err := msg.Set("PID-8", "F")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	val, _ := msg.Get("PID-8")
	if val != "F" {
		t.Errorf("expected 'F', got '%s'", val)
	}
}

func TestSetComponentLevel(t *testing.T) {
	msg, _ := Parse(sampleADT)

	err := msg.Set("PID-5-1", "SMITH")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	val, _ := msg.Get("PID-5-1")
	if val != "SMITH" {
		t.Errorf("expected 'SMITH', got '%s'", val)
	}

	// Other components should be unchanged.
	val, _ = msg.Get("PID-5-2")
	if val != "JOHN" {
		t.Errorf("expected 'JOHN', got '%s'", val)
	}
}

func TestSetSubComponentLevel(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||ID&CHECK^^^AUTH"
	msg, _ := Parse(raw)

	err := msg.Set("PID-3-1-2", "NEWCHECK")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	val, _ := msg.Get("PID-3-1-2")
	if val != "NEWCHECK" {
		t.Errorf("expected 'NEWCHECK', got '%s'", val)
	}
}

func TestSetAutoExtendFields(t *testing.T) {
	msg, _ := Parse(sampleADT)

	// PID only has ~8 fields, set field 20.
	err := msg.Set("PID-20", "EXTENDED")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	val, _ := msg.Get("PID-20")
	if val != "EXTENDED" {
		t.Errorf("expected 'EXTENDED', got '%s'", val)
	}
}

func TestSetAutoExtendComponents(t *testing.T) {
	msg, _ := Parse(sampleADT)

	// PID-5 has 3 components, set component 6.
	err := msg.Set("PID-5-6", "SUFFIX")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	val, _ := msg.Get("PID-5-6")
	if val != "SUFFIX" {
		t.Errorf("expected 'SUFFIX', got '%s'", val)
	}
}

func TestSetMissingSegment(t *testing.T) {
	msg, _ := Parse(sampleADT)
	err := msg.Set("ZZZ-1", "value")
	if err == nil {
		t.Error("expected error for missing segment")
	}
}

func TestSetInvalidPath(t *testing.T) {
	msg, _ := Parse(sampleADT)
	err := msg.Set("PID", "value")
	if err == nil {
		t.Error("expected error for path without field index")
	}
}

func TestSetRoundtrip(t *testing.T) {
	msg, _ := Parse(sampleADT)

	msg.Set("PID-5-1", "SMITH")
	msg.Set("PID-5-2", "JANE")

	// Re-serialize and re-parse.
	raw := msg.String()
	msg2, err := Parse(raw)
	if err != nil {
		t.Fatalf("roundtrip parse error: %v", err)
	}

	val, _ := msg2.Get("PID-5-1")
	if val != "SMITH" {
		t.Errorf("roundtrip expected 'SMITH', got '%s'", val)
	}
	val, _ = msg2.Get("PID-5-2")
	if val != "JANE" {
		t.Errorf("roundtrip expected 'JANE', got '%s'", val)
	}
}

func TestSetDotNotation(t *testing.T) {
	msg, _ := Parse(sampleADT)
	err := msg.Set("PID.5.1", "TAYLOR")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	val, _ := msg.Get("PID-5-1")
	if val != "TAYLOR" {
		t.Errorf("expected 'TAYLOR', got %q", val)
	}
}

func TestSetFieldRepetition(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN123^^^MRN~DEA456^^^DEA"
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Update second repetition
	err = msg.Set("PID-3(1)-1", "NEWDEA")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	val, _ := msg.Get("PID-3(1)-1")
	if val != "NEWDEA" {
		t.Errorf("expected 'NEWDEA', got %q", val)
	}

	// First repetition should remain unchanged
	val0, _ := msg.Get("PID-3(0)-1")
	if val0 != "MRN123" {
		t.Errorf("expected 'MRN123', got %q", val0)
	}

	// Verify serialization preserves both repetitions
	serialized := msg.String()
	msg2, err := Parse(serialized)
	if err != nil {
		t.Fatalf("failed to reparse serialized message: %v", err)
	}

	v0, _ := msg2.Get("PID-3(0)-1")
	v1, _ := msg2.Get("PID-3(1)-1")
	if v0 != "MRN123" || v1 != "NEWDEA" {
		t.Errorf("roundtrip field repetition failed: v0=%q, v1=%q", v0, v1)
	}
}

func TestSetBoundsAndSafety(t *testing.T) {
	msg, err := Parse(sampleADT)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}

	limitPaths := []string{
		"PID-999999999",
		"PID-3(999999999)-1",
		"PID-5-999999999",
		"PID-5-1-999999999",
	}
	for _, p := range limitPaths {
		err := msg.Set(p, "VAL")
		if !HasErrorCode(err, ErrCodeLimitExceeded) {
			t.Errorf("Set(%q) expected ErrCodeLimitExceeded, got %v", p, err)
		}
	}

	pid, err := msg.Segment("PID")
	if err != nil {
		t.Fatalf("missing PID: %v", err)
	}
	if err := pid.SetField(999999999, "VAL"); !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Errorf("SetField(999999999) expected ErrCodeLimitExceeded, got %v", err)
	}

	if err := msg.Set("PID-5-1-1-1", "VAL"); !HasErrorCode(err, ErrCodeInvalidPath) {
		t.Errorf("Set(>4 levels) expected ErrCodeInvalidPath, got %v", err)
	}

	if err := msg.Set("PID(-1)-1", "VAL"); err == nil {
		t.Errorf("expected error for negative segment repetition")
	}
	if err := msg.Set("PID-3(-1)-1", "VAL"); !HasErrorCode(err, ErrCodeInvalidPath) {
		t.Errorf("Set(PID-3(-1)-1) expected ErrCodeInvalidPath, got %v", err)
	}
	if err := msg.Set("PID(0)foo-1", "VAL"); err == nil {
		t.Errorf("expected error for malformed trailing segment selector")
	}
}

func TestSetFieldStateSync(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\r" +
		"PID|1||MRN123^^^MR~DEA456^^^DEA||DOE^JOHN^M"
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}

	// Auto-extended field should be StatePresent while gaps remain StateEmpty.
	if err := msg.Set("PID-20", "EXTENDED"); err != nil {
		t.Fatalf("Set PID-20: %v", err)
	}
	v20, err := msg.GetValue("PID-20")
	if err != nil || v20.State != StatePresent || v20.Text != "EXTENDED" {
		t.Errorf("PID-20 GetValue = %+v (err=%v), want present EXTENDED", v20, err)
	}
	v19, err := msg.GetValue("PID-19")
	if err != nil || v19.State != StateEmpty {
		t.Errorf("PID-19 GetValue = %+v (err=%v), want StateEmpty", v19, err)
	}

	// Setting explicit HL7 null "" must synchronize StateExplicitNull.
	if err := msg.Set("PID-5-2", `""`); err != nil {
		t.Fatalf("Set PID-5-2 explicit null: %v", err)
	}
	v52, err := msg.GetValue("PID-5-2")
	if err != nil || !v52.IsExplicitNull() || v52.Text != "" || v52.Raw != `""` {
		t.Errorf("PID-5-2 explicit null = %+v (err=%v)", v52, err)
	}

	// Clearing component to "" must transition to StateEmpty.
	if err := msg.Set("PID-5-2", ""); err != nil {
		t.Fatalf("Set PID-5-2 empty: %v", err)
	}
	v52Empty, err := msg.GetValue("PID-5-2")
	if err != nil || v52Empty.State != StateEmpty {
		t.Errorf("PID-5-2 empty = %+v (err=%v), want StateEmpty", v52Empty, err)
	}

	// Field repetition update updates StatePresent.
	if err := msg.Set("PID-3(1)-1", "NEWDEA"); err != nil {
		t.Fatalf("Set PID-3(1)-1: %v", err)
	}
	vRep, err := msg.GetValue("PID-3(1)-1")
	if err != nil || vRep.State != StatePresent || vRep.Text != "NEWDEA" {
		t.Errorf("PID-3(1)-1 = %+v (err=%v), want present NEWDEA", vRep, err)
	}

	// Sub-component set updates StatePresent.
	if err := msg.Set("PID-3(0)-1-2", "CHK"); err != nil {
		t.Fatalf("Set PID-3(0)-1-2: %v", err)
	}
	vSub, err := msg.GetValue("PID-3(0)-1-2")
	if err != nil || vSub.State != StatePresent || vSub.Text != "CHK" {
		t.Errorf("PID-3(0)-1-2 = %+v (err=%v), want present CHK", vSub, err)
	}

	// Field-level set without repetition replaces the entire repeating field.
	if err := msg.Set("PID-3", "SINGLE"); err != nil {
		t.Fatalf("Set PID-3: %v", err)
	}
	vWhole, err := msg.GetValue("PID-3")
	if err != nil || vWhole.State != StatePresent || vWhole.Text != "SINGLE" {
		t.Errorf("PID-3 = %+v (err=%v), want present SINGLE", vWhole, err)
	}
}
