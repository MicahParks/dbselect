package resultfile

import (
	"encoding/json"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/trinotype"
)

// trinoTyped are the types of Trino's whose literal is their name ahead of a text: it makes nothing else of a text, so
// an INSERT refuses one in a column of theirs.
var trinoTyped = map[string]string{
	"boolean": "BOOLEAN", "tinyint": "TINYINT", "smallint": "SMALLINT", "bigint": "BIGINT", "real": "REAL", "double": "DOUBLE", "decimal": "DECIMAL",
	"char": "CHAR", "json": "JSON", "uuid": "UUID", "ipaddress": "IPADDRESS", "date": "DATE",
	"time": "TIME", "time with time zone": "TIME", "timestamp": "TIMESTAMP", "timestamp with time zone": "TIMESTAMP",
}

// trinoArguments is how many elements an ARRAY[…] is given, which takes 254.
const trinoArguments = 250

// trinoLiteral writes an array, a map, or a row, which are shown as JSON, from the literals of what they hold, and casts
// it to the column's type.
func trinoLiteral(dataType string, plain literal) literal {
	t := trinotype.Parse(dataType)
	switch t.Base {
	case "varchar", "":
		return plain
	case "array", "map", "row":
		return func(o *out, cell *dbselectv1.Cell) {
			var w trinoWriter
			if !w.nested(t, json.RawMessage(cell.GetText())) {
				o.str("NULL")
				inexact(o, "no literal is made of the value shown")
				return
			}
			o.str("CAST(" + w.String() + " AS " + dataType + ")")
			if w.lost != "" {
				inexact(o, w.lost)
			}
		}
	case "qdigest":
		if len(t.Params) == 0 {
			return func(o *out, cell *dbselectv1.Cell) {
				digits, _ := strings.CutPrefix(cell.GetText(), `\x`)
				o.str("CAST(X'" + digits + "' AS qdigest(double))")
				inexact(o, "a result does not show what a qdigest is of")
			}
		}
	}
	return func(o *out, cell *dbselectv1.Cell) {
		var w trinoWriter
		if !w.scalar(t, cell.GetText()) {
			plain(o, cell)
			return
		}
		o.str(w.String())
		if w.lost != "" {
			inexact(o, w.lost)
		}
	}
}

// trinoWriter writes a value of one type, and lost is what its text does not tell of it.
type trinoWriter struct {
	strings.Builder
	lost string
}

func (w *trinoWriter) scalar(t *trinotype.Type, text string) bool {
	shown, ok := trinoScalar(t, text)
	w.WriteString(shown)
	if strings.HasPrefix(t.Base, "time") && len(t.Params) == 1 {
		_, fraction, _ := strings.Cut(text, ".")
		if digits, err := strconv.Atoi(t.Params[0]); err == nil && len(fraction)-len(strings.TrimLeft(fraction, "0123456789")) < digits {
			w.lost = "a result shows nine digits of a second's fraction"
		}
	}
	return ok
}

func trinoScalar(t *trinotype.Type, text string) (string, bool) {
	shown := "'" + strings.ReplaceAll(text, "'", "''") + "'"
	if typed, ok := trinoTyped[t.Base]; ok {
		return typed + " " + shown, true
	}
	switch {
	case t.Base == "integer":
		return text, true
	case t.Base == "varchar":
		return shown, true
	case t.Base == "varbinary":
		digits, ok := strings.CutPrefix(text, `\x`)
		return "X'" + digits + "'", ok
	case strings.HasPrefix(t.Base, "interval"):
		if strings.Contains(t.Base, "day") {
			return "INTERVAL " + shown + " DAY TO SECOND", true
		}
		return "INTERVAL " + shown + " YEAR TO MONTH", true
	}
	return "", false
}

// nested writes what an array, a map, or a row holds, and is false where its JSON does not tell a value.
func (w *trinoWriter) nested(t *trinotype.Type, raw json.RawMessage) bool {
	if string(raw) == "null" {
		if t.Base == "json" {
			w.lost = "NULL and JSON's null are shown alike"
		}
		w.WriteString("NULL")
		return true
	}
	switch t.Base {
	case "array":
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || len(t.Args) != 1 {
			return false
		}
		return w.array(t.Args[0], items)
	case "map":
		keys, values, ok := members(raw)
		if !ok || len(t.Args) != 2 {
			return false
		}
		w.WriteString("MAP(")
		if !w.keys(t.Args[0], keys) {
			return false
		}
		w.WriteString(", ")
		if !w.array(t.Args[1], values) {
			return false
		}
		w.WriteString(")")
		return true
	case "row":
		_, items, ok := members(raw)
		if !ok {
			ok = json.Unmarshal(raw, &items) == nil
		}
		if !ok || len(items) != len(t.Args) {
			return false
		}
		w.WriteString("ROW(")
		for i, item := range items {
			if i > 0 {
				w.WriteString(", ")
			}
			if !w.nested(t.Args[i], item) {
				return false
			}
		}
		w.WriteString(")")
		return true
	}
	text := string(raw)
	if t.Base != "json" && strings.HasPrefix(text, `"`) && json.Unmarshal(raw, &text) != nil {
		return false
	}
	return w.scalar(t, text)
}

func (w *trinoWriter) array(t *trinotype.Type, items []json.RawMessage) bool {
	return w.items(len(items), func(i int) bool { return w.nested(t, items[i]) })
}

// keys writes a map's, whose text JSON holds whatever their type is: that of an array or a row is none that is read back.
func (w *trinoWriter) keys(t *trinotype.Type, keys []string) bool {
	return w.items(len(keys), func(i int) bool { return w.scalar(t, keys[i]) })
}

func (w *trinoWriter) items(n int, item func(int) bool) bool {
	w.WriteString("ARRAY[")
	for i := range n {
		switch {
		case i == 0:
		case i%trinoArguments == 0:
			w.WriteString("] || ARRAY[")
		default:
			w.WriteString(", ")
		}
		if !item(i) {
			return false
		}
	}
	w.WriteString("]")
	return true
}

// members are a JSON object's names and values in their order, a name as often as it is there.
func members(raw json.RawMessage) (names []string, values []json.RawMessage, ok bool) {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if start, err := dec.Token(); err != nil || start != json.Delim('{') {
		return nil, nil, false
	}
	for dec.More() {
		name, err := dec.Token()
		text, isText := name.(string)
		var held json.RawMessage
		if err != nil || !isText || dec.Decode(&held) != nil {
			return nil, nil, false
		}
		names, values = append(names, text), append(values, held)
	}
	return names, values, true
}
