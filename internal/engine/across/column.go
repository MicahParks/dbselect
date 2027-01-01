package across

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
)

// class is what a column's values are to a comparison, which says what of one its server may be asked.
type class int

const (
	// classOther is compared by SQLite alone.
	classOther class = iota
	// classNumber is an integer or a float that is the server's number exactly, and classFloat the server's own float.
	classNumber
	classFloat
	classText
	classBytes
	classUUID
	// classDate is a day, and classMoment a day and a time.
	classDate
	classMoment
	// classStored is a column of a SQLite file, each value in its own class.
	classStored
)

// digitsSuffix names the column beside a number's that has its digits as the server writes them.
const digitsSuffix = ".text"

// column is a table's column as SQLite is told of it.
type column struct {
	name string
	// of is the place among the table's own columns of the one it is read from.
	of int
	// declared is its type in SQLite's words, and collation what compares its text, empty for its bytes.
	declared, collation string
	hidden              bool
	class               class
	// category is what a result says of it.
	category dbselectv1.TypeCategory
	// convert is the value for what the server sent, which may hold scratch until the next.
	convert func(v []byte, scratch *[]byte) value
	// file is convert for a file's value.
	file func(v filedb.Value, scratch *[]byte) value
	// why is why the column cannot be read, empty where it can.
	why string
}

// definition is the column in its table's CREATE TABLE.
func (c *column) definition() string {
	out := quote(c.name) + " "
	if c.hidden {
		out += "HIDDEN "
	}
	out += c.declared
	if c.collation != "" {
		out += " COLLATE " + c.collation
	}
	return out
}

// quote is a name in SQLite's SQL, whose text ends at a zero byte.
func quote(name string) string {
	return `"` + strings.NewReplacer(`"`, `""`, "\x00", "\uFFFD").Replace(name) + `"`
}

func asText(v []byte, _ *[]byte) value { return textValue(v) }

// tooWide is a number no value of SQLite's is.
func tooWide(label, name string, v []byte) value {
	return refusedValue("%s.%s holds %s, which SQLite has no number for: read %s in its place, the same number with all of its digits",
		label, name, shownText(v), quote(name+digitsSuffix))
}

// withDigits adds the hidden columns of digits after a table's own, where their names are free.
func withDigits(columns []column) []column {
	taken := map[string]bool{}
	for _, c := range columns {
		taken[strings.ToLower(c.name)] = true
	}
	for i, n := 0, len(columns); i < n; i++ {
		c := columns[i]
		name := c.name + digitsSuffix
		if c.class != classNumber && c.class != classFloat || taken[strings.ToLower(name)] {
			continue
		}
		columns = append(columns, column{
			name: name, of: c.of, hidden: true, declared: digitsType, collation: byNumber, category: c.category, convert: asText, file: c.file,
		})
	}
	return columns
}

// columnsOf are the columns of a server's table. label names it in a message.
func columnsOf(label string, of dbselectv1.Engine, fields []engine.DataColumn) []column {
	out := make([]column, 0, len(fields))
	for i, f := range fields {
		c := column{name: f.Name, of: i}
		if of == dbselectv1.Engine_ENGINE_SQLITE && f.Exact != nil {
			stored(&c, f)
		} else {
			serverColumn(&c, label, of, f)
		}
		out = append(out, c)
	}
	return withDigits(out)
}

// stored is a column of a SQLite file, whose values go as they are: what they mean is for the same SQLite to say.
func stored(c *column, f engine.DataColumn) {
	c.class = classStored
	c.declared = map[string]string{"numeric": "NUMERIC", "text": "TEXT", "real": "REAL"}[f.Exact.Type.Own]
	if c.declared == "" {
		c.declared = "BLOB"
	}
	c.category = categories[f.Type.Kind]
	switch f.Type.Kind {
	case engine.KindDate, engine.KindTimestamp, engine.KindInstant, engine.KindTime:
		c.collation = byMoment
	case engine.KindUUID:
		c.collation = byUUID
	}
	c.convert = func(v []byte, _ *[]byte) value {
		if len(v) == 0 {
			return value{}
		}
		switch text := v[1:]; v[0] {
		case 'i':
			if n, err := strconv.ParseInt(string(text), 10, 64); err == nil {
				return integerValue(n)
			}
		case 'r':
			if n, ok := floatOf(text, 64); ok {
				return n
			}
		case 'b':
			return blobValue(text)
		default:
			return textValue(text)
		}
		return refusedValue("SQLite wrote a number as %s", shownText(v))
	}
}

var categories = map[engine.DataKind]dbselectv1.TypeCategory{
	engine.KindNumber:    dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	engine.KindFloat:     dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER,
	engine.KindBool:      dbselectv1.TypeCategory_TYPE_CATEGORY_BOOL,
	engine.KindText:      dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT,
	engine.KindBytes:     dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY,
	engine.KindDate:      dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	engine.KindTime:      dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	engine.KindTimestamp: dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	engine.KindInstant:   dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME,
	engine.KindUUID:      dbselectv1.TypeCategory_TYPE_CATEGORY_UUID,
	engine.KindJSON:      dbselectv1.TypeCategory_TYPE_CATEGORY_JSON,
	engine.KindOwn:       dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER,
}

