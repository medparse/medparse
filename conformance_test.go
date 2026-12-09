package medparse

import (
	"bytes"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestConformance_DynamicDelimitersAndMSH2(t *testing.T) {
	// Custom MSH-1/MSH-2 delimiters: #, @, $, %, *
	raw := "MSH#@$%*#APP#FAC#RECV#RFAC#20230101120000##ORU@R01#100#P#2.5.1\r" +
		"PID#1##ID%S%1@CHK*SUB$ALTID#DOE@JANE\r" +
		"OBX#1#ST#CODE##hello%F%world%R%again"

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected parse error: %v", err)
	}
	if msg.Enc.FieldSep != '#' || msg.Enc.ComponentSep != '@' || msg.Enc.RepetitionSep != '$' || msg.Enc.EscapeChar != '%' || msg.Enc.SubComponentSep != '*' {
		t.Fatalf("unexpected encoding chars: %+v", msg.Enc)
	}

	// MSH-2 must stay literal, not split on component/repetition chars or unescaped.
	msh2, err := msg.Get("MSH-2")
	if err != nil {
		t.Fatalf("MSH-2 lookup failed: %v", err)
	}
	if msh2 != "@$%*" {
		t.Fatalf("expected literal MSH-2 @$%%*, got %q", msh2)
	}

	// Strict escapes must not choke on MSH-2 either.
	strictParser, err := NewParser(ParseOptions{Escapes: EscapeStrict})
	if err != nil {
		t.Fatalf("NewParser strict: %v", err)
	}
	if _, err := strictParser.ParseString(raw); err != nil {
		t.Fatalf("strict parser failed on valid custom MSH-2: %v", err)
	}

	// Check leaf decode order with custom escape '%'.
	idVal, err := msg.GetValue("PID-3(0)-1")
	if err != nil || idVal.Text != "ID@1" {
		t.Fatalf("expected ID@1, got %+v (err=%v)", idVal, err)
	}
	obxVal, err := msg.GetValue("OBX-5")
	if err != nil || obxVal.Text != "hello#world$again" {
		t.Fatalf("expected hello#world$again, got %+v (err=%v)", obxVal, err)
	}

	// Duplicate/non-printable MSH delimiters rejected with ErrCodeInvalidEncoding.
	badInputs := []string{
		"MSH||~\\&#A",
		"MSH| \t\\&|A",
		"MSH|abcdef|A",
		"MSH|^~\\",
	}
	for _, bad := range badInputs {
		_, err := Parse(bad)
		if !HasErrorCode(err, ErrCodeInvalidEncoding) {
			t.Errorf("expected ErrCodeInvalidEncoding for %q, got %v", bad, err)
		}
	}
}

