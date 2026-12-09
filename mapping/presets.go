package mapping

import medparse "github.com/medparse/medparse"

// DefaultPresets returns defensive copies of built-in HL7v2 EHR mapping presets:
// "hl7_default", "epic", "cerner", and "meditech".
func DefaultPresets() map[string]ProfileConfig {
	baseFields := map[string]FieldRule{
		"mrn": {
			Paths: []string{"PID-3[5=MR]-1", "PID-3(0)-1", "PID-3-1", "PID-2-1"},
		},
		"patient_last_name": {
			Paths: []string{"PID-5-1", "PID-5.1"},
		},
		"patient_first_name": {
			Paths: []string{"PID-5-2", "PID-5.2"},
		},
		"patient_dob": {
			Paths: []string{"PID-7-1", "PID-7"},
		},
		"patient_sex": {
			Paths: []string{"PID-8-1", "PID-8"},
		},
		"visit_number": {
			Paths: []string{"PV1-19-1", "PID-18-1"},
		},
		"attending_provider_id": {
			Paths: []string{"PV1-7-1", "PV1-7.1"},
		},
		"ordering_provider_id": {
			Paths: []string{"OBR-16-1", "ORC-12-1"},
		},
		"admitting_dx": {
			Paths: []string{"DG1[6=A]-3.1", "DG1(0)-3.1"},
		},
		"message_datetime": {
			Paths: []string{"MSH-7-1", "MSH-7"},
		},
	}

	cloneFields := func(extra map[string]FieldRule) map[string]FieldRule {
		out := make(map[string]FieldRule, len(baseFields)+len(extra))
		for k, v := range baseFields {
			cp := v
			cp.Paths = append([]string(nil), v.Paths...)
			out[k] = cp
		}
		for k, v := range extra {
			cp := v
			cp.Paths = append([]string(nil), v.Paths...)
			out[k] = cp
		}
		return out
	}

	return map[string]ProfileConfig{
		"hl7_default": {
			ID:     "hl7_default",
			Parse:  medparse.DefaultParseOptions(),
			Fields: cloneFields(nil),
		},
		"epic": {
			ID:     "epic",
			Parse:  medparse.DefaultParseOptions(),
			Fields: cloneFields(map[string]FieldRule{
				"mrn": {
					Paths: []string{"PID-3[5=MR]-1", "PID-3[5=EPI]-1", "PID-3(0)-1"},
				},
				"ordering_provider_id": {
					Paths: []string{"ORC-12.1", "OBR-16.1"},
				},
			}),
		},
		"cerner": {
			ID:     "cerner",
			Parse:  medparse.DefaultParseOptions(),
			Fields: cloneFields(map[string]FieldRule{
				"mrn": {
					Paths: []string{"PID-3[5=MR]-1", "PID-3[5=CMRN]-1", "PID-3(0)-1"},
				},
				"visit_number": {
					Paths: []string{"PID-18-1", "PV1-19-1"},
				},
			}),
		},
		"meditech": {
			ID:     "meditech",
			Parse:  medparse.DefaultParseOptions(),
			Fields: cloneFields(map[string]FieldRule{
				"mrn": {
					Paths: []string{"PID-3[5=MR]-1", "PID-2-1", "PID-3(0)-1"},
				},
			}),
		},
	}
}
