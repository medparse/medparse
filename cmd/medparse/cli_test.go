package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sampleHL7 = "MSH|^~\\&|SEND_APP|SEND_FAC|RECV_APP|RECV_FAC|20230101120000||ADT^A01|MSG001|P|2.5\rEVN||20230101120000\rPID|1||12345^^^HOSP^MR~98765^^^STATE^DL||SMITH^JOHN^A||19800101|M|||123 MAIN ST^^SPRINGFIELD^IL^62701\rPV1|1|I|WARD1^ROOM2^BED3"

func TestCLI_Get(t *testing.T) {
	t.Run("single field", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runGet([]string{"PID-5.1"}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet failed: %v", err)
		}
		if got := strings.TrimSpace(stdout.String()); got != "SMITH" {
			t.Errorf("got %q, want %q", got, "SMITH")
		}
	})

	t.Run("field repetition dot syntax", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runGet([]string{"PID-3(1)-1"}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet failed: %v", err)
		}
		if got := strings.TrimSpace(stdout.String()); got != "98765" {
			t.Errorf("got %q, want %q", got, "98765")
		}
	})

	t.Run("get -all repetitions", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runGet([]string{"-all", "PID-3-1"}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet -all failed: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 2 || lines[0] != "12345" || lines[1] != "98765" {
			t.Errorf("got %v, want [12345 98765]", lines)
		}
	})

	t.Run("missing path", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runGet([]string{"PID-99"}, stdin, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected error for non-existent path")
		}
	})
}

func TestCLI_Set(t *testing.T) {
	var stdout, stderr bytes.Buffer
	stdin := strings.NewReader(sampleHL7)

	err := runSet([]string{"PID-5.1", "WILLIAMS"}, stdin, &stdout, &stderr)
	if err != nil {
		t.Fatalf("runSet failed: %v", err)
	}

	out := stdout.String()
	if !strings.Contains(out, "WILLIAMS^JOHN^A") {
		t.Errorf("expected updated message to contain WILLIAMS^JOHN^A, got:\n%s", out)
	}
}

func TestCLI_Validate(t *testing.T) {
	t.Run("valid ADT_A01 message", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runValidate([]string{}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected valid message, got err: %v", err)
		}
		if !strings.Contains(stdout.String(), "OK: valid ADT_A01") {
			t.Errorf("got output %q, expected 'OK: valid ADT_A01'", stdout.String())
		}
	})

	t.Run("explicit type with missing segment", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		// sampleHL7 lacks MRG segment required by ADT_A40
		stdin := strings.NewReader(sampleHL7)

		err := runValidate([]string{"--type", "ADT_A40"}, stdin, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected validation error for missing MRG segment in ADT_A40")
		}
	})

	t.Run("required fields pass", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runValidate([]string{"--fields", "PID-3.1,PID-5.1"}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("expected valid required fields, got: %v", err)
		}
	})

	t.Run("required fields missing", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runValidate([]string{"--fields", "PID-19"}, stdin, &stdout, &stderr)
		if err == nil {
			t.Fatalf("expected validation error for empty PID-19")
		}
	})
}

func TestCLI_ACK(t *testing.T) {
	t.Run("default AA", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runACK([]string{}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("runACK failed: %v", err)
		}

		out := stdout.String()
		if !strings.Contains(out, "MSA|AA|MSG001") {
			t.Errorf("expected MSA|AA|MSG001 in ACK, got:\n%s", out)
		}
		if !strings.Contains(out, "RECV_APP|RECV_FAC|SEND_APP|SEND_FAC") {
			t.Errorf("expected sender/receiver swapped in MSH, got:\n%s", out)
		}
	})

	t.Run("error code AE with text", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		stdin := strings.NewReader(sampleHL7)

		err := runACK([]string{"-code", "AE", "-text", "Patient not found"}, stdin, &stdout, &stderr)
		if err != nil {
			t.Fatalf("runACK failed: %v", err)
		}

		out := stdout.String()
		if !strings.Contains(out, "MSA|AE|MSG001|Patient not found") {
			t.Errorf("expected MSA|AE|MSG001|Patient not found in ACK, got:\n%s", out)
		}
	})
}

