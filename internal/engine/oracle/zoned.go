package oracle

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// zonedForm reads what zonedText writes, whatever the session's own formats and time zone are.
	zonedForm = "'SYYYY-MM-DD HH24:MI:SS.FF TZR TZD'"
	// regionFormat reads and writes a zone by its name, and by its abbreviation too in the hour a clock goes through twice.
	regionFormat = "'SYYYY-MM-DD HH24:MI:SS.FF9 TZR TZD'"
)

var (
	zonedParts = regexp.MustCompile(`^\s*(-?\d{4})[-/.](\d{1,2})[-/.](\d{1,2})(?:(?:\s+|T)(\d{1,2}):(\d{2})(?::(\d{2})(?:\.(\d{1,9}))?)?)?\s*` +
		`(Z|[+-]\d{1,2}(?::?\d{2})?|[A-Za-z][\w/+-]*(?:\s+[A-Za-z]+|\s+[+-]\d+)?)?\s*$`)
	offsetParts = regexp.MustCompile(`^([+-])(\d{1,2}):?(\d{2})?$`)
	// twiceNumbered is a region's time in an hour it has twice, where its abbreviation is a number.
	twiceNumbered = regexp.MustCompile(` [A-Za-z][^ ]* [+-]\d+$`)
	zeros         = regexp.MustCompile(`(\.\d*?)0+( |$)`)
)

// zonedText is a date, a time, and a zone as zonedForm reads them: always with a fraction, without which Oracle takes
// the minus of an offset for the space before it, and reads 12:00:00 -05:00 as 12:00:00 +05:00. Text without a zone is
// in the zone given, and refused where that is empty.
func zonedText(text, zone string) (string, error) {
	m := zonedParts.FindStringSubmatch(text)
	if m == nil {
		return "", errors.New("it is not a date, a time, and a time zone, as in 2026-07-04 12:00:00.0 -05:00")
	}
	two := func(s string) string { return strings.Repeat("0", max(2-len(s), 0)) + s }
	if m[8] != "" {
		zone = m[8]
	}
	if zone == "" {
		return "", engine.Unclear("it has no time zone, as in 2026-07-04 12:00:00.0 -05:00")
	}
	if zone == "Z" {
		zone = utc
	} else if o := offsetParts.FindStringSubmatch(zone); o != nil {
		zone = o[1] + two(o[2]) + ":" + two(o[3])
	}
	fraction := m[7]
	if fraction == "" {
		fraction = "0"
	}
	return m[1] + "-" + two(m[2]) + "-" + two(m[3]) + " " + two(m[4]) + ":" + two(m[5]) + ":" + two(m[6]) + "." + fraction + " " + zone, nil
}

const utc = "+00:00"

// zoneOf is the zone text without one is in, for a column whose type has one: none for a type that keeps its zone, and
// UTC for one shown in it. ok is false for any other type.
func zoneOf(declared string) (zone string, ok bool) {
	switch {
	case strings.HasSuffix(declared, "WITH TIME ZONE"):
		return "", true
	case strings.HasSuffix(declared, "WITH LOCAL TIME ZONE"):
		return utc, true
	}
	return "", false
}

// local is an instant as a column WITH LOCAL TIME ZONE is compared with it by its index.
func local(instant string) string {
	return "CAST(" + instant + " AS TIMESTAMP(9) WITH LOCAL TIME ZONE)"
}

func zonedValue(param, zone string) string {
	value := "TO_TIMESTAMP_TZ(" + param + ", " + zonedForm + ")"
	if zone != "" {
		return local(value)
	}
	return value
}

// withZones is d for a relation some of whose columns have a time zone: their text is read alike in every session,
// and a day of a filter is UTC's. An XMLTYPE's is sent as keepBlanks has it.
func withZones(d engine.Dialect, columns []columnInfo) engine.Dialect {
	zones := map[string]string{}
	sent := map[string]engine.SentText{}
	for _, c := range columns {
		if zone, ok := zoneOf(c.declared); ok {
			zones[c.name] = zone
			sent[c.name] = func(text string) (string, error) { return zonedText(text, zone) }
		}
	}
	keepBlanks(columns, sent)
	d = d.WithSent(sent)
	if len(zones) == 0 {
		return d
	}
	d.Value = func(column, param string) string {
		if zone, ok := zones[column]; ok {
			return zonedValue(param, zone)
		}
		return param
	}
	d.OnDay = func(column, day string) string {
		zone, ok := zones[column]
		if !ok {
			return day
		}
		day = "FROM_TZ(CAST(" + day + " AS TIMESTAMP), 'UTC')"
		if zone != "" {
			return local(day)
		}
		return day
	}
	return d
}

// formatZoned writes t as zonedText reads it: a whole second with a fraction before a minus, so that Oracle's own
// reading of it in a query tab is right too, and a region's abbreviation in an hour that its clocks go through twice.
func formatZoned(t time.Time) string {
	text := t.Format("2006-01-02 15:04:05.999999999")
	// A zone go-ora names by its offset is one; a region keeps its name.
	if zone := t.Location().String(); zone != "" && zone[0] != '+' && zone[0] != '-' && (zone != "UTC" || t.Location() == regionUTC) {
		if twice(t) {
			zone += " " + t.Format("MST")
		}
		return text + " " + zone
	}
	offset := t.Format("-07:00")
	if offset[0] == '-' && t.Nanosecond() == 0 {
		text += ".0"
	}
	return text + " " + offset
}

// regionUTC is the zone of a time in the region UTC, which Oracle keeps apart from the offset +00:00: both are time.UTC as
// go-ora reads them.
var regionUTC = time.FixedZone("UTC", 0)

// inRegion is at, which go-ora read from sent, with the region UTC told.
func inRegion(at time.Time, sent []byte) time.Time {
	if len(sent) > 12 && sent[11]&0x80 != 0 && at.Location() == time.UTC {
		return at.In(regionUTC)
	}
	return at
}

// twice reports a time of day that t's zone has twice that day.
func twice(t time.Time) bool {
	_, offset := t.Zone()
	for _, near := range []time.Duration{-4 * time.Hour, 4 * time.Hour} {
		if _, other := t.Add(near).Zone(); other != offset {
			again := t.Add(time.Duration(offset-other) * time.Second)
			if _, there := again.Zone(); there == other {
				return true
			}
		}
	}
	return false
}

// byRegion is a column WITH TIME ZONE read and written with the zone each value has, a region by its name, where a
// compare with any other column reads its offset.
func byRegion(fraction int) *engine.DataColumn {
	read := func(expr string) string {
		return "LTRIM(TO_CHAR(" + expr + ", 'SYYYY-MM-DD HH24:MI:SS.FF9 TZR')) || CASE WHEN FROM_TZ(CAST(" + expr + " AS TIMESTAMP(9)), TO_CHAR(" + expr + ", 'TZR')) <> " + expr +
			" THEN TO_CHAR(" + expr + ", ' TZD') END"
	}
	return &engine.DataColumn{
		Type:  engine.DataType{Kind: engine.KindOwn, Own: "TIMESTAMP WITH TIME ZONE", Region: true, Fraction: fraction},
		Read:  read,
		Order: read,
		Write: func(param string) string { return "TO_TIMESTAMP_TZ(" + param + ", " + regionFormat + ")" },
		Show: func(value []byte) string {
			return strings.Replace(zeros.ReplaceAllString(string(value), "$1$2"), ". ", " ", 1)
		},
		Refuse: func(value []byte) error {
			if twiceNumbered.Match(value) {
				return errors.New("Oracle reads no time in an hour its zone has twice where the zone's abbreviation is a number")
			}
			return nil
		},
	}
}