// serverColumn says how a server's column is kept: a value is the server's own, or is refused.
func serverColumn(c *column, label string, of dbselectv1.Engine, f engine.DataColumn) {
	c.declared, c.category, c.convert = "TEXT", categories[f.Type.Kind], asText
	switch f.Type.Kind {
	case engine.KindNone:
		if of == dbselectv1.Engine_ENGINE_SQLSERVER && (f.Declared == "timestamp" || f.Declared == "rowversion") {
			c.declared, c.category = "BLOB", dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
			c.convert = func(v []byte, _ *[]byte) value { return blobValue(v) }
			return
		}
		c.category = dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
		c.why = fmt.Sprintf("%s.%s is %s, which a query across connections does not read: name the other columns in place of it", label, f.Name, f.Declared)
	case engine.KindNumber:
		whole := f.Type.Scale == 0
		c.class, c.declared = classNumber, "NUMERIC"
		c.convert = func(v []byte, _ *[]byte) value {
			if n, ok := numberOf(v, whole); ok {
				return n
			}
			return tooWide(label, f.Name, v)
		}
	case engine.KindFloat:
		c.class, c.declared = classFloat, "REAL"
		c.convert = func(v []byte, _ *[]byte) value {
			if n, ok := floatOf(v, f.Type.Bits); ok {
				return n
			}
			return tooWide(label, f.Name, v)
		}
	case engine.KindBool:
		c.declared = "BOOLEAN"
		c.convert = func(v []byte, _ *[]byte) value {
			switch string(v) {
			case "t", "true", "TRUE", "1":
				return integerValue(1)
			case "f", "false", "FALSE", "0":
				return integerValue(0)
			}
			return refusedValue("%s.%s holds %s, which is no boolean", label, f.Name, shownText(v))
		}
	case engine.KindText:
		c.class = classText
		if f.Type.Padded {
			c.convert = func(v []byte, _ *[]byte) value { return textValue(trimmed(v)) }
		}
	case engine.KindBytes:
		c.class, c.declared = classBytes, "BLOB"
		c.convert = func(v []byte, _ *[]byte) value { return blobValue(v) }
	case engine.KindUUID:
		c.class, c.collation = classUUID, byUUID
		c.convert = func(v []byte, scratch *[]byte) value {
			id, ok := parseUUID(v)
			if !ok {
				return textValue(v)
			}
			*scratch = appendUUID((*scratch)[:0], id)
			return textValue(*scratch)
		}
	case engine.KindDate, engine.KindTimestamp, engine.KindInstant, engine.KindTime:
		c.collation = byMoment
		switch f.Type.Kind {
		case engine.KindDate:
			c.class = classDate
		case engine.KindTimestamp, engine.KindInstant:
			c.class = classMoment
		}
		c.convert = momentConverter(f.Type.Kind)
	}
}

func trimmed(v []byte) []byte {
	for len(v) > 0 && v[len(v)-1] == ' ' {
		v = v[:len(v)-1]
	}
	return v
}

// momentConverter writes a date, a time, or a timestamp as SQLite's own functions read it, an instant in UTC with a Z.
// What they cannot read, an infinity or a year before 1, stays as the server wrote it, and compares right all the same.
func momentConverter(kind engine.DataKind) func(v []byte, scratch *[]byte) value {
	return func(v []byte, scratch *[]byte) value {
		m, ok := parseMoment(v)
		out := (*scratch)[:0]
		switch {
		case !ok:
			return textValue(v)
		case m.time && m.nanos < 0:
			out = appendClock(append(out, '-'), -m.nanos)
		case m.time:
			out = appendClock(out, m.nanos)
		case !m.real():
			return textValue(v)
		case kind == engine.KindDate && m.nanos == 0:
			out = m.appendDate(out)
		default:
			if out = m.appendTime(out); kind == engine.KindInstant {
				out = append(out, 'Z')
			}
		}
		*scratch = out
		return textValue(out)
	}
}

// fileColumns are the columns of a file's table.
func fileColumns(label string, of []filedb.Column) []column {
	out := make([]column, 0, len(of))
	for i, f := range of {
		c := column{name: f.Name, of: i, declared: "TEXT", file: asItIs}
		described := filedb.ResultColumns([]filedb.Column{f})[0]
		c.category = described.GetCategory()
		switch f.Type {
		case filedb.Integer:
			c.class, c.declared = classNumber, "INTEGER"
		case filedb.Boolean:
			c.declared = "BOOLEAN"
		case filedb.Real:
			c.class, c.declared = classFloat, "REAL"
		case filedb.Blob:
			c.declared = "BLOB"
		case filedb.Date, filedb.Timestamp:
			c.collation = byMoment
		case filedb.Text:
			if c.category == dbselectv1.TypeCategory_TYPE_CATEGORY_UUID {
				c.collation = byUUID
			}
		case filedb.Decimal:
			c.class, c.declared = classNumber, "NUMERIC"
			c.file = func(v filedb.Value, scratch *[]byte) value {
				n := asItIs(v, scratch)
				if n.kind != text {
					return n
				}
				if out, ok := numberOf(n.text, false); ok {
					return out
				}
				return tooWide(label, f.Name, n.text)
			}
		}
		out = append(out, c)
	}
	out = withDigits(out)
	for i := len(of); i < len(out); i++ {
		out[i].file = digitsOf
	}
	return out
}

// digitsOf is a number of a file as the text its column of digits declares, which SQLite does not make of it.
func digitsOf(v filedb.Value, scratch *[]byte) value {
	n := asItIs(v, scratch)
	switch n.kind {
	case integer:
		*scratch = strconv.AppendInt((*scratch)[:0], n.n, 10)
	case float:
		*scratch = strconv.AppendFloat((*scratch)[:0], math.Float64frombits(uint64(n.n)), 'f', -1, 64)
	default:
		return n
	}
	return textValue(*scratch)
}

func asItIs(v filedb.Value, _ *[]byte) value {
	var out value
	v.Each(
		func(n int64) { out = integerValue(n) }, func(f float64) { out = floatValue(f) },
		func(b []byte) { out = textValue(b) }, func(b []byte) { out = blobValue(b) },
	)
	return out
}
