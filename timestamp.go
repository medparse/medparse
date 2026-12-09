package medparse

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TimestampPrecision defines the precision of an HL7v2 DTM/TS timestamp.
type TimestampPrecision int

const (
	// PrecisionDay formats as YYYYMMDD.
	PrecisionDay TimestampPrecision = iota
	// PrecisionMinute formats as YYYYMMDDHHMM.
	PrecisionMinute
	// PrecisionSecond formats as YYYYMMDDHHMMSS (standard default).
	PrecisionSecond
	// PrecisionMilli formats as YYYYMMDDHHMMSS.sss.
	PrecisionMilli
	// PrecisionMicro formats as YYYYMMDDHHMMSS.ssssss.
	PrecisionMicro
	// PrecisionYear formats as YYYY.
	PrecisionYear
	// PrecisionMonth formats as YYYYMM.
	PrecisionMonth
	// PrecisionHour formats as YYYYMMDDHH.
	PrecisionHour
)

// HasTime reports whether this precision includes a time-of-day component (hour or finer).
func (p TimestampPrecision) HasTime() bool {
	switch p {
	case PrecisionHour, PrecisionMinute, PrecisionSecond, PrecisionMilli, PrecisionMicro:
		return true
	default:
		return false
	}
}

// String returns a human-readable precision name.
func (p TimestampPrecision) String() string {
	switch p {
	case PrecisionYear:
		return "year"
	case PrecisionMonth:
		return "month"
	case PrecisionDay:
		return "day"
	case PrecisionHour:
		return "hour"
	case PrecisionMinute:
		return "minute"
	case PrecisionSecond:
		return "second"
	case PrecisionMilli:
		return "milli"
	case PrecisionMicro:
		return "micro"
	default:
		return "unknown"
	}
}

// Timestamp represents a clock-pure HL7v2 timestamp that preserves all 7 levels of
// HL7v2 DTM precision, explicit wire offsets, or facility default locations without
// inventing a midnight time-of-day on date-only inputs.
type Timestamp struct {
	Raw           string
	Precision     TimestampPrecision
	Year          int
	Month         int // 1..12 when set, 0 when PrecisionYear
	Day           int // 1..31 when set, 0 when PrecisionYear/PrecisionMonth
	Hour          int // 0..23 when HasTime
	Minute        int // 0..59 when PrecisionMinute+
	Second        int // 0..59 when PrecisionSecond+
	Nanosecond    int
	FracDigits    int
	HasOffset     bool
	OffsetMinutes int
	Location      *time.Location
}

// HasDate reports whether Year, Month, and Day are all present on the timestamp.
func (ts Timestamp) HasDate() bool {
	return ts.Day > 0 && ts.Month > 0
}

// HasTime reports whether the wire timestamp specified a time-of-day component.
// Date-only values (YYYY, YYYYMM, YYYYMMDD) return false so midnight is never fabricated.
func (ts Timestamp) HasTime() bool {
	return ts.Precision.HasTime()
}

// HasTimezone reports whether either an explicit wire offset or a facility Location is present.
func (ts Timestamp) HasTimezone() bool {
	return ts.HasOffset || ts.Location != nil
}

// Date returns the calendar date if precision is at least PrecisionDay.
func (ts Timestamp) Date() (year int, month time.Month, day int, ok bool) {
	if !ts.HasDate() {
		return 0, 0, 0, false
	}
	return ts.Year, time.Month(ts.Month), ts.Day, true
}

// Time converts the Timestamp into a time.Time when HasTime is true.
// For date-only timestamps (YYYY, YYYYMM, YYYYMMDD), Time returns (zero, false)
// rather than inventing midnight.
func (ts Timestamp) Time() (time.Time, bool) {
	if !ts.HasTime() {
		return time.Time{}, false
	}
	return time.Date(
		ts.Year,
		time.Month(ts.Month),
		ts.Day,
		ts.Hour,
		ts.Minute,
		ts.Second,
		ts.Nanosecond,
		ts.resolvedLocation(nil),
	), true
}

