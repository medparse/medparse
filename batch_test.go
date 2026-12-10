package medparse

import (
	"strings"
	"testing"
)

func TestBatchSimple(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN1\rMSH|^~\\&|S|F|R|F|20230102||ADT^A01|2|P|2.5\rPID|1||MRN2"
	msgs, err := ParseBatch(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
}

func TestBatchWithFHSWrapper(t *testing.T) {
	raw := "FHS|^~\\&|BATCH\rBHS|^~\\&|BATCH\rMSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN1\rBTS|1\rFTS|1"
	msgs, err := ParseBatch(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("expected 1 message, got %d", len(msgs))
	}
}

func TestBatchEmpty(t *testing.T) {
	msgs, err := ParseBatch("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msgs) != 0 {
		t.Errorf("expected 0 messages, got %d", len(msgs))
	}
}

func TestBatchSingle(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN"
	msgs, err := ParseBatch(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msgs) != 1 {
		t.Errorf("expected 1 message, got %d", len(msgs))
	}
}

func TestBatchScanner(t *testing.T) {
	raw := "FHS|^~\\&|BATCH\rBHS|^~\\&|BATCH\r" +
		"MSH|^~\\&|S1|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN1\r" +
		"MSH|^~\\&|S2|F|R|F|20230102||ADT^A02|2|P|2.5\rPID|1||MRN2\r" +
		"BTS|2\rFTS|2"

	scanner := NewBatchScanner(strings.NewReader(raw))
	var scanned []*Message
	for scanner.Scan() {
		scanned = append(scanned, scanner.Message())
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scanner error: %v", err)
	}

	if len(scanned) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(scanned))
	}

	app1, _ := scanned[0].SendingApplication()
	if app1 != "S1" {
		t.Errorf("expected S1, got %s", app1)
	}

	app2, _ := scanned[1].SendingApplication()
	if app2 != "S2" {
		t.Errorf("expected S2, got %s", app2)
	}
}

func TestBatchScanner_LargeMessagesAndParserOptions(t *testing.T) {
	// >64 KiB segment inside an FHS/BHS batch must scan cleanly without hitting bufio.Scanner 64 KiB cap.
	bigNote := strings.Repeat("N", 160*1024)
	raw := "FHS|^~\\&|BATCH\rBHS|^~\\&|BATCH\r" +
		"MSH|^~\\&|S1|F|R|F|20230615100000||ORU^R01|1|P|2.5\rPID|1||MRN1\rOBX|1|TX|NOTE||" + bigNote + "\r" +
		"MSH|^~\\&|S2|F|R|F|20230615100000||ADT^A01|2|P|2.5\rPID|1||MRN2\r" +
		"BTS|2\rFTS|2"

	msgs, err := ParseBatchReader(strings.NewReader(raw))
	if err != nil {
		t.Fatalf("ParseBatchReader >64 KiB failed: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(msgs))
	}
	gotNote, err := msgs[0].Get("OBX-5")
	if err != nil || len(gotNote) != len(bigNote) {
		t.Fatalf("expected %d-byte OBX-5, got len=%d err=%v", len(bigNote), len(gotNote), err)
	}

	// Parser.NewBatchScanner honors tenant DefaultLocationName and MaxMessageBytes.
	pTZ, err := NewParser(ParseOptions{DefaultLocationName: "America/New_York"})
	if err != nil {
		t.Fatal(err)
	}
	tzMsgs, err := pTZ.ParseBatchReader(strings.NewReader(raw))
	if err != nil || len(tzMsgs) != 2 {
		t.Fatalf("pTZ.ParseBatchReader failed: %v", err)
	}
	ts, err := tzMsgs[0].GetTimestamp("MSH-7")
	if err != nil || ts.Location == nil || ts.Location.String() != "America/New_York" {
		t.Fatalf("expected America/New_York location from Parser.ParseBatchReader, got %+v err=%v", ts, err)
	}

	// Parser.NewBatchScanner rejects messages exceeding MaxMessageBytes.
	pBounded, err := NewParser(ParseOptions{MaxMessageBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	_, err = pBounded.ParseBatchReader(strings.NewReader(raw))
	if !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Fatalf("expected ErrCodeLimitExceeded, got %v", err)
	}

	// Parser.NewBatchScanner honors CharsetStrictUTF8.
	latin1Batch := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN||PE\xF1A"
	pStrict, err := NewParser(ParseOptions{Charset: CharsetStrictUTF8})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pStrict.ParseBatchReader(strings.NewReader(latin1Batch)); !HasErrorCode(err, ErrCodeInvalidUTF8) {
		t.Fatalf("expected ErrCodeInvalidUTF8 in strict batch scan, got %v", err)
	}
}
