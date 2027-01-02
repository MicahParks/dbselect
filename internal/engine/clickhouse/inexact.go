package clickhouse

import (
	"database/sql"
	"reflect"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2/lib/chcol"
	chcolumn "github.com/ClickHouse/clickhouse-go/v2/lib/column"
)

// wholeFloats and laterTime are texts that ClickHouse reads back as another value. Each is a string to all that scans one,
// and its type says why to inexact.
type (
	wholeFloats string
	laterTime   string
)

// inexact is why a text that rows hands over is stored as another value where it is written back.
func inexact(v any, _ *sql.ColumnType) string {
	switch v.(type) {
	case wholeFloats:
		return "the JSON's floats without a fraction become whole numbers, or text past 64 bits"
	case laterTime:
		return "its time comes twice as the clocks go back, and the first is stored"
	}
	return ""
}

// told is a value's text, of a type of its own where the text reads back as another value.
func told(text string, v any, typeName string) any {
	// A column of plain values is told apart by its type alone.
	json := strings.Contains(typeName, "JSON")
	switch {
	case json && hasWhole(v):
		return wholeFloats(text)
	case (json || strings.Contains(typeName, "DateTime") || strings.Contains(typeName, "Dynamic")) && hasLater(v, typeName):
		return laterTime(text)
	}
	return text
}

// hasWhole reports a JSON with a float at a path of no declared type whose text has no fraction. A list with a fraction
// in it is read as floats whole.
func hasWhole(v any) bool {
	v, ok := deref(v)
	if !ok {
		return false
	}
	switch v := v.(type) {
	case *chcol.JSON:
		for _, at := range v.ValuesByPath() {
			if variant, ok := at.(chcol.Variant); ok && (fractionless(variant.Any()) || hasWhole(variant.Any())) || !ok && hasWhole(at) {
				return true
			}
		}
		return false
	case chcol.JSON:
		return hasWhole(&v)
	case string, []byte, []float32, []float64, time.Time:
		return false
	}
	return within(v, "", func(v any, _ string) bool { return hasWhole(v) })
}

// fractionless reports a float, or a list of them alone, whose text reads as whole numbers.
func fractionless(v any) bool {
	v, ok := deref(v)
	if !ok {
		return false
	}
	switch v := v.(type) {
	case float64:
		return !strings.ContainsAny(float(v, 64), ".ein")
	case float32:
		return !strings.ContainsAny(float(float64(v), 32), ".ein")
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice {
		return false
	}
	found := false
	for i := range rv.Len() {
		item, ok := deref(rv.Index(i).Interface())
		if !ok {
			continue
		}
		if !fractionless(item) {
			return false
		}
		found = true
	}
	return found
}

// hasLater reports a time within a value that is the second of its zone's day to read as it does.
func hasLater(v any, typeName string) bool {
	v, ok := deref(v)
	if !ok {
		return false
	}
	switch v := v.(type) {
	case time.Time:
		f := family(typeName)
		if f == "DateTime64" {
			v = unwrapped(v, precision(typeName))
		}
		return (f == "DateTime" || f == "DateTime64") && later(v)
	case string, []byte:
		return false
	}
	return within(v, typeName, hasLater)
}

// later reports a time that reads as one before it in its zone does.
func later(t time.Time) bool {
	if t.Location() == time.UTC {
		return false
	}
	_, offset := t.Zone()
	_, before := t.Add(-4 * time.Hour).Zone()
	if before <= offset {
		return false
	}
	_, there := t.Add(time.Duration(offset-before) * time.Second).Zone()
	return there == before
}

// within reports a value inside another, one level in, that is as is has it.
func within(v any, typeName string, is func(v any, typeName string) bool) bool {
	params := args(typeName)
	param := func(i int) string {
		if i >= len(params) {
			return ""
		}
		_, t := tupleField(params[i])
		return t
	}
	switch v := v.(type) {
	case chcol.Variant:
		return is(v.Any(), v.Type())
	case *chcol.JSON:
		for _, at := range v.ValuesByPath() {
			if is(at, "") {
				return true
			}
		}
		return false
	case []chcolumn.MapEntry:
		for _, e := range v {
			if is(e.Key, param(0)) || is(e.Value, param(1)) {
				return true
			}
		}
		return false
	case map[string]any:
		for i := range params {
			name, t := tupleField(params[i])
			if is(v[name], t) {
				return true
			}
		}
		return false
	case []any:
		for i, item := range v {
			if is(item, param(i)) {
				return true
			}
		}
		return false
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice || !holds(rv.Type().Elem()) {
		return false
	}
	for i := range rv.Len() {
		if is(rv.Index(i).Interface(), param(0)) {
			return true
		}
	}
	return false
}

// holds reports the type of a list's values where one may be a time or hold another value.
func holds(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t.Kind() == reflect.Interface || t.Kind() == reflect.Struct || t.Kind() == reflect.Slice || t.Kind() == reflect.Map
}