// StartOfDay converts any date-precision (or finer) timestamp into midnight in loc
// (falling back to the timestamp's explicit offset, configured facility Location, or UTC).
// Returns false for YYYY and YYYYMM precisions where no calendar day exists.
func (ts Timestamp) StartOfDay(loc *time.Location) (time.Time, bool) {
	if !ts.HasDate() {
		return time.Time{}, false
	}
	return time.Date(ts.Year, time.Month(ts.Month), ts.Day, 0, 0, 0, 0, ts.resolvedLocation(loc)), true
}

func (ts Timestamp) resolvedLocation(override *time.Location) *time.Location {
	if ts.HasOffset {
		return time.FixedZone("", ts.OffsetMinutes*60)
	}
	if override != nil {
		return override
	}
	if ts.Location != nil {
		return ts.Location
	}
	return time.UTC
}

// String formats the Timestamp back into HL7v2 representation at its exact precision
// and wire offset.
func (ts Timestamp) String() string {
	var b strings.Builder
	switch ts.Precision {
	case PrecisionYear:
		fmt.Fprintf(&b, "%04d", ts.Year)
	case PrecisionMonth:
		fmt.Fprintf(&b, "%04d%02d", ts.Year, ts.Month)
	case PrecisionDay:
		fmt.Fprintf(&b, "%04d%02d%02d", ts.Year, ts.Month, ts.Day)
	case PrecisionHour:
		fmt.Fprintf(&b, "%04d%02d%02d%02d", ts.Year, ts.Month, ts.Day, ts.Hour)
	case PrecisionMinute:
		fmt.Fprintf(&b, "%04d%02d%02d%02d%02d", ts.Year, ts.Month, ts.Day, ts.Hour, ts.Minute)
	case PrecisionSecond:
		fmt.Fprintf(&b, "%04d%02d%02d%02d%02d%02d", ts.Year, ts.Month, ts.Day, ts.Hour, ts.Minute, ts.Second)
	case PrecisionMilli, PrecisionMicro:
		fmt.Fprintf(&b, "%04d%02d%02d%02d%02d%02d", ts.Year, ts.Month, ts.Day, ts.Hour, ts.Minute, ts.Second)
		if ts.FracDigits > 0 {
			frac := fmt.Sprintf("%09d", ts.Nanosecond)
			digits := ts.FracDigits
			if digits > 9 {
				digits = 9
			}
			b.WriteByte('.')
			b.WriteString(frac[:digits])
		}
	}
	if ts.HasOffset {
		sign := '+'
		off := ts.OffsetMinutes
		if off < 0 {
			sign = '-'
			off = -off
		}
		fmt.Fprintf(&b, "%c%02d%02d", sign, off/60, off%60)
	}
	return b.String()
}

// ParseHL7Timestamp parses an HL7v2 DTM/TS string into a precision-preserving Timestamp
// using defaultLoc when the wire timestamp omits an explicit timezone offset.
// It performs zero wall-clock reads and validates calendar fields strictly without rollover.
func ParseHL7Timestamp(raw string, defaultLoc *time.Location) (Timestamp, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 4 {
		return Timestamp{}, &ParseError{
			Code:         ErrCodeInvalidTimestamp,
			Msg:          "timestamp too short",
			SegmentIndex: -1,
		}
	}

	dtStr, offsetMin, hasOffset, err := splitTimezoneStrict(trimmed)
	if err != nil {
		return Timestamp{}, err
	}

	ts, err := parseTimestampStruct(dtStr)
	if err != nil {
		return Timestamp{}, err
	}

	ts.Raw = trimmed
	ts.HasOffset = hasOffset
	ts.OffsetMinutes = offsetMin
	ts.Location = defaultLoc
	return ts, nil
}