func TestConformance_FramingAndTrailingWhitespace(t *testing.T) {
	body := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN||DOE^JOHN   "

	// 1. UTF-8 BOM before MLLP VT + FS + CR.
	bomBeforeVT := append([]byte{0xEF, 0xBB, 0xBF, 0x0B}, []byte(body)...)
	bomBeforeVT = append(bomBeforeVT, 0x1C, '\r')
	p, err := NewParser(DefaultParseOptions())
	if err != nil {
		t.Fatal(err)
	}
	msg1, err := p.ParseBytes(bomBeforeVT)
	if err != nil {
		t.Fatalf("bomBeforeVT parse error: %v", err)
	}
	// Trailing whitespace inside segment field MUST be preserved.
	if got, _ := msg1.GetValue("PID-5-2"); got.Text != "JOHN   " {
		t.Fatalf("expected preserved trailing spaces 'JOHN   ', got %q", got.Text)
	}

	// 2. UTF-8 BOM inside MLLP VT + stray FS without VT.
	bomInsideVT := append([]byte{0x0B, 0xEF, 0xBB, 0xBF}, []byte(body)...)
	bomInsideVT = append(bomInsideVT, 0x1C)
	fm, err := p.Framer().Frame(bomInsideVT)
	if err != nil {
		t.Fatalf("bomInsideVT frame error: %v", err)
	}
	if !fm.StrippedBOM || !fm.StrippedMLLP {
		t.Fatalf("expected StrippedBOM=true and StrippedMLLP=true, got %+v", fm)
	}

	// Shared Framer + ParseFramed must match ParseBytes identically.
	msgFramed, err := p.ParseFramed(fm)
	if err != nil {
		t.Fatalf("ParseFramed: %v", err)
	}
	if msgFramed.String() != msg1.String() {
		t.Fatalf("ParseFramed mismatch: %q vs %q", msgFramed.String(), msg1.String())
	}

	// 3. Stray FS suffix without leading VT must be stripped.
	strayFS := append([]byte(body), 0x1C, '\r')
	msgStray, err := p.ParseBytes(strayFS)
	if err != nil {
		t.Fatalf("strayFS parse error: %v", err)
	}
	if got, _ := msgStray.GetValue("PID-5-2"); got.Text != "JOHN   " {
		t.Fatalf("stray FS left artifact in PID-5-2: %q", got.Text)
	}

	// 4. Truncated MLLP (VT without closing FS) must fail with ErrCodeTruncatedMLLP.
	trunc := append([]byte{0x0B}, []byte(body)...)
	_, err = p.ParseBytes(trunc)
	if !HasErrorCode(err, ErrCodeTruncatedMLLP) {
		t.Fatalf("expected ErrCodeTruncatedMLLP, got %v", err)
	}
}

