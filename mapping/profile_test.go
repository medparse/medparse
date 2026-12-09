package mapping

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	medparse "github.com/medparse/medparse"
)

func TestProfile_CompilePresetInheritanceAndHash(t *testing.T) {
	cfgA := ProfileConfig{
		ID:      "customer-a",
		Extends: "epic",
		Parse: medparse.ParseOptions{
			DefaultLocationName: "America/New_York",
			Escapes:             medparse.EscapeStrict,
		},
		Fields: map[string]FieldRule{
			"mrn": {
				Paths: []string{"PID-3[5=MR & 4=EPIC_FAC_A]-1", "PID-3[5=MR]-1"},
			},
			"ordering_provider_npi": {
				Paths: []string{"OBR-16.1", "ORC-12.1"},
				Regex: `^(\d{10})$`,
			},
		},
	}

	prof1, err := Compile(cfgA)
	if err != nil {
		t.Fatalf("Compile cfgA failed: %v", err)
	}

	// Recompiling from cloned config (even parsed from JSON) must yield identical deterministic Hash().
	jsonRaw := `{
		"id": "customer-a",
		"extends": "epic",
		"parse": {"default_timezone": "America/New_York", "escapes": "strict"},
		"fields": {
			"ordering_provider_npi": {"paths": ["OBR-16.1", "ORC-12.1"], "regex": "^(\\d{10})$"},
			"mrn": {"paths": ["PID-3[5=MR & 4=EPIC_FAC_A]-1", "PID-3[5=MR]-1"]}
		}
	}`
	parsedCfg, err := ParseProfileConfigJSON([]byte(jsonRaw))
	if err != nil {
		t.Fatal(err)
	}
	prof2, err := Compile(parsedCfg)
	if err != nil {
		t.Fatal(err)
	}
	if prof1.Hash() != prof2.Hash() {
		t.Fatalf("expected deterministic Hash across construction order: %s vs %s", prof1.Hash(), prof2.Hash())
	}

	rawHL7 := "MSH|^~\\&|EPIC|FAC_A|AZRA|GW|20230601100000||ORU^R01|MSG1|P|2.5.1\r" +
		"PID|1||OTHER^^^OTHER~MRN999^^^EPIC_FAC_A^MR||DOE^JANE||19850315|F\r" +
		"ORC|RE|ORD1||||||||||NOT_AN_NPI\r" +
		"OBR|1|ORD1||CBC|||||||1234|||||1234567890^SMITH^JANE"

	msg, err := prof1.ParseString(rawHL7)
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}

	mrn, err := prof1.Extract(msg, "mrn")
	if err != nil || mrn.Text != "MRN999" || mrn.MatchedPath != "PID-3[5=MR & 4=EPIC_FAC_A]-1" {
		t.Fatalf("unexpected mrn extract: %+v err=%v", mrn, err)
	}

	npi, err := prof1.Extract(msg, "ordering_provider_npi")
	if err != nil || npi.Text != "1234567890" {
		t.Fatalf("unexpected npi extract: %+v err=%v", npi, err)
	}

	// Verify inherited epic field is available too.
	last, err := prof1.Extract(msg, "patient_last_name")
	if err != nil || last.Text != "DOE" {
		t.Fatalf("unexpected inherited patient_last_name: %+v err=%v", last, err)
	}

	// Verify LoadProfileConfig from file.
	tmp := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(tmp, []byte(jsonRaw), 0644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadProfileConfig(tmp)
	if err != nil || loaded.ID != "customer-a" {
		t.Fatalf("LoadProfileConfig failed: %+v err=%v", loaded, err)
	}
}

func TestProfile_NullPoliciesAndRegexFallback(t *testing.T) {
	cfg := ProfileConfig{
		ID: "null-policy-test",
		Fields: map[string]FieldRule{
			"preserve_name": {
				Paths:      []string{"PID-5-1", "PID-5.2"},
				NullPolicy: NullPreserve,
			},
			"fallback_on_null": {
				Paths:      []string{"PID-5-1", "PID-5.2"},
				NullPolicy: NullTreatAsEmpty,
			},
			"reject_null": {
				Paths:      []string{"PID-5-1"},
				NullPolicy: NullReject,
			},
			"acct_digits": {
				Paths: []string{"PID-18-1"},
				Regex: `ACCT-(\d+)`,
			},
		},
	}

	prof, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}

	raw := "MSH|^~\\&|S|F|R|F|20230101||ADT^A08|1|P|2.5\rPID|1||MRN1||\"\"^JANE|||||||||||||ACCT-7788"
	msg, err := prof.ParseString(raw)
	if err != nil {
		t.Fatal(err)
	}

	// NullPreserve returns explicit null state with empty Text and stops fallback.
	pVal, err := prof.Extract(msg, "preserve_name")
	if err != nil || !pVal.IsExplicitNull() || pVal.Text != "" {
		t.Fatalf("expected StateExplicitNull preserve, got %+v err=%v", pVal, err)
	}

	// NullTreatAsEmpty falls through PID-5-1 ("") to PID-5.2 ("JANE").
	fVal, err := prof.Extract(msg, "fallback_on_null")
	if err != nil || !fVal.IsPresent() || fVal.Text != "JANE" {
		t.Fatalf("expected fallback JANE, got %+v err=%v", fVal, err)
	}

	// NullReject returns ErrCodeExplicitNull.
	if _, err := prof.Extract(msg, "reject_null"); !medparse.HasErrorCode(err, medparse.ErrCodeExplicitNull) {
		t.Fatalf("expected ErrCodeExplicitNull, got %v", err)
	}

	// Regex capture group extraction.
	acct, err := prof.Extract(msg, "acct_digits")
	if err != nil || acct.Text != "7788" {
		t.Fatalf("expected captured digits 7788, got %+v err=%v", acct, err)
	}
}