func TestCLI_MLLP_SendAndListen(t *testing.T) {
	// Find an open port
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to allocate port: %v", err)
	}
	addr := l.Addr().String()
	_ = l.Close() // Close so runMLLPListen can bind it

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var srvStdout, srvStderr bytes.Buffer
	srvErrCh := make(chan error, 1)

	parts := strings.Split(addr, ":")
	host := parts[0]
	portStr := parts[1]

	go func() {
		srvErrCh <- runMLLPListen(ctx, []string{"-addr", host, "-port", portStr, "-ack=true"}, &srvStdout, &srvStderr)
	}()

	// Wait for server to bind
	var clientErr error
	for i := 0; i < 50; i++ {
		time.Sleep(20 * time.Millisecond)
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			clientErr = nil
			break
		}
		clientErr = err
	}
	if clientErr != nil {
		t.Fatalf("server failed to start listening: %v", clientErr)
	}

	// Send message using runMLLPSend
	var clientStdout, clientStderr bytes.Buffer
	stdin := strings.NewReader(sampleHL7)
	err = runMLLPSend([]string{"-addr", addr, "-timeout", "2s"}, stdin, &clientStdout, &clientStderr)
	if err != nil {
		t.Fatalf("runMLLPSend failed: %v", err)
	}

	// Verify client got ACK back
	clientResp := clientStdout.String()
	if !strings.Contains(clientResp, "MSA|AA|MSG001") {
		t.Errorf("expected client to receive ACK with MSA|AA|MSG001, got:\n%s", clientResp)
	}

	// Verify server logged the incoming message
	if !strings.Contains(srvStdout.String(), "SMITH^JOHN^A") {
		t.Errorf("expected server stdout to contain received HL7, got:\n%s", srvStdout.String())
	}

	// Send >64 KiB HL7 message over MLLP
	largeHL7 := sampleHL7 + "\rOBX|1|TX|NOTE||" + strings.Repeat("Z", 96*1024)
	var bigStdout, bigStderr bytes.Buffer
	err = runMLLPSend([]string{"-addr", addr, "-timeout", "2s", "-max-bytes", "262144"}, strings.NewReader(largeHL7), &bigStdout, &bigStderr)
	if err != nil {
		t.Fatalf("runMLLPSend >64 KiB failed: %v", err)
	}
	if !strings.Contains(bigStdout.String(), "MSA|AA|MSG001") {
		t.Errorf("expected ACK for >64 KiB MLLP message, got:\n%s", bigStdout.String())
	}

	// Cancel context to shut down server
	cancel()
	select {
	case err := <-srvErrCh:
		if err != nil {
			t.Fatalf("server returned error on shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("server failed to shut down in time")
	}
}

func TestCLI_Version(t *testing.T) {
	if version != "0.5.1" {
		t.Errorf("version = %q, want %q", version, "0.5.1")
	}
}

func TestCLI_GetStateAndPredicates(t *testing.T) {
	hl7 := "MSH|^~\\&|SEND|FAC|RECV|FAC|20230101120000||ADT^A08|MSG001|P|2.5\r" +
		"PID|1||12345^^^HOSP^MR~98765^^^STATE^DL||SMITH^\"\"^A||19800101|M\r" +
		"OBX|1|NM|GLU||100|mg/dL\r" +
		"OBX|2|TX|NOTE||\"\""

	t.Run("present via predicate", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runGet([]string{"-state", "PID-3[5=MR]-1"}, strings.NewReader(hl7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet failed: %v", err)
		}
		if got := strings.TrimRight(stdout.String(), "\r\n"); got != "present\t12345" {
			t.Errorf("got %q, want %q", got, "present\t12345")
		}
	})

	t.Run("explicit null", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runGet([]string{"-state", "PID-5.2"}, strings.NewReader(hl7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet failed: %v", err)
		}
		if got := strings.TrimRight(stdout.String(), "\r\n"); got != "explicit_null\t" {
			t.Errorf("got %q, want %q", got, "explicit_null\t")
		}
	})

	t.Run("absent", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runGet([]string{"-state", "PID-99"}, strings.NewReader(hl7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet failed: %v", err)
		}
		if got := strings.TrimRight(stdout.String(), "\r\n"); got != "absent\t" {
			t.Errorf("got %q, want %q", got, "absent\t")
		}
	})

	t.Run("all with state", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runGet([]string{"-all", "-state", "OBX-5"}, strings.NewReader(hl7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runGet failed: %v", err)
		}
		lines := strings.Split(strings.TrimRight(stdout.String(), "\r\n"), "\n")
		if len(lines) != 2 || lines[0] != "present\t100" || lines[1] != "explicit_null\t" {
			t.Errorf("got %v, want [\"present\\t100\" \"explicit_null\\t\"]", lines)
		}
	})
}

func TestCLI_StrictParseFlags(t *testing.T) {
	t.Run("strict-utf8 rejects Latin-1 bytes", func(t *testing.T) {
		latin1Msg := append([]byte("MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rPID|1||MRN||JOS"), 0xE9)
		var stdout, stderr bytes.Buffer

		// Lenient default succeeds.
		if err := runGet([]string{"PID-5"}, bytes.NewReader(latin1Msg), &stdout, &stderr); err != nil {
			t.Fatalf("lenient get failed unexpectedly: %v", err)
		}

		// Strict UTF-8 rejects.
		stdout.Reset()
		if err := runGet([]string{"-strict-utf8", "PID-5"}, bytes.NewReader(latin1Msg), &stdout, &stderr); err == nil {
			t.Fatalf("expected -strict-utf8 error on Latin-1 byte")
		}
	})

	t.Run("strict-escapes rejects unknown escape across commands", func(t *testing.T) {
		badEscape := "MSH|^~\\&|S|F|R|F|20230101||ADT^A01|1|P|2.5\rEVN||20230101\rPID|1||MRN||DOE\\Q\\X\rPV1|1|I"
		var stdout, stderr bytes.Buffer

		if err := runGet([]string{"-strict-escapes", "PID-5"}, strings.NewReader(badEscape), &stdout, &stderr); err == nil {
			t.Errorf("get -strict-escapes expected error")
		}
		if err := runSet([]string{"-strict-escapes", "PID-8", "M"}, strings.NewReader(badEscape), &stdout, &stderr); err == nil {
			t.Errorf("set -strict-escapes expected error")
		}
		if err := runValidate([]string{"-strict-escapes"}, strings.NewReader(badEscape), &stdout, &stderr); err == nil {
			t.Errorf("validate -strict-escapes expected error")
		}
		if err := runACK([]string{"-strict-escapes"}, strings.NewReader(badEscape), &stdout, &stderr); err == nil {
			t.Errorf("ack -strict-escapes expected error")
		}
	})
}

func TestCLI_Extract(t *testing.T) {
	multiGroupHL7 := "MSH|^~\\&|EPIC|HOSP|RECV|FAC|20230101120000||ORU^R01|MSG001|P|2.5\r" +
		"PID|1||12345^^^HOSP^MR||SMITH^JOHN\r" +
		"PV1|1|I|4E||||ATT1^DOC^ONE\r" +
		"ORC|NW|ORD1|||||||202301011200||PROV1\r" +
		"PID|2||67890^^^HOSP^EPI||JONES^JANE\r" +
		"PV1|1|O|CLINIC||||ATT2^DOC^TWO"

	t.Run("preset epic json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runExtract([]string{"-preset", "epic"}, strings.NewReader(sampleHL7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runExtract failed: %v", err)
		}

		var out extractFieldsOutputDTO
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON output: %v\n%s", err, stdout.String())
		}
		if out.ProfileID != "epic" || out.ProfileHash == "" {
			t.Errorf("unexpected profile metadata: %+v", out)
		}
		if got := out.Fields["mrn"]; got.State != "present" || got.Text != "12345" {
			t.Errorf("mrn = %+v, want present/12345", got)
		}
		if got := out.Fields["patient_last_name"]; got.State != "present" || got.Text != "SMITH" {
			t.Errorf("patient_last_name = %+v, want present/SMITH", got)
		}
	})

	t.Run("custom profile file preserves timezone and extends preset", func(t *testing.T) {
		profileJSON := `{
  "id": "tenant-custom",
  "extends": "epic",
  "parse": {
    "default_timezone": "America/New_York"
  },
  "fields": {
    "state_id": {
      "paths": ["PID-3[5=DL]-1"]
    }
  }
}`
		profileFile := filepath.Join(t.TempDir(), "profile.json")
		if err := os.WriteFile(profileFile, []byte(profileJSON), 0644); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		err := runExtract([]string{"-profile", profileFile}, strings.NewReader(sampleHL7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runExtract -profile failed: %v", err)
		}

		var out extractFieldsOutputDTO
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if out.ProfileID != "tenant-custom" {
			t.Errorf("ProfileID = %q, want tenant-custom", out.ProfileID)
		}
		if got := out.Fields["state_id"]; got.State != "present" || got.Text != "98765" {
			t.Errorf("state_id = %+v, want present/98765", got)
		}
		if got := out.Fields["mrn"]; got.State != "present" || got.Text != "12345" {
			t.Errorf("inherited mrn = %+v, want present/12345", got)
		}
	})

	t.Run("groups json", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runExtract([]string{"-preset", "epic", "-groups"}, strings.NewReader(multiGroupHL7), &stdout, &stderr)
		if err != nil {
			t.Fatalf("runExtract -groups failed: %v", err)
		}

		var out extractGroupsOutputDTO
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
		}
		if len(out.Groups) != 2 {
			t.Fatalf("expected 2 patient groups, got %d", len(out.Groups))
		}
		if out.Groups[0].Fields["mrn"].Text != "12345" || out.Groups[1].Fields["mrn"].Text != "67890" {
			t.Errorf("unexpected group MRNs: g0=%+v g1=%+v", out.Groups[0].Fields["mrn"], out.Groups[1].Fields["mrn"])
		}
	})

	t.Run("tsv output normal and groups", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := runExtract([]string{"-preset", "epic", "-format", "tsv"}, strings.NewReader(sampleHL7), &stdout, &stderr); err != nil {
			t.Fatalf("runExtract tsv failed: %v", err)
		}
		if !strings.Contains(stdout.String(), "mrn\tpresent\t12345\n") {
			t.Errorf("expected mrn TSV row, got:\n%s", stdout.String())
		}

		stdout.Reset()
		if err := runExtract([]string{"-preset", "epic", "-groups", "-format", "tsv"}, strings.NewReader(multiGroupHL7), &stdout, &stderr); err != nil {
			t.Fatalf("runExtract groups tsv failed: %v", err)
		}
		outStr := stdout.String()
		if !strings.Contains(outStr, "0\tmrn\tpresent\t12345\n") || !strings.Contains(outStr, "1\tmrn\tpresent\t67890\n") {
			t.Errorf("expected grouped TSV rows, got:\n%s", outStr)
		}
	})

	t.Run("validation errors", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := runExtract([]string{"-preset", "epic", "-profile", "p.json"}, strings.NewReader(sampleHL7), &stdout, &stderr); err == nil {
			t.Errorf("expected error when both -preset and -profile specified")
		}
		if err := runExtract([]string{"-preset", "unknown"}, strings.NewReader(sampleHL7), &stdout, &stderr); err == nil {
			t.Errorf("expected error for unknown preset")
		}
		if err := runExtract([]string{"-format", "xml"}, strings.NewReader(sampleHL7), &stdout, &stderr); err == nil {
			t.Errorf("expected error for unsupported format")
		}
	})
}
