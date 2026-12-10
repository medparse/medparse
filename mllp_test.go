package medparse

import (
	"bytes"
	"io"
	"strings"
	"testing"
)

func TestDetectMLLP(t *testing.T) {
	framed := "\x0bMSH|...\x1c\r"
	if !IsMLLPFramed([]byte(framed)) {
		t.Error("expected MLLP detection")
	}
}

func TestDetectMLLPNoTrailingCR(t *testing.T) {
	framed := "\x0bMSH|...\x1c"
	if !IsMLLPFramed([]byte(framed)) {
		t.Error("expected MLLP detection")
	}
}

func TestNotMLLP(t *testing.T) {
	if IsMLLPFramed([]byte("MSH|...")) {
		t.Error("should not detect MLLP")
	}
}

func TestStripMLLP(t *testing.T) {
	framed := "\x0bMSH|^~\\&|SENDER\x1c\r"
	if got := StripMLLP(framed); got != "MSH|^~\\&|SENDER" {
		t.Errorf("expected 'MSH|^~\\&|SENDER', got '%s'", got)
	}
}

func TestStripMLLPNoCR(t *testing.T) {
	framed := "\x0bMSH|^~\\&|SENDER\x1c"
	if got := StripMLLP(framed); got != "MSH|^~\\&|SENDER" {
		t.Errorf("expected 'MSH|^~\\&|SENDER', got '%s'", got)
	}
}

func TestStripNoMLLPPassthrough(t *testing.T) {
	raw := "MSH|^~\\&|SENDER"
	if got := StripMLLP(raw); got != raw {
		t.Errorf("expected passthrough, got '%s'", got)
	}
}

func TestShortData(t *testing.T) {
	if IsMLLPFramed([]byte("AB")) {
		t.Error("should not detect MLLP for short data")
	}
	if got := StripMLLP("AB"); got != "AB" {
		t.Errorf("expected 'AB', got '%s'", got)
	}
}

