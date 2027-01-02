package sqlite

import (
	"encoding/hex"
	"strconv"
	"strings"
	"unicode/utf8"
)

// A column of any type holds numbers, text, and bytes beside each other, and what a result shows of a value is all that
// an edit, an import, or a filter has of it.

// shownBytes are bytes by what a result shows of them in any column: \x and their hex, in lower case.
func shownBytes(value string) ([]byte, bool) {
	digits, ok := strings.CutPrefix(value, `\x`)
	if !ok || strings.ToLower(digits) != digits {
		return nil, false
	}
	raw, err := hex.DecodeString(digits)
	return raw, err == nil
}

// shownArg is the value shown as value in a column declared without a type, for a parameter: what SQLite prints for a
// number is one.
func shownArg(value string) any {
	switch shownNumber(value) {
	case "integer":
		n, _ := strconv.ParseInt(value, 10, 64)
		return n
	case "real":
		f, _ := strconv.ParseFloat(value, 64)
		return f
	}
	if raw, ok := shownBytes(value); ok {
		return raw
	}
	return value
}

// shownText renders a value of any class as the text a result shows, before being what stands before a BLOB's hex.
func shownText(expr, before string) string {
	return "CASE typeof(" + expr + ") WHEN 'blob' THEN " + before + "lower(hex(" + expr + ")) ELSE CAST(" + expr + " AS TEXT) END"
}

// shownNumber is the class of the number a result shows as value: integer, real, or none. It is none for an infinity,
// whose text is a word too.
func shownNumber(value string) string {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil && strconv.FormatInt(n, 10) == value {
		return "integer"
	}
	if !strings.Contains(value, ".") || strings.Trim(value, "0123456789.e+-") != "" {
		return ""
	}
	if f, err := strconv.ParseFloat(value, 64); err != nil || own.text("SELECT ?", f) != value {
		return ""
	}
	return "real"
}

// infinities are numbers past the largest, by what SQLite prints for an infinity, which it reads as text.
var infinities = map[string]string{"Inf": "9e999", "-Inf": "-9e999"}

// infinity is the SentText of a column that makes numbers of text.
func infinity(value string) (string, error) {
	if number, ok := infinities[value]; ok {
		return number, nil
	}
	return value, nil
}

// notText are the values shown as value that are not that text: bytes, and text that is not UTF-8.
func notText(value string) []string {
	raw, ok := shownBytes(value)
	if !ok {
		return nil
	}
	blob := storedLiteral(raw)
	if utf8.Valid(raw) {
		return []string{blob}
	}
	return []string{blob, "CAST(" + blob + " AS TEXT)"}
}

// among renders column equal to one of terms, which an index finds: nothing for one alone, which = compares.
func among(column string, terms ...string) string {
	if len(terms) == 1 {
		return ""
	}
	return column + " IN (" + strings.Join(terms, ", ") + ")"
}

// equalText compares a column whose type keeps text as text.
func equalText(column, param, value string) string {
	return among(column, append([]string{param}, notText(value)...)...)
}

// equalNumber compares a column whose type makes numbers of text: an infinity's parameter is the number (infinity), and
// its word is text there.
func equalNumber(column, param, value string) string {
	for word, number := range infinities {
		if value == word || value == number {
			return among(column, param, text(word))
		}
	}
	return equalText(column, param, value)
}

// equalUntyped compares a column declared without a type, which converts nothing.
func equalUntyped(column, param, value string) string { return equalStored(column, value, param) }

// equalBytes compares a column declared BLOB, which converts nothing either. Its parameter is the bytes of value's hex,
// or NULL.
func equalBytes(column, param, value string) string {
	return equalStored(column, value, param, text(value))
}

func equalStored(column, value string, terms ...string) string {
	if number, ok := infinities[value]; ok {
		return among(column, append(terms, number)...)
	}
	class := shownNumber(value)
	if class == "" {
		return among(column, append(terms, notText(value)...)...)
	}
	// 2 and 2.0 are equal, and shown apart.
	other := map[string]string{"integer": "real", "real": "integer"}[class]
	return among(column, append(terms, value)...) + " AND typeof(" + column + ") <> '" + other + "'"
}

// writeShown renders a parameter that holds value, for a column of any type but BLOB: bytes are written as bytes.
func writeShown(param, value string) string {
	if _, ok := shownBytes(value); ok {
		return hexBytes.Decode(param)
	}
	return param
}

// literalShown is bytes as a statement shows them, and nothing for what is shown as it is bound.
func literalShown(value string) string {
	if raw, ok := shownBytes(value); ok {
		return storedLiteral(raw)
	}
	return ""
}

// writeUntyped is writeShown for a column that converts nothing: what SQLite prints for a number is written as one.
func writeUntyped(param, value string) string {
	if class := shownNumber(value); class != "" {
		return "CAST(" + param + " AS " + class + ")"
	}
	return writeShown(param, value)
}

func literalUntyped(value string) string {
	if shownNumber(value) != "" {
		return value
	}
	return literalShown(value)
}