// ParseTimestamp parses an HL7v2 timestamp string into a time.Time.
//
// Handles full and partial timestamps:
//   - "20230101" → 2023-01-01 00:00:00
//   - "20230101120000" → 2023-01-01 12:00:00
//   - "20230101120000.123" → 2023-01-01 12:00:00.123
//   - "20230101120000-0500" → 2023-01-01 12:00:00 -0500
func ParseTimestamp(raw string) (time.Time, error) {
	ts, err := ParseHL7Timestamp(raw, nil)
	if err != nil {
		return time.Time{}, err
	}
	m := ts.Month
	if m == 0 {
		m = 1
	}
	d := ts.Day
	if d == 0 {
		d = 1
	}
	return time.Date(
		ts.Year,
		time.Month(m),
		d,
		ts.Hour,
		ts.Minute,
		ts.Second,
		ts.Nanosecond,
		ts.resolvedLocation(time.UTC),
	), nil
}

// ParseDate parses an HL7v2 timestamp into just a date (time component is zeroed).
func ParseDate(raw string) (time.Time, error) {
	ts, err := ParseHL7Timestamp(raw, nil)
	if err != nil {
		return time.Time{}, err
	}
	if !ts.HasDate() {
		return time.Time{}, &ParseError{
			Code:         ErrCodeInvalidTimestamp,
			Msg:          "timestamp too short for calendar date",
			SegmentIndex: -1,
		}
	}
	return time.Date(ts.Year, time.Month(ts.Month), ts.Day, 0, 0, 0, 0, time.UTC), nil
}

func splitTimezoneStrict(raw string) (dt string, offsetMin int, hasOffset bool, err error) {
	// Look for explicit + or - timezone indicator in the string.
	idx := strings.IndexAny(raw, "+-")
	if idx < 0 {
		return raw, 0, false, nil
	}
	tzPart := raw[idx:]
	if len(tzPart) != 5 {
		return "", 0, false, &ParseError{
			Code:         ErrCodeInvalidTimestamp,
			Msg:          "invalid timestamp timezone offset format",
			SegmentIndex: -1,
		}
	}
	hours, okH := parseExactDigits(tzPart[1:3])
	mins, okM := parseExactDigits(tzPart[3:5])
	if !okH || !okM || hours > 14 || mins > 59 || (hours == 14 && mins > 0) {
		return "", 0, false, &ParseError{
			Code:         ErrCodeInvalidTimestamp,
			Msg:          "timestamp timezone offset out of range",
			SegmentIndex: -1,
		}
	}
	sign := 1
	if tzPart[0] == '-' {
		sign = -1
	}
	return raw[:idx], sign * (hours*60 + mins), true, nil
}

// splitTimezone is kept for backward compatibility with internal tests.
func splitTimezone(raw string) (string, *int) {
	dt, off, has, err := splitTimezoneStrict(raw)
	if err != nil || !has {
		return raw, nil
	}
	return dt, &off
}