func TestConformance_MultipleMSHBoundary(t *testing.T) {
	multi := "MSH|^~\\&|S1|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN1\r" +
		"MSH#^~\\&#S2#F#R#F#20230102##ADT^A02#2#P#2.5\rPID#1##MRN2"

	// Single-message parser must reject second MSH with ErrCodeMultipleMSH.
	_, err := Parse(multi)
	if !HasErrorCode(err, ErrCodeMultipleMSH) {
		t.Fatalf("expected ErrCodeMultipleMSH, got %v", err)
	}

	// Batch opt-in with MultiMSHSplit parses both with distinct MSH-1/2 delimiters.
	batchParser, err := NewParser(ParseOptions{MultiMSH: MultiMSHSplit})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := batchParser.ParseMany([]byte(multi))
	if err != nil {
		t.Fatalf("ParseMany failed: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	if app, _ := msgs[0].SendingApplication(); app != "S1" {
		t.Errorf("msg[0] app = %q, want S1", app)
	}
	if mrn2, _ := msgs[1].Get("PID-3"); mrn2 != "MRN2" {
		t.Errorf("msg[1] PID-3 = %q, want MRN2", mrn2)
	}
}

func TestConformance_SplitBeforeUnescapeAndStrictEscapes(t *testing.T) {
	// Escaped delimiters must NOT split structure before unescaping.
	raw := "MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\r" +
		"PID|1||ID\\S\\1^COMP2\\R\\X~REP2\\T\\SUB&LEAF\r" +
		"OBX|1|TX|NOTE||a\\F\\b\\.br\\c\\X0A\\d\\E\\e"

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	pid3, _ := msg.Segment("PID")
	f3, _ := pid3.Field(3)
	if f3.RepetitionCount() != 2 {
		t.Fatalf("expected 2 repetitions in PID-3, got %d", f3.RepetitionCount())
	}
	rep0, _ := f3.Repetition(0)
	if len(rep0.Components) != 2 {
		t.Fatalf("expected 2 components in rep0, got %d", len(rep0.Components))
	}
	if rep0.Components[0].Value != "ID^1" {
		t.Errorf("rep0 comp0 = %q, want 'ID^1'", rep0.Components[0].Value)
	}
	if rep0.Components[1].Value != "COMP2~X" {
		t.Errorf("rep0 comp1 = %q, want 'COMP2~X'", rep0.Components[1].Value)
	}
	rep1, _ := f3.Repetition(1)
	if len(rep1.Components[0].SubComponents) != 2 || rep1.Components[0].SubComponents[0] != "REP2&SUB" {
		t.Errorf("rep1 sub0 = %+v, want ['REP2&SUB','LEAF']", rep1.Components[0].SubComponents)
	}

	obx5, _ := msg.GetValue("OBX-5")
	if obx5.Text != "a|b\nc\nd\\e" {
		t.Errorf("OBX-5 = %q, want 'a|b\\nc\\nd\\\\e'", obx5.Text)
	}

	// Valid multi-byte UTF-8 hex escape decodes in both lenient and strict modes.
	utf8Hex := "MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||JOS\\XC3A9\\"
	lenientUTF8, err := Parse(utf8Hex)
	if err != nil {
		t.Fatalf("lenient failed on valid UTF-8 hex: %v", err)
	}
	if got, _ := lenientUTF8.GetValue("OBX-5"); got.Text != "JOSé" {
		t.Errorf("valid UTF-8 hex decoded to %q, want 'JOSé'", got.Text)
	}

	// Malformed or non-UTF-8 hex escapes: preserved in lenient, rejected in strict.
	badHex := "MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||bad\\XZZ\\end"
	lenientMsg, err := Parse(badHex)
	if err != nil {
		t.Fatalf("lenient failed on bad hex: %v", err)
	}
	if got, _ := lenientMsg.GetValue("OBX-5"); got.Text != "bad\\XZZ\\end" {
		t.Errorf("lenient corrupted malformed hex to %q", got.Text)
	}

	loneLatin1Hex := "MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||JOS\\XE9\\"
	lenientLone, err := Parse(loneLatin1Hex)
	if err != nil {
		t.Fatalf("lenient failed on non-UTF-8 hex: %v", err)
	}
	if got, _ := lenientLone.GetValue("OBX-5"); got.Text != "JOS\\XE9\\" {
		t.Errorf("lenient injected invalid UTF-8 from \\XE9\\: %q", got.Text)
	}

	strictParser, _ := NewParser(ParseOptions{Escapes: EscapeStrict})
	if strictUTF8, err := strictParser.ParseString(utf8Hex); err != nil {
		t.Errorf("strict failed on valid UTF-8 hex: %v", err)
	} else if got, _ := strictUTF8.GetValue("OBX-5"); got.Text != "JOSé" {
		t.Errorf("strict valid UTF-8 hex decoded to %q, want 'JOSé'", got.Text)
	}
	for _, tc := range []string{
		badHex,
		loneLatin1Hex,
		"MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||unterminated\\",
		"MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||empty\\\\here",
		"MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||unknown\\Q\\seq",
	} {
		if _, err := strictParser.ParseString(tc); !HasErrorCode(err, ErrCodeInvalidEscape) {
			t.Errorf("expected ErrCodeInvalidEscape for %q, got %v", tc, err)
		}
	}
}

func TestConformance_ExplicitNullAndFieldState(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A08|1|P|2.5\r" +
		"PID|1|\"\"|MRN123^^^MR~||DOE^\"\"^M||\"\"|M\r" +
		"PV1|1|O"

	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// PID-2 = "" -> StateExplicitNull, Text == ""
	v2, err := msg.GetValue("PID-2")
	if err != nil {
		t.Fatal(err)
	}
	if !v2.IsExplicitNull() || v2.State != StateExplicitNull || v2.Text != "" || v2.Raw != `""` {
		t.Fatalf("unexpected PID-2 value: %+v", v2)
	}

	// PID-3(1) = "" -> StateEmpty
	v3r1, _ := msg.GetValue("PID-3(1)")
	if v3r1.State != StateEmpty || v3r1.IsExplicitNull() {
		t.Fatalf("expected PID-3(1) StateEmpty, got %+v", v3r1)
	}

	// PID-5.2 = "" inside DOE^""^M -> component StateExplicitNull
	v52, _ := msg.GetValue("PID-5.2")
	if !v52.IsExplicitNull() || v52.Text != "" {
		t.Fatalf("expected PID-5.2 StateExplicitNull, got %+v", v52)
	}

	// PID-99 -> StateAbsent
	v99, _ := msg.GetValue("PID-99")
	if v99.State != StateAbsent {
		t.Fatalf("expected PID-99 StateAbsent, got %+v", v99)
	}

	// NK1-1 -> StateAbsent
	vnk, _ := msg.GetValue("NK1-1")
	if vnk.State != StateAbsent {
		t.Fatalf("expected NK1-1 StateAbsent, got %+v", vnk)
	}

	// Wire roundtrip must still keep |""|.
	if !strings.Contains(msg.String(), "|\"\"|") {
		t.Fatalf("expected wire roundtrip to keep explicit null |\"\"|, got %q", msg.String())
	}
}

func TestConformance_PatientGroupsAndAmbiguousRefusal(t *testing.T) {
	multiPID := "MSH|^~\\&|LAB|HOSP|R|F|20230101||ORU^R01|1|P|2.5\r" +
		"PID|1||MRN_A^^^MR||ALICE^A\r" +
		"ORC|RE|ORD1\r" +
		"OBR|1|ORD1||GLU||202301011000\r" +
		"OBX|1|NM|GLU||95|mg/dL\r" +
		"PID|2||MRN_B^^^MR||BOB^B\r" +
		"OBR|1|ORD2||A1C||202301011005\r" +
		"OBX|1|SN|A1C||<^5.7|%\r" +
		"OBX|2|NM|WBC||7.2|10*3/uL"

	msg, err := Parse(multiPID)
	if err != nil {
		t.Fatal(err)
	}

	groups, err := msg.PatientGroups()
	if err != nil {
		t.Fatalf("PatientGroups failed: %v", err)
	}
	if len(groups) != 2 {
		t.Fatalf("expected 2 patient groups, got %d", len(groups))
	}

	mrn0, _ := groups[0].Group.GetValue("PID-3[4=MR]-1")
	mrn1, _ := groups[1].Group.GetValue("PID-3[4=MR]-1")
	if mrn0.Text != "MRN_A" || mrn1.Text != "MRN_B" {
		t.Fatalf("group attribution wrong: %q, %q", mrn0.Text, mrn1.Text)
	}
	if len(groups[0].Orders) != 1 || len(groups[0].Orders[0].OBXs) != 1 {
		t.Fatalf("group[0] orders unexpected: %+v", groups[0].Orders)
	}
	if len(groups[1].Orders) != 1 || len(groups[1].Orders[0].OBXs) != 2 {
		t.Fatalf("group[1] orders unexpected: %+v", groups[1].Orders)
	}

	// Ambiguous ORU where OBX precedes PID must be refused.
	orphan := "MSH|^~\\&|LAB|HOSP|R|F|20230101||ORU^R01|1|P|2.5\rOBX|1|NM|GLU||95\rPID|1||MRN1"
	orphanMsg, err := Parse(orphan)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := orphanMsg.PatientGroups(); !HasErrorCode(err, ErrCodeAmbiguousPatient) {
		t.Fatalf("expected ErrCodeAmbiguousPatient, got %v", err)
	}
}

func TestConformance_Timestamps7PrecisionsClockPureAndTZ(t *testing.T) {
	nyLoc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		raw      string
		prec     TimestampPrecision
		hasTime  bool
		hasTZ    bool
		wantTime string
	}{
		{"2023", PrecisionYear, false, false, ""},
		{"202303", PrecisionMonth, false, false, ""},
		{"20230315", PrecisionDay, false, false, ""},
		{"2023031514", PrecisionHour, true, true, "2023-03-15T14:00:00-04:00"},
		{"202303151430", PrecisionMinute, true, true, "2023-03-15T14:30:00-04:00"},
		{"20230315143022", PrecisionSecond, true, true, "2023-03-15T14:30:22-04:00"},
		{"20230315143022.1234", PrecisionMicro, true, true, "2023-03-15T14:30:22.1234-04:00"},
		{"20230315143022-0500", PrecisionSecond, true, true, "2023-03-15T14:30:22-05:00"},
	}

	for _, tc := range cases {
		ts, err := ParseHL7Timestamp(tc.raw, nyLoc)
		if err != nil {
			t.Fatalf("ParseHL7Timestamp(%q) unexpected err: %v", tc.raw, err)
		}
		if ts.Precision != tc.prec {
			t.Errorf("%q precision = %v, want %v", tc.raw, ts.Precision, tc.prec)
		}
		if ts.HasTime() != tc.hasTime {
			t.Errorf("%q HasTime = %v, want %v", tc.raw, ts.HasTime(), tc.hasTime)
		}
		tm, ok := ts.Time()
		if ok != tc.hasTime {
			t.Errorf("%q Time ok = %v, want %v", tc.raw, ok, tc.hasTime)
		}
		if tc.hasTime {
			if got := tm.Format(time.RFC3339Nano); got != tc.wantTime {
				t.Errorf("%q formatted = %q, want %q", tc.raw, got, tc.wantTime)
			}
		} else {
			if !tm.IsZero() {
				t.Errorf("%q date-only invented non-zero time %v", tc.raw, tm)
			}
		}
		if ts.String() != tc.raw {
			t.Errorf("%q roundtrip = %q", tc.raw, ts.String())
		}
	}

	// Reject calendar rollover & invalid offsets.
	invalids := []string{
		"20230229",          // 2023 not leap year
		"20230230",          // Feb 30
		"20231301",          // month 13
		"20230101250000",    // hour 25
		"20230101126000",    // minute 60
		"20230101120000+2500", // offset +25:00
		"202301",            // actually valid, wait -> tested above; use odd length 20231
	}
	invalids[len(invalids)-1] = "20231"
	invalids = append(invalids, "20230101120000.")
	for _, inv := range invalids {
		if _, err := ParseHL7Timestamp(inv, nyLoc); !HasErrorCode(err, ErrCodeInvalidTimestamp) {
			t.Errorf("expected ErrCodeInvalidTimestamp for %q, got %v", inv, err)
		}
	}
}

