package sqlserver

import (
	"errors"
	"regexp"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	// yearFirst is a date as a result shows one, or as a file writes it, and the rest of its text.
	yearFirst = regexp.MustCompile(`^\s*(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})(?:\s+(.*?))?\s*$`)
	wholeTime = regexp.MustCompile(`^\d{2}:\d{2}:\d{2}(\.\d{1,3})?$`)
	timeOnly  = regexp.MustCompile(`(?i)^\s*\d{1,2}(:\d|\s*[ap]m)`)
	aTime     = regexp.MustCompile(`(?i):|\d\s*[ap]m`)
	// written is text that is more than blanks, signs, and points. One with letters alone, SQL Server refuses itself.
	written = regexp.MustCompile(`[\d\pL]`)
	// grouped is money whose commas can only be between thousands: 1,234 may be one and a fraction.
	grouped = regexp.MustCompile(`^[^\d,]*\d{1,3}(,\d{3})+(\.\d*|,\d{3}\D*)$`)
	aUUID   = regexp.MustCompile(`^\{?[0-9A-Fa-f]{8}(-[0-9A-Fa-f]{4}){3}-[0-9A-Fa-f]{12}(.*)$`)
)

// sentTo is how text is sent for a column of type t, nil where as it is. SQL Server reads a blank, a lone sign, and a
// bit of 2 as some value of the type and says nothing.
func sentTo(t columnType) engine.SentText {
	switch t.name {
	case "tinyint", "smallint", "int", "bigint", "decimal", "numeric", "float", "real":
		return sentNumber
	case "money", "smallmoney":
		return sentMoney
	case "bit":
		return sentBit
	case sqlVariant:
		return sentVariant
	case "datetime", "smalldatetime":
		return func(text string) (string, error) {
			if err := dated(text); err != nil {
				return "", err
			}
			return neutral(text), nil
		}
	case "date", "datetime2":
		return func(text string) (string, error) { return text, dated(text) }
	case "datetimeoffset":
		return func(text string) (string, error) {
			if err := dated(text); err != nil {
				return "", err
			}
			if engine.ClockOf(text).Zone == "" {
				return "", engine.Unclear("it has no offset, as in 2026-07-04 12:00:00 -05:00, and SQL Server would take it for a time in UTC")
			}
			return text, nil
		}
	case "time":
		return func(text string) (string, error) {
			if !aTime.MatchString(text) {
				return "", errors.New("it has no time of day, and SQL Server would make it midnight")
			}
			return text, nil
		}
	case "uniqueidentifier":
		return func(text string) (string, error) {
			if m := aUUID.FindStringSubmatch(text); m != nil && strings.TrimSpace(strings.TrimPrefix(m[2], "}")) != "" {
				return "", errors.New("it is longer than a UUID, and SQL Server would cut it")
			}
			return text, nil
		}
	}
	if kept := t.kept(); kept != nil {
		return func(text string) (string, error) { return text, kept(text) }
	}
	return nil
}

func sentNumber(text string) (string, error) {
	if !written.MatchString(text) {
		return "", errors.New("it has no digit, and SQL Server may make it 0")
	}
	// SQL Server reads a number past any blanks, but not past 4,000 of them.
	return strings.Trim(text, " "), nil
}

func sentMoney(text string) (string, error) {
	if strings.Contains(text, ",") && !grouped.MatchString(text) {
		return "", errors.New("SQL Server takes no comma for a decimal point, and would leave it out")
	}
	return sentNumber(text)
}

func sentBit(text string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "0", "1", "true", "false":
		return text, nil
	}
	return "", errors.New("a bit is 0 or 1")
}

// dated refuses text with no date, which SQL Server reads as 1900-01-01.
func dated(text string) error {
	if !written.MatchString(text) || timeOnly.MatchString(text) {
		return errors.New("it has no date, and SQL Server would make it 1900-01-01")
	}
	return nil
}

// neutral is a year-first date and time in a form datetime reads alike in every language: a login whose language
// orders dates day first reads 2026-03-04 12:00:00 as 3 April. Any other text is the login's own to read.
func neutral(text string) string {
	m := yearFirst.FindStringSubmatch(text)
	if m == nil {
		return text
	}
	pad := func(s string) string { return strings.Repeat("0", 2-len(s)) + s }
	year, month, day, rest := m[1], pad(m[2]), pad(m[3]), m[4]
	switch {
	case wholeTime.MatchString(rest):
		return year + "-" + month + "-" + day + "T" + rest
	case rest == "":
		return year + month + day
	}
	return year + month + day + " " + rest
}
