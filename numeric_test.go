package medparse

import "testing"

func TestStructuredNumeric_InlineRangesAndErrors(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		wantCmp string
		wantN1  float64
		wantSep string
		wantN2  *float64
	}{
		{"plain", "42.5", "", 42.5, "", nil},
		{"negative", "-12.25", "", -12.25, "", nil},
		{"range_tight", "10-20", "", 10, "-", floatPtr(20)},
		{"range_spaced", "10 - 20", "", 10, "-", floatPtr(20)},
		{"ratio_colon", "1:128", "", 1, ":", floatPtr(128)},
		{"ratio_slash", "10/20", "", 10, "/", floatPtr(20)},
		{"tolerance_pm", "10 +/- 2", "", 10, "+/-", floatPtr(2)},
		{"neg_to_neg", "-5--1", "", -5, "-", floatPtr(-1)},
		{"neg_to_pos", "-5 - 10", "", -5, "-", floatPtr(10)},
		{"sci_range", "1e-3-2e-3", "", 1e-3, "-", floatPtr(2e-3)},
		{"cmp_and_range", ">= 10-20", ">=", 10, "-", floatPtr(20)},
		{"not_equal", "<> 0", "<>", 0, "", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sn, err := ParseStructuredNumeric(tc.raw)
			if err != nil {
				t.Fatalf("ParseStructuredNumeric(%q) unexpected err: %v", tc.raw, err)
			}
			if sn.Comparator != tc.wantCmp {
				t.Errorf("Comparator = %q, want %q", sn.Comparator, tc.wantCmp)
			}
			if sn.Num1 == nil || *sn.Num1 != tc.wantN1 {
				t.Errorf("Num1 = %v, want %v", sn.Num1, tc.wantN1)
			}
			if sn.Separator != tc.wantSep {
				t.Errorf("Separator = %q, want %q", sn.Separator, tc.wantSep)
			}
			if tc.wantN2 == nil {
				if sn.Num2 != nil {
					t.Errorf("Num2 = %v, want nil", *sn.Num2)
				}
			} else if sn.Num2 == nil || *sn.Num2 != *tc.wantN2 {
				t.Errorf("Num2 = %v, want %v", sn.Num2, *tc.wantN2)
			}
		})
	}

	// Explicit null
	if _, err := ParseStructuredNumeric(`""`); !HasErrorCode(err, ErrCodeExplicitNull) {
		t.Errorf("expected ErrCodeExplicitNull, got %v", err)
	}

	// Invalid / NaN / Inf / missing operand
	for _, bad := range []string{"", "   ", ">=", "NaN", "Inf", "-Inf", "abc", "10-abc", "10-Inf"} {
		if _, err := ParseStructuredNumeric(bad); !HasErrorCode(err, ErrCodeInvalidNumeric) {
			t.Errorf("ParseStructuredNumeric(%q) expected ErrCodeInvalidNumeric, got %v", bad, err)
		}
	}
}

func TestStructuredNumeric_FourComponentAndGroup(t *testing.T) {
	raw := "MSH|^~\\&|LAB|H|R|F|20230101||ORU^R01|1|P|2.5\r" +
		"PID|1||MRN1\r" +
		"OBR|1||ORD1\r" +
		"OBX|1|SN|WBC||^10^-^20|10*3/uL\r" +
		"OBX|2|SN|TIT||^1^:^64\r" +
		"OBX|3|SN|EMPTY||^\r" +
		"OBX|4|SN|NULL||\"\"\r" +
		"OBX|5|SN|COMP||PRE^10-20"

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	groups, err := msg.PatientGroups()
	if err != nil || len(groups) != 1 {
		t.Fatalf("PatientGroups failed: %v", err)
	}
	g := groups[0].Group

	sn1, err := g.GetStructuredNumeric("OBX(0)-5")
	if err != nil || sn1.Num1 == nil || *sn1.Num1 != 10 || sn1.Separator != "-" || sn1.Num2 == nil || *sn1.Num2 != 20 {
		t.Fatalf("OBX(0)-5 = %+v err=%v", sn1, err)
	}
	sn2, err := g.GetStructuredNumeric("OBX(1)-5")
	if err != nil || sn2.Num1 == nil || *sn2.Num1 != 1 || sn2.Separator != ":" || sn2.Num2 == nil || *sn2.Num2 != 64 {
		t.Fatalf("OBX(1)-5 = %+v err=%v", sn2, err)
	}
	if _, err := g.GetStructuredNumeric("OBX(2)-5"); !HasErrorCode(err, ErrCodeInvalidNumeric) {
		t.Fatalf("OBX(2)-5 expected ErrCodeInvalidNumeric, got %v", err)
	}
	if _, err := g.GetStructuredNumeric("OBX(3)-5"); !HasErrorCode(err, ErrCodeExplicitNull) {
		t.Fatalf("OBX(3)-5 expected ErrCodeExplicitNull, got %v", err)
	}
	sn5, err := g.GetStructuredNumeric("OBX(4)-5.2")
	if err != nil || sn5.Num1 == nil || *sn5.Num1 != 10 || sn5.Num2 == nil || *sn5.Num2 != 20 {
		t.Fatalf("OBX(4)-5.2 = %+v err=%v", sn5, err)
	}
	if _, err := g.GetStructuredNumeric("OBX(99)-5"); !HasErrorCode(err, ErrCodeInvalidNumeric) {
		t.Fatalf("OBX(99)-5 expected ErrCodeInvalidNumeric, got %v", err)
	}
}

func floatPtr(v float64) *float64 { return &v }
