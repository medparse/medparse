package medparse

import (
	"errors"
	"sync"
	"testing"
)

func TestValidateADTA01Valid(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rEVN|A01\rPID|1||MRN\rPV1|1|I|4EAST"
	msg, _ := Parse(raw)

	err := msg.Validate()
	if err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

func TestValidateADTA01MissingEVN(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN\rPV1|1|I|4EAST"
	msg, _ := Parse(raw)

	err := msg.Validate()
	if err == nil {
		t.Fatal("expected validation error")
	}

	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("expected ValidationError, got %T", err)
	}
	if len(ve.Missing) != 1 || ve.Missing[0] != "EVN" {
		t.Errorf("expected missing [EVN], got %v", ve.Missing)
	}
}

func TestValidateORUR01(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rPID|1||MRN\rOBR|1\rOBX|1|NM|CODE||100"
	msg, _ := Parse(raw)

	err := msg.Validate()
	if err != nil {
		t.Errorf("expected valid, got: %v", err)
	}
}

func TestValidateUnknownMessageType(t *testing.T) {
	raw := "MSH|^~\\&|S|F|R|F|20230101||ZZZ^Z99|1|P|2.5\rPID|1||MRN"
	msg, _ := Parse(raw)

	// Unknown message type — no rules, should pass.
	err := msg.Validate()
	if err != nil {
		t.Errorf("expected nil for unknown type, got: %v", err)
	}
}

func TestErrorWrapping(t *testing.T) {
	// ParseError wraps ErrParse.
	_, err := Parse("")
	if !errors.Is(err, ErrParse) {
		t.Errorf("expected errors.Is(err, ErrParse), got %v", err)
	}

	// KeyError wraps ErrNotFound.
	msg, _ := Parse(sampleADT)
	_, err = msg.Segment("ZZZ")
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("expected errors.Is(err, ErrNotFound), got %v", err)
	}

	// IndexError wraps ErrIndex.
	pid, _ := msg.Segment("PID")
	_, err = pid.Field(999)
	if !errors.Is(err, ErrIndex) {
		t.Errorf("expected errors.Is(err, ErrIndex), got %v", err)
	}

	// errors.As works too.
	var ke *KeyError
	_, err = msg.Segment("ZZZ")
	if !errors.As(err, &ke) {
		t.Errorf("expected errors.As to work for KeyError")
	}
	if ke.Name != "ZZZ" {
		t.Errorf("expected 'ZZZ', got '%s'", ke.Name)
	}
}

func TestRegisterRequiredSegments(t *testing.T) {
	RegisterRequiredSegments("CUSTOM_C01", []string{"MSH", "PID", "Z01"})

	raw := "MSH|^~\\&|S|F|R|F|20230101||CUSTOM^C01|1|P|2.5\rPID|1||MRN"
	msg, _ := Parse(raw)

	err := msg.Validate()
	if err == nil {
		t.Fatal("expected validation error for missing Z01 segment")
	}

	// Add Z01 segment and revalidate
	msg.AddSegment("Z01", "CUSTOM_DATA")
	err = msg.Validate()
	if err != nil {
		t.Errorf("expected valid after adding Z01, got: %v", err)
	}
}

func TestValidateRequiredFields(t *testing.T) {
	msg, _ := Parse(sampleADT)

	// Valid fields present
	err := msg.ValidateRequiredFields("MSH-9-1", "PID-5-1")
	if err != nil {
		t.Errorf("expected valid fields, got: %v", err)
	}

	// Missing / empty field
	err = msg.ValidateRequiredFields("PID-5-1", "PID-19")
	if err == nil {
		t.Error("expected error for empty field PID-19")
	}
}

func TestParserValidate_TenantRequiredSegments(t *testing.T) {
	pTenant, err := NewParser(ParseOptions{
		RequiredSegments: map[string][]string{
			"ADT_A01": {"MSH", "PID", "ZPD"},
			"ACK":     {"MSH", "MSA"},
		},
	})
	if err != nil {
		t.Fatalf("NewParser failed: %v", err)
	}

	// Exact ADT_A01 rule fails when ZPD is missing (even though global ADT_A01 requires EVN/PV1, not ZPD).
	msgMissingZPD, err := pTenant.ParseString("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rEVN|A01\rPID|1||MRN\rPV1|1")
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}
	verr := pTenant.Validate(msgMissingZPD)
	var ve *ValidationError
	if !errors.As(verr, &ve) || ve.MessageType != "ADT_A01" || len(ve.Missing) != 1 || ve.Missing[0] != "ZPD" {
		t.Fatalf("expected missing ZPD for ADT_A01, got %v", verr)
	}

	// Adding ZPD satisfies the tenant rule even without EVN/PV1.
	msgValidTenant, err := pTenant.ParseString("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN\rZPD|1|CUSTOM")
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}
	if err := pTenant.Validate(msgValidTenant); err != nil {
		t.Fatalf("expected valid tenant ADT_A01, got %v", err)
	}

	// Generic event-type fallback ("ACK") matches ACK^A01.
	msgACK, err := pTenant.ParseString("MSH|^~\\&|S|F|R|F|20230101||ACK^A01|1|P|2.5")
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}
	verr = pTenant.Validate(msgACK)
	if !errors.As(verr, &ve) || ve.MessageType != "ACK" || len(ve.Missing) != 1 || ve.Missing[0] != "MSA" {
		t.Fatalf("expected ACK fallback missing MSA, got %v", verr)
	}

	// Message type not in tenant RequiredSegments passes (returns nil).
	msgORU, err := pTenant.ParseString("MSH|^~\\&|S|F|R|F|20230101||ORU^R01|1|P|2.5\rPID|1||MRN")
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}
	if err := pTenant.Validate(msgORU); err != nil {
		t.Fatalf("expected nil for unconfigured message type in tenant rules, got %v", err)
	}

	// Parser with empty RequiredSegments falls back to global Message.Validate().
	pDefault, err := NewParser(DefaultParseOptions())
	if err != nil {
		t.Fatalf("NewParser default failed: %v", err)
	}
	if err := pDefault.Validate(msgMissingZPD); err != nil {
		t.Fatalf("expected global Message.Validate() pass, got %v", err)
	}
	if err := pDefault.Validate(msgValidTenant); err == nil {
		t.Fatalf("expected global Message.Validate() failure for missing EVN/PV1")
	}

	// Concurrent Parser.Validate under -race across distinct tenant rules.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				if idx%2 == 0 {
					if err := pTenant.Validate(msgValidTenant); err != nil {
						t.Errorf("concurrent tenant Validate failed: %v", err)
						return
					}
				} else {
					if err := pDefault.Validate(msgMissingZPD); err != nil {
						t.Errorf("concurrent default Validate failed: %v", err)
						return
					}
				}
			}
		}(i)
	}
	wg.Wait()
}
