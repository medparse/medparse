package medparse

import (
	"math"
	"strconv"
	"strings"
)

// StructuredNumeric represents an HL7v2 SN (Structured Numeric) value that preserves
// numeric comparators (<, >, <=, >=, =, <>) and interval/ratio separators.
type StructuredNumeric struct {
	Comparator string   `json:"comparator,omitempty"`
	Num1       *float64 `json:"num1,omitempty"`
	Num1Raw    string   `json:"num1_raw,omitempty"`
	Separator  string   `json:"separator,omitempty"`
	Num2       *float64 `json:"num2,omitempty"`
	Num2Raw    string   `json:"num2_raw,omitempty"`
	Raw        string   `json:"raw"`
}

// ParseStructuredNumericField parses an HL7v2 Field representing either a 4-component
// SN type (comparator^num1^separator^num2) or a single inline comparator/range/numeric value.
func ParseStructuredNumericField(f *Field) (StructuredNumeric, error) {
	if f == nil || f.State == StateAbsent || f.State == StateEmpty {
		return StructuredNumeric{}, &ParseError{
			Code:         ErrCodeInvalidNumeric,
			Msg:          "empty numeric field",
			SegmentIndex: -1,
		}
	}
	if f.State == StateExplicitNull || f.Value == `""` {
		return StructuredNumeric{}, &ParseError{
			Code:         ErrCodeExplicitNull,
			Msg:          "explicit null numeric field",
			SegmentIndex: -1,
		}
	}

	// Structured HL7 SN form: comparator^num1^separator^num2
	if len(f.Components) > 1 {
		comp0 := strings.TrimSpace(f.Components[0].Value)
		if comp0 == "" || isValidComparator(comp0) {
			sn := StructuredNumeric{
				Comparator: comp0,
				Raw:        f.Value,
			}
			if len(f.Components) >= 2 {
				n1Str := strings.TrimSpace(f.Components[1].Value)
				if n1Str != "" {
					n1, err := parseFiniteFloat(n1Str)
					if err != nil {
						return StructuredNumeric{}, err
					}
					sn.Num1 = &n1
					sn.Num1Raw = n1Str
				}
			}
			if len(f.Components) >= 3 {
				sn.Separator = strings.TrimSpace(f.Components[2].Value)
			}
			if len(f.Components) >= 4 {
				n2Str := strings.TrimSpace(f.Components[3].Value)
				if n2Str != "" {
					n2, err := parseFiniteFloat(n2Str)
					if err != nil {
						return StructuredNumeric{}, err
					}
					sn.Num2 = &n2
					sn.Num2Raw = n2Str
				}
			}
			if sn.Num1 == nil && sn.Num2 == nil {
				return StructuredNumeric{}, &ParseError{
					Code:         ErrCodeInvalidNumeric,
					Msg:          "structured numeric missing operand",
					SegmentIndex: -1,
				}
			}
			return sn, nil
		}
	}

	return ParseStructuredNumeric(f.Value)
}

// ParseStructuredNumeric parses an inline comparator/range/numeric string such as
// "<0.05", ">= 100", "<> 0", "10-20", or "42.5".
func ParseStructuredNumeric(raw string) (StructuredNumeric, error) {
	if raw == `""` {
		return StructuredNumeric{}, &ParseError{
			Code:         ErrCodeExplicitNull,
			Msg:          "explicit null numeric value",
			SegmentIndex: -1,
		}
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return StructuredNumeric{}, &ParseError{
			Code:         ErrCodeInvalidNumeric,
			Msg:          "empty numeric value",
			SegmentIndex: -1,
		}
	}

	comp := ""
	rest := trimmed
	for _, prefix := range []string{"<=", ">=", "<>", "<", ">", "="} {
		if strings.HasPrefix(rest, prefix) {
			comp = prefix
			rest = strings.TrimSpace(rest[len(prefix):])
			break
		}
	}
	if rest == "" {
		return StructuredNumeric{}, &ParseError{
			Code:         ErrCodeInvalidNumeric,
			Msg:          "numeric value missing operand",
			SegmentIndex: -1,
		}
	}

	// Single plain number (handles negative numbers too).
	if n1, err := parseFiniteFloat(rest); err == nil {
		return StructuredNumeric{
			Comparator: comp,
			Num1:       &n1,
			Num1Raw:    rest,
			Raw:        raw,
		}, nil
	}

	// Check inline two-operand forms like "10-20", "10 - 20", "1:128", "10/20", "10 +/- 2".
	if sep, lhs, rhs, ok := splitNumericBinary(rest); ok {
		n1, err1 := parseFiniteFloat(lhs)
		n2, err2 := parseFiniteFloat(rhs)
		if err1 == nil && err2 == nil {
			return StructuredNumeric{
				Comparator: comp,
				Num1:       &n1,
				Num1Raw:    lhs,
				Separator:  sep,
				Num2:       &n2,
				Num2Raw:    rhs,
				Raw:        raw,
			}, nil
		}
	}

	return StructuredNumeric{}, &ParseError{
		Code:         ErrCodeInvalidNumeric,
		Msg:          "invalid structured numeric format",
		SegmentIndex: -1,
	}
}

func isValidComparator(s string) bool {
	switch s {
	case "<", ">", "<=", ">=", "=", "<>":
		return true
	default:
		return false
	}
}

func parseFiniteFloat(s string) (float64, error) {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, &ParseError{
			Code:         ErrCodeInvalidNumeric,
			Msg:          "invalid numeric operand",
			SegmentIndex: -1,
		}
	}
	return v, nil
}

func splitNumericBinary(s string) (sep, lhs, rhs string, ok bool) {
	if idx := strings.Index(s, "+/-"); idx > 0 {
		return "+/-", strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+3:]), true
	}
	for _, candidate := range []byte{':', '/'} {
		if idx := strings.IndexByte(s, candidate); idx > 0 {
			return string(candidate), strings.TrimSpace(s[:idx]), strings.TrimSpace(s[idx+1:]), true
		}
	}
	// '-' separator: skip index 0 (unary minus) and scientific notation e-/E-.
	for i := 1; i < len(s); i++ {
		if (s[i] == '-' || s[i] == '+') && s[i-1] != 'e' && s[i-1] != 'E' {
			return string(s[i]), strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
		}
	}
	return "", "", "", false
}