func TestConformance_StructuredNumeric(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\r" +
		"PID|1||MRN1\r" +
		"OBX|1|SN|TROP||<^0.05|ng/mL\r" +
		"OBX|2|SN|TITR||^1^:^128\r" +
		"OBX|3|NM|WBC||>=100"

	msg, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}

	sn1, err := msg.GetStructuredNumeric("OBX(0)-5")
	if err != nil || sn1.Comparator != "<" || sn1.Num1 == nil || *sn1.Num1 != 0.05 {
		t.Fatalf("OBX(0)-5 SN unexpected: %+v, err=%v", sn1, err)
	}

	sn2, err := msg.GetStructuredNumeric("OBX(1)-5")
	if err != nil || sn2.Num1 == nil || *sn2.Num1 != 1 || sn2.Separator != ":" || sn2.Num2 == nil || *sn2.Num2 != 128 {
		t.Fatalf("OBX(1)-5 SN unexpected: %+v, err=%v", sn2, err)
	}

	sn3, err := msg.GetStructuredNumeric("OBX(2)-5")
	if err != nil || sn3.Comparator != ">=" || sn3.Num1 == nil || *sn3.Num1 != 100 {
		t.Fatalf("OBX(2)-5 SN unexpected: %+v, err=%v", sn3, err)
	}
}