func parseTimestampStruct(s string) (Timestamp, error) {
	if len(s) < 4 {
		return Timestamp{}, &ParseError{
			Code:         ErrCodeInvalidTimestamp,
			Msg:          "timestamp too short",
			SegmentIndex: -1,
		}
	}

	base := s
	fracStr := ""
	hasDot := false
	if dotIdx := strings.IndexByte(s, '.'); dotIdx >= 0 {
		base = s[:dotIdx]
		fracStr = s[dotIdx+1:]
		hasDot = true
		if len(base) != 14 {
			return Timestamp{}, &ParseError{
				Code:         ErrCodeInvalidTimestamp,
				Msg:          "fractional seconds require full YYYYMMDDHHMMSS prefix",
				SegmentIndex: -1,
			}
		}
		if len(fracStr) == 0 || len(fracStr) > 9 {
			return Timestamp{}, &ParseError{
				Code:         ErrCodeInvalidTimestamp,
				Msg:          "invalid fractional second digit count",
				SegmentIndex: -1,
			}
		}
	}

	var ts Timestamp
	switch len(base) {
	case 4:
		ts.Precision = PrecisionYear
	case 6:
		ts.Precision = PrecisionMonth
	case 8:
		ts.Precision = PrecisionDay
	case 10:
		ts.Precision = PrecisionHour
	case 12:
		ts.Precision = PrecisionMinute
	case 14:
		if hasDot {
			if len(fracStr) <= 3 {
				ts.Precision = PrecisionMilli
			} else {
				ts.Precision = PrecisionMicro
			}
		} else {
			ts.Precision = PrecisionSecond
		}
	default:
		return Timestamp{}, &ParseError{
			Code:         ErrCodeInvalidTimestamp,
			Msg:          fmt.Sprintf("unsupported timestamp digit length %d", len(base)),
			SegmentIndex: -1,
		}
	}

	var ok bool
	if ts.Year, ok = parseExactDigits(base[0:4]); !ok || ts.Year < 1 {
		return Timestamp{}, invalidTimestampErr("invalid year")
	}
	if len(base) >= 6 {
		if ts.Month, ok = parseExactDigits(base[4:6]); !ok || ts.Month < 1 || ts.Month > 12 {
			return Timestamp{}, invalidTimestampErr("invalid month")
		}
	}
	if len(base) >= 8 {
		if ts.Day, ok = parseExactDigits(base[6:8]); !ok || ts.Day < 1 || ts.Day > 31 {
			return Timestamp{}, invalidTimestampErr("invalid day")
		}
		// Reject calendar rollover such as 20230229 or 20230431.
		check := time.Date(ts.Year, time.Month(ts.Month), ts.Day, 0, 0, 0, 0, time.UTC)
		if check.Year() != ts.Year || int(check.Month()) != ts.Month || check.Day() != ts.Day {
			return Timestamp{}, invalidTimestampErr("calendar date out of range")
		}
	}
	if len(base) >= 10 {
		if ts.Hour, ok = parseExactDigits(base[8:10]); !ok || ts.Hour < 0 || ts.Hour > 23 {
			return Timestamp{}, invalidTimestampErr("invalid hour")
		}
	}
	if len(base) >= 12 {
		if ts.Minute, ok = parseExactDigits(base[10:12]); !ok || ts.Minute < 0 || ts.Minute > 59 {
			return Timestamp{}, invalidTimestampErr("invalid minute")
		}
	}
	if len(base) >= 14 {
		if ts.Second, ok = parseExactDigits(base[12:14]); !ok || ts.Second < 0 || ts.Second > 59 {
			return Timestamp{}, invalidTimestampErr("invalid second")
		}
	}

	if hasDot {
		digits := len(fracStr)
		ts.FracDigits = digits
		padded := fracStr
		for len(padded) < 9 {
			padded += "0"
		}
		ns, okFrac := parseExactDigits(padded[:9])
		if !okFrac {
			return Timestamp{}, invalidTimestampErr("invalid fractional seconds")
		}
		ts.Nanosecond = ns
	}

	return ts, nil
}

func parseExactDigits(s string) (int, bool) {
	if len(s) == 0 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func invalidTimestampErr(msg string) error {
	return &ParseError{
		Code:         ErrCodeInvalidTimestamp,
		Msg:          msg,
		SegmentIndex: -1,
	}
}

// FormatTimestamp formats a time.Time into an HL7v2 timestamp string.
// If precision is omitted, PrecisionSecond (YYYYMMDDHHMMSS) is used.
func FormatTimestamp(t time.Time, prec ...TimestampPrecision) string {
	p := PrecisionSecond
	if len(prec) > 0 {
		p = prec[0]
	}
	switch p {
	case PrecisionYear:
		return t.Format("2006")
	case PrecisionMonth:
		return t.Format("200601")
	case PrecisionDay:
		return t.Format("20060102")
	case PrecisionHour:
		return t.Format("2006010215")
	case PrecisionMinute:
		return t.Format("200601021504")
	case PrecisionMilli:
		return t.Format("20060102150405.000")
	case PrecisionMicro:
		return t.Format("20060102150405.000000")
	default:
		return t.Format("20060102150405")
	}
}

// FormatTimestampWithTZ formats a time.Time into an HL7v2 timestamp string with timezone offset (±HHMM).
func FormatTimestampWithTZ(t time.Time, prec ...TimestampPrecision) string {
	return FormatTimestamp(t, prec...) + t.Format("-0700")
}

// FormatDate formats a time.Time as an HL7v2 date (YYYYMMDD).
func FormatDate(t time.Time) string {
	return t.Format("20060102")
}