func TestMLLPFramedParse(t *testing.T) {
	raw := "\x0bMSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN\x1c\r"
	msg, err := Parse(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(msg.Segments) != 2 {
		t.Errorf("expected 2 segments, got %d", len(msg.Segments))
	}
}

func TestWrapMLLP(t *testing.T) {
	msg := "MSH|^~\\&|TEST"
	wrapped := WrapMLLPString(msg)
	expected := "\x0b" + msg + "\x1c\r"
	if wrapped != expected {
		t.Errorf("WrapMLLPString = %q, expected %q", wrapped, expected)
	}
	if !IsMLLPFramed([]byte(wrapped)) {
		t.Error("wrapped string should be identified as MLLP framed")
	}
	stripped := StripMLLP(wrapped)
	if stripped != msg {
		t.Errorf("StripMLLP = %q, expected %q", stripped, msg)
	}
}

func TestMLLPStreamingReaderAndWriter(t *testing.T) {
	var buf bytes.Buffer
	writer := NewMLLPWriter(&buf)

	msg1 := "MSH|^~\\&|APP1||||20230101||ADT^A01|1|P|2.5"
	msg2 := "MSH|^~\\&|APP2||||20230101||ADT^A02|2|P|2.5"

	err := writer.WriteString(msg1)
	if err != nil {
		t.Fatalf("writer error: %v", err)
	}
	err = writer.WriteString(msg2)
	if err != nil {
		t.Fatalf("writer error: %v", err)
	}

	reader := NewMLLPReader(&buf)

	got1, err := reader.ReadString()
	if err != nil {
		t.Fatalf("reading msg1: %v", err)
	}
	if got1 != msg1 {
		t.Errorf("expected msg1 %q, got %q", msg1, got1)
	}

	got2, err := reader.ReadString()
	if err != nil {
		t.Fatalf("reading msg2: %v", err)
	}
	if got2 != msg2 {
		t.Errorf("expected msg2 %q, got %q", msg2, got2)
	}

	// Next read should be EOF
	_, err = reader.ReadString()
	if err != io.EOF {
		t.Errorf("expected EOF, got %v", err)
	}
}

func TestMLLPReader_LargePayloadsAndBounds(t *testing.T) {
	// Payload > 64 KiB (128 KiB and 256 KiB) must succeed without bufio.Scanner token limit errors.
	large1 := "MSH|^~\\&|APP1||||20230101||ORU^R01|1|P|2.5\rOBX|1|TX|NOTE||" + strings.Repeat("A", 128*1024)
	large2 := "MSH|^~\\&|APP2||||20230101||ORU^R01|2|P|2.5\rOBX|1|TX|NOTE||" + strings.Repeat("B", 256*1024)

	var wire bytes.Buffer
	// Leading inter-frame noise + frame without trailing CR + frame with trailing CR
	wire.WriteString("\r\nNOISE")
	wire.WriteByte(mllpStart)
	wire.WriteString(large1)
	wire.WriteByte(mllpEnd) // omit CR intentionally
	wire.Write(WrapMLLP([]byte(large2)))

	reader := NewMLLPReader(&wire)
	got1, err := reader.ReadString()
	if err != nil || got1 != large1 {
		t.Fatalf("large1 mismatch: len=%d err=%v", len(got1), err)
	}
	got2, err := reader.ReadString()
	if err != nil || got2 != large2 {
		t.Fatalf("large2 mismatch: len=%d err=%v", len(got2), err)
	}
	if _, err := reader.ReadMessage(); err != io.EOF {
		t.Fatalf("expected io.EOF after frames, got %v", err)
	}

	// Enforce MaxMessageBytes via Parser.NewMLLPReader without leaking PHI.
	phi := "SECRET_PATIENT_MRN_987654"
	p, err := NewParser(ParseOptions{MaxMessageBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	oversized := WrapMLLP([]byte("MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rPID|1||" + phi + "\rOBX|1|TX|N||" + strings.Repeat("X", 2048)))
	_, err = p.NewMLLPReader(bytes.NewReader(oversized)).ReadMessage()
	if !HasErrorCode(err, ErrCodeLimitExceeded) {
		t.Fatalf("expected ErrCodeLimitExceeded, got %v", err)
	}
	if strings.Contains(err.Error(), phi) {
		t.Fatalf("MLLP limit error leaked PHI: %q", err.Error())
	}

	// Truncated MLLP frame returns ErrCodeTruncatedMLLP.
	trunc := []byte{mllpStart}
	trunc = append(trunc, []byte("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5")...)
	_, err = NewMLLPReader(bytes.NewReader(trunc)).ReadMessage()
	if !HasErrorCode(err, ErrCodeTruncatedMLLP) {
		t.Fatalf("expected ErrCodeTruncatedMLLP, got %v", err)
	}
}

func TestScanMLLP_DirectSplitFunc(t *testing.T) {
	wire := append([]byte("NOISE"), WrapMLLP([]byte("MSH|^~\\&|1"))...)
	wire = append(wire, WrapMLLP([]byte("MSH|^~\\&|2"))...)

	adv, tok, err := ScanMLLP(wire, false)
	if err != nil || adv != 5 || tok != nil {
		t.Fatalf("noise advance = (%d, %q, %v)", adv, tok, err)
	}
	wire = wire[adv:]
	adv, tok, err = ScanMLLP(wire, false)
	if err != nil || string(tok) != "MSH|^~\\&|1" {
		t.Fatalf("frame 1 = (%d, %q, %v)", adv, tok, err)
	}
	wire = wire[adv:]
	adv, tok, err = ScanMLLP(wire, true)
	if err != nil || string(tok) != "MSH|^~\\&|2" || adv != len(wire) {
		t.Fatalf("frame 2 = (%d, %q, %v)", adv, tok, err)
	}
}