func TestConformance_CharsetAndBounds(t *testing.T) {
	// ISO-8859-1 bytes: 0xE9 = 'é', 0xF1 = 'ñ'
	latin1 := []byte("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN||PE\xF1A^JOS\xE9")

	// Default parser falls back to Latin-1 cleanly.
	msg, err := ParseBytes(latin1)
	if err != nil {
		t.Fatalf("ParseBytes latin1 failed: %v", err)
	}
	if !msg.TranscodedFromLatin1 {
		t.Errorf("expected TranscodedFromLatin1=true")
	}
	if last, _ := msg.GetValue("PID-5-1"); last.Text != "PEñA" {
		t.Errorf("expected PEñA, got %q", last.Text)
	}

	// Strict UTF-8 rejects the same bytes with ErrCodeInvalidUTF8.
	strictP, err := NewParser(ParseOptions{Charset: CharsetStrictUTF8})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := strictP.ParseBytes(latin1); !HasErrorCode(err, ErrCodeInvalidUTF8) {
		t.Errorf("expected ErrCodeInvalidUTF8, got %v", err)
	}

	// Resource bounds: MaxMessageBytes, MaxSegments, MaxRepetitions.
	smallP, err := NewParser(ParseOptions{
		MaxMessageBytes: 32,
		MaxSegments:     2,
		MaxRepetitions:  2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := smallP.ParseBytes(latin1); !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Errorf("expected byte limit error, got %v", err)
	}
	if _, err := smallP.ParseReader(bytes.NewReader(latin1)); !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Errorf("expected reader byte limit error, got %v", err)
	}

	repBoundedP, _ := NewParser(ParseOptions{MaxRepetitions: 2})
	if _, err := repBoundedP.ParseString("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||A~B~C"); !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Errorf("expected repetition limit error, got %v", err)
	}

	segBoundedP, _ := NewParser(ParseOptions{MaxSegments: 2})
	if _, err := segBoundedP.ParseString("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||A\rPV1|1"); !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Errorf("expected segment limit error, got %v", err)
	}
}