func TestProfile_GroupScopedAndValidationErrors(t *testing.T) {
	prof, err := Compile(ProfileConfig{
		ID:      "scoped",
		Extends: "hl7_default",
	})
	if err != nil {
		t.Fatal(err)
	}

	raw := "MSH|^~\\&|LAB|H|R|F|20230101||ORU^R01|1|P|2.5\r" +
		"PID|1||MRN_ONE^^^MR||FIRST^PAT\r" +
		"OBR|1||ORD1\r" +
		"OBX|1|NM|GLU||100\r" +
		"PID|2||MRN_TWO^^^MR||SECOND^PAT\r" +
		"OBR|2||ORD2\r" +
		"OBX|1|NM|GLU||200"

	msg, err := prof.ParseString(raw)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := msg.PatientGroups()
	if err != nil || len(groups) != 2 {
		t.Fatalf("PatientGroups unexpected: %d, err=%v", len(groups), err)
	}

	all0, err := prof.ExtractAllFromGroup(groups[0].Group)
	if err != nil || all0["mrn"].Text != "MRN_ONE" || all0["patient_last_name"].Text != "FIRST" {
		t.Fatalf("group 0 extract unexpected: %+v err=%v", all0, err)
	}
	all1, err := prof.ExtractAllFromGroup(groups[1].Group)
	if err != nil || all1["mrn"].Text != "MRN_TWO" || all1["patient_last_name"].Text != "SECOND" {
		t.Fatalf("group 1 extract unexpected: %+v err=%v", all1, err)
	}

	// Compile-time validation rejects bad timezone, cycle, bad path, bad regex, bad null_policy.
	badConfigs := []struct {
		name string
		cfg  ProfileConfig
	}{
		{"bad_tz", ProfileConfig{Parse: medparse.ParseOptions{DefaultLocationName: "Mars/Olympus"}}},
		{"unknown_parent", ProfileConfig{Extends: "does_not_exist"}},
		{"bad_path", ProfileConfig{Fields: map[string]FieldRule{"x": {Paths: []string{"PID["}}}}},
		{"bad_regex", ProfileConfig{Fields: map[string]FieldRule{"x": {Paths: []string{"PID-5"}, Regex: "["}}}},
		{"long_regex", ProfileConfig{Fields: map[string]FieldRule{"x": {Paths: []string{"PID-5"}, Regex: strings.Repeat("a", 1025)}}}},
		{"bad_null_policy", ProfileConfig{Fields: map[string]FieldRule{"x": {Paths: []string{"PID-5"}, NullPolicy: "bogus"}}}},
	}
	for _, bc := range badConfigs {
		if _, err := Compile(bc.cfg); !medparse.HasErrorCode(err, medparse.ErrCodeConfig) && !medparse.HasErrorCode(err, medparse.ErrCodeInvalidPath) {
			t.Errorf("%s: expected config/path error, got %v", bc.name, err)
		}
	}

	// Cycle detection in custom preset map.
	cyclicPresets := map[string]ProfileConfig{
		"a": {ID: "a", Extends: "b"},
		"b": {ID: "b", Extends: "a"},
	}
	if _, err := Compile(ProfileConfig{Extends: "a"}, cyclicPresets); !medparse.HasErrorCode(err, medparse.ErrCodeConfig) {
		t.Fatalf("expected cycle error, got %v", err)
	}

	// Concurrent multi-tenant Extract under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				m, err := prof.ParseString(raw)
				if err != nil {
					t.Errorf("concurrent ParseString: %v", err)
					return
				}
				if _, err := prof.ExtractAll(m); err != nil {
					t.Errorf("concurrent ExtractAll: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
}
