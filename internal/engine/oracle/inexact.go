package oracle

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	oratypes "github.com/sijms/go-ora/v3/types"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/xmltext"
)

const (
	notText = `its bytes are not text, and \x and their hex are stored as letters`
	// half is a text whose � is not the server's, and mayHalf one whose � may be.
	half    = "a � in it is half of a character, which is stored as U+FFFD"
	mayHalf = "a � in it may be half of a character, which is stored as U+FFFD"
	// lacks is a text with a character that is not in the database's character set, which all SQL is sent in, and mayLack
	// one that may have such a character.
	lacks   = "a character of it is not in the database's character set, and another is stored"
	mayLack = "a character of it may not be in the database's character set, and another is stored"
)

// inexact is inexact's reason, or that of a text that the database's own character set may not hold.
func (d *DB) inexact(v any, c *sql.ColumnType) string {
	why := inexact(v, c)
	if text, ok := v.(string); ok && why == "" && d.narrow && nationalType(c.DatabaseTypeName()) && beyondASCII(text) {
		return mayLack
	}
	return why
}

// inexact is why a value that go-ora hands over is stored as another where its text is written back.
func inexact(v any, c *sql.ColumnType) string {
	switch v := v.(type) {
	case string:
		switch {
		case !utf8.ValidString(v):
			return notText
		case strings.ContainsRune(v, utf8.RuneError):
			return mayHalf
		}
	case *oratypes.Json:
		return typedWithin(v)
	case []byte:
		if c.DatabaseTypeName() == "VECTOR" {
			return otherFormat("BINARY")
		}
	case []int8:
		return otherFormat("INT8")
	case []float64:
		return otherFormat("FLOAT64")
	case oratypes.SparseVector:
		return inexact(v.Values, c)
	}
	return ""
}

func otherFormat(format string) string {
	return "the vector is " + format + ", and is stored as FLOAT32 where its column names no format"
}

// typedWithin names the types of a document's values that JSON text has no words for.
func typedWithin(document *oratypes.Json) string {
	value, err := document.Value()
	if err != nil {
		return ""
	}
	var dates, intervals, bytes, floats bool
	text := ""
	var look func(v any)
	look = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			for _, child := range v {
				look(child)
			}
		case []any:
			for _, child := range v {
				look(child)
			}
		case time.Time:
			dates = true
		case []byte:
			bytes = true
		case float32, float64:
			floats = true
		case string:
			if intervals || !intervalText.MatchString(v) {
				return
			}
			// An interval is handed over as a column shows one, and as the text is written it is another string.
			if text == "" {
				text = document.String()
			}
			intervals = !strings.Contains(text, `"`+v+`"`)
		}
	}
	look(value)
	texts := engine.Lost{Become: "text"}
	for _, kind := range []struct {
		name string
		held bool
	}{{"dates", dates}, {"intervals", intervals}, {"bytes", bytes}} {
		if kind.held {
			texts.Values = append(texts.Values, kind.name)
		}
	}
	numbers := engine.Lost{Become: "plain numbers"}
	if floats {
		numbers.Values = []string{"floats"}
	}
	return engine.JSONLoses(texts, numbers)
}

var intervalText = regexp.MustCompile(`^[+-]\d+(-\d+| \d+:\d+:\d+(\.\d+)?)$`)

// heldReplaced counts the U+FFFD that a column holds. A LONG is taken by no function.
func heldReplaced(c *dbselectv1.ResultColumn) string {
	if name := strings.ToUpper(c.GetDataType()); !strings.Contains(name, "CHAR") && !strings.Contains(name, "LOB") {
		return ""
	}
	name := quote(c.GetName())
	return "LENGTH(c." + name + ") - NVL(LENGTH(REPLACE(c." + name + `, UNISTR('\FFFD'))), 0)`
}

// nationalType reports a type of the national character set, which is Unicode's.
func nationalType(typeName string) bool {
	switch name := strings.ToUpper(typeName); {
	case strings.HasPrefix(name, "NCHAR"), strings.HasPrefix(name, "NVARCHAR"), strings.HasPrefix(name, "NCLOB"):
		return true
	}
	return false
}

func beyondASCII(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool { return r >= utf8.RuneSelf })
}

// lacking are the doubts of a page's texts that the database's character set may not hold.
func lacking(result *dbselectv1.ResultSet) []sqldb.Doubt {
	var out []sqldb.Doubt
	for n, c := range result.GetColumns() {
		if !slices.ContainsFunc(result.GetRows(), func(row *dbselectv1.Row) bool { return row.GetCells()[n].GetInexact() == mayLack }) {
			continue
		}
		name := "c." + quote(c.GetName())
		ask := "CASE WHEN TO_NCHAR(TO_CHAR(" + name + ")) = " + name + " THEN 0 ELSE 1 END"
		if strings.EqualFold(c.GetDataType(), "nclob") {
			ask = "sys.DBMS_LOB.COMPARE(TO_NCLOB(TO_CLOB(" + name + ")), " + name + ")"
		}
		out = append(out, sqldb.Doubt{Column: n, Ask: ask, Tell: func(cell *dbselectv1.Cell, answer string) {
			switch {
			case cell.GetInexact() != mayLack:
			case answer == "0":
				cell.ClearInexact()
			default:
				cell.SetInexact(lacks)
			}
		}})
	}
	return out
}

// vectorFormat is the format that a VECTOR column names, or nothing for one that takes any, and so stores FLOAT32 of a
// text.
func vectorFormat(declared string) string {
	_, inside, _ := strings.Cut(strings.TrimSuffix(declared, ")"), "(")
	_, format, _ := strings.Cut(inside, ",")
	format, _, _ = strings.Cut(format, ",")
	return strings.Trim(format, " *")
}

// ownFormats takes back what inexact says of the vectors whose column names their format.
func ownFormats(columns []columnInfo, rows []*dbselectv1.Row) {
	for i, c := range columns {
		if !strings.HasPrefix(c.declared, "VECTOR") || vectorFormat(c.declared) == "" {
			continue
		}
		for _, row := range rows {
			row.GetCells()[i].ClearInexact()
		}
	}
}

// keepBlanks has an XMLTYPE sent the text that keeps its elements of white space alone.
func keepBlanks(columns []columnInfo, sent map[string]engine.SentText) {
	for _, c := range columns {
		if c.declared == "XMLTYPE" {
			sent[c.name] = func(text string) (string, error) { return xmltext.KeepBlank(text), nil }
		}
	}
}

// keeps are the columns whose vectors are stored as FLOAT32, which an import counts the rounded ones of.
func (d *DB) keeps(ctx context.Context, schema, name string) (map[string]sqldb.Column, error) {
	if d.major < booleans {
		return nil, nil
	}
	columns, err := d.columns(ctx, schema, name)
	if err != nil {
		return nil, err
	}
	out := map[string]sqldb.Column{}
	for _, c := range columns {
		if !strings.HasPrefix(c.declared, "VECTOR") {
			continue
		}
		if format := vectorFormat(c.declared); format == "" || format == "FLOAT32" {
			out[c.name] = sqldb.Column{Type: c.declared, Keep: float32Vector}
		}
	}
	return out, nil
}

func float32Vector(text string) (sqldb.Loss, error) {
	for number := range strings.FieldsFuncSeq(text, func(r rune) bool { return strings.ContainsRune("[], \t\r\n", r) }) {
		if rounded, past := engine.Float(number, 32); rounded || past {
			return sqldb.Loss{Cut: true}, nil
		}
	}
	return sqldb.Loss{}, nil
}