func TestConformance_PHISafeErrorsAndConcurrentTenants(t *testing.T) {
	phiMarker := "SUPERSECRETPATIENTNAME12345"

	strictP, err := NewParser(ParseOptions{
		Escapes: EscapeStrict,
		Charset: CharsetStrictUTF8,
	})
	if err != nil {
		t.Fatal(err)
	}

	badInputs := [][]byte{
		[]byte(phiMarker + "|1|2"),
		[]byte("\x0bMSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||" + phiMarker),
		[]byte("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||" + phiMarker + "\rMSH|^~\\&|S|F|R|F|20230101||ADT^A01|2|P|2.5"),
		[]byte("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rOBX|1|TX|NOTE||" + phiMarker + "\\XZZ\\"),
		[]byte("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||" + phiMarker + "\xFF"),
	}
	for i, in := range badInputs {
		_, err := strictP.ParseBytes(in)
		if err == nil {
			t.Fatalf("case %d: expected error", i)
		}
		if strings.Contains(err.Error(), phiMarker) {
			t.Fatalf("case %d: ParseError leaked raw PHI in error: %q", i, err.Error())
		}
	}
	if _, err := strictP.ParseTimestamp(phiMarker); err == nil || strings.Contains(err.Error(), phiMarker) {
		t.Fatalf("timestamp error leaked raw PHI: %v", err)
	}

	// Concurrent multi-tenant execution under -race with distinct configurations.
	pNY, _ := NewParser(ParseOptions{DefaultLocationName: "America/New_York", Escapes: EscapeLenient})
	pUTC, _ := NewParser(ParseOptions{DefaultLocationName: "UTC", Charset: CharsetStrictUTF8, Escapes: EscapeStrict})
	parsers := []*Parser{pNY, pUTC}

	msgRaw := "MSH|^~\\&|S|F|R|F|20230615103000||ADT^A01|1|P|2.5\rPID|1||MRN1^^^MR~ALT^^^PI||DOE^JANE"
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		p := parsers[g%len(parsers)]
		go func(parser *Parser) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				m, err := parser.ParseString(msgRaw)
				if err != nil {
					t.Errorf("concurrent ParseString error: %v", err)
					return
				}
				ts, err := m.GetTimestamp("MSH-7")
				if err != nil || !ts.HasTime() {
					t.Errorf("concurrent GetTimestamp failed: %v", err)
					return
				}
				mrn, err := m.GetValue("PID-3[4=MR]-1")
				if err != nil || mrn.Text != "MRN1" {
					t.Errorf("concurrent predicate failed: %+v err=%v", mrn, err)
					return
				}
			}
		}(p)
	}
	wg.Wait()
}
