package resultfile

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const hexDigits = "0123456789abcdef"

// quote writes text as a JSON string.
func quote(o *out, text string) {
	if strings.IndexFunc(text, escaped) < 0 {
		o.str(`"`)
		o.str(text)
		o.str(`"`)
		return
	}
	o.str(quoted(text))
}

func escaped(r rune) bool {
	return r < 0x20 || r == '"' || r == '\\'
}

// quoted is text as a JSON string the way JavaScript's JSON.stringify writes one: a quote, a backslash, and a
// control character escaped, and nothing else, so <, >, &, and U+2028 stay as they are, which encoding/json
// escapes.
func quoted(text string) string {
	var b strings.Builder
	b.Grow(len(text) + 2)
	b.WriteByte('"')
	start := 0
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		b.WriteString(text[start:i])
		start = i + 1
		switch c {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[c>>4])
			b.WriteByte(hexDigits[c&0xf])
		}
	}
	b.WriteString(text[start:])
	b.WriteByte('"')
	return b.String()
}

// objectKey is a field of a row's object: its name as a JSON key, and the column its value is.
type objectKey struct {
	quoted string
	column int
}

// objectKeys are a row object's fields in the order JSON.stringify writes them, which is a JavaScript object's own:
// a name two columns share is one field, at the first's place with the last's value, and the names that are array
// indexes come first, in numeric order.
func objectKeys(columns []*dbselectv1.ResultColumn) []objectKey {
	type field struct {
		name   string
		column int
		index  uint64
		isIdx  bool
	}
	var fields []field
	at := make(map[string]int, len(columns))
	for i, column := range columns {
		name := column.GetName()
		if j, ok := at[name]; ok {
			fields[j].column = i
			continue
		}
		at[name] = len(fields)
		index, isIdx := arrayIndex(name)
		fields = append(fields, field{name: name, column: i, index: index, isIdx: isIdx})
	}
	slices.SortStableFunc(fields, func(a, b field) int {
		switch {
		case a.isIdx && b.isIdx:
			return cmp.Compare(a.index, b.index)
		case a.isIdx:
			return -1
		case b.isIdx:
			return 1
		}
		return 0
	})
	keys := make([]objectKey, len(fields))
	for i, f := range fields {
		keys[i] = objectKey{quoted: quoted(f.name), column: f.column}
	}
	return keys
}

// arrayIndex reads a name JavaScript takes as an array index: a whole number below 2^32-1, written the one way a
// number is.
func arrayIndex(name string) (uint64, bool) {
	if name == "" || len(name) > 10 || (name[0] == '0' && len(name) > 1) {
		return 0, false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < '0' || name[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(name, 10, 64)
	return n, err == nil && n < 1<<32-1
}

var number = regexp.MustCompile(`^-?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// documentValue is how a field's text is written as relaxed Extended JSON, by its type, so a document reads back
// as it was: a number as itself, an ObjectId, a date, a decimal, and a UUID wrapped, an object or an array as its
// own JSON, and anything else a string.
func documentValue(column *dbselectv1.ResultColumn) func(o *out, text string) {
	wrapped := func(operator string) func(*out, string) {
		return func(o *out, text string) {
			o.str(`{"` + operator + `": `)
			quote(o, text)
			o.str("}")
		}
	}
	first, _, _ := strings.Cut(column.GetDataType(), " | ")
	switch first {
	case "int", "long", "double":
		return func(o *out, text string) {
			if number.MatchString(text) {
				o.str(text)
			} else {
				quote(o, text)
			}
		}
	case "bool":
		return func(o *out, text string) {
			if text == "true" || text == "false" {
				o.str(text)
			} else {
				quote(o, text)
			}
		}
	case "decimal":
		return wrapped("$numberDecimal")
	case "objectId":
		return wrapped("$oid")
	case "date":
		return wrapped("$date")
	case "uuid":
		return wrapped("$uuid")
	}
	switch column.GetCategory() {
	case dbselectv1.TypeCategory_TYPE_CATEGORY_JSON, dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER:
		return (*out).str
	}
	return quote
}
