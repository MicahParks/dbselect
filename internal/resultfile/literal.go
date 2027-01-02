package resultfile

import (
	"encoding/hex"
	"regexp"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// literal writes a value of one column as the engine's SQL takes it there and stores the same value.
type literal func(o *out, cell *dbselectv1.Cell)

// inexact says why the literal written may store another value than the row's, which noted writes after it.
func inexact(o *out, why string) {
	o.inexact = append(o.inexact, why)
}

// noted writes what is not exact of the literal of cell's before it: every reason in one comment, the engine's own of the
// cell last.
func noted(o *out, cell *dbselectv1.Cell) {
	if why := cell.GetInexact(); why != "" {
		inexact(o, why)
	}
	if len(o.inexact) == 0 {
		return
	}
	o.str(" /* Not exact: " + strings.ReplaceAll(strings.Join(o.inexact, ", and "), "*/", "* /") + " */")
	o.inexact = o.inexact[:0]
}

// literalOf is how a column's values are written, which its type decides where a string or bytes would be refused or
// stored as another. page says that the values are a table's page's, which holds the whole of each.
func literalOf(engine dbselectv1.Engine, column *dbselectv1.ResultColumn, page bool) literal {
	dataType := strings.ToLower(column.GetDataType())
	asText := func(o *out, text string) { sqlText(o, engine, text) }
	plain := func(o *out, cell *dbselectv1.Cell) {
		if digits, ok := bytesOf(engine, column, cell.GetText()); !ok || !bytesLiteral(o, engine, dataType, digits) {
			asText(o, cell.GetText())
		}
	}
	switch engine {
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB:
		if strings.HasPrefix(dataType, "float") {
			return func(o *out, cell *dbselectv1.Cell) { mysqlFloat(o, cell.GetText(), page) }
		}
		return func(o *out, cell *dbselectv1.Cell) {
			if cell.GetClass() == dbselectv1.CellClass_CELL_CLASS_VERBATIM {
				// A session reads a backslash in '…' as one or as an escape, and bytes alike either way.
				o.str("_utf8mb4 x'" + hex.EncodeToString([]byte(cell.GetText())) + "'")
				return
			}
			plain(o, cell)
		}
	case dbselectv1.Engine_ENGINE_SQLITE:
		return sqliteLiteral(dataType, plain)
	case dbselectv1.Engine_ENGINE_CLICKHOUSE:
		written := clickHouseLiteral(column, plain)
		return func(o *out, cell *dbselectv1.Cell) {
			if cell.GetClass() == dbselectv1.CellClass_CELL_CLASS_TEXT {
				asText(o, cell.GetText())
				return
			}
			written(o, cell)
		}
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		switch {
		case column.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME && !languageless.MatchString(dataType):
			return func(o *out, cell *dbselectv1.Cell) {
				text := cell.GetText()
				if shownDatetime.MatchString(text) {
					text = strings.Replace(text, " ", "T", 1)
				}
				sqlText(o, engine, text)
			}
		case dataType == "sql_variant":
			return func(o *out, cell *dbselectv1.Cell) {
				plain(o, cell)
				inexact(o, "the value's own type is not known")
			}
		}
	case dbselectv1.Engine_ENGINE_FIREBIRD:
		asText = firebirdText
		text := column.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
		return func(o *out, cell *dbselectv1.Cell) {
			digits, encoded := strings.CutPrefix(cell.GetText(), `\x`)
			if cell.GetClass() == dbselectv1.CellClass_CELL_CLASS_ENCODED {
				bytesLiteral(o, engine, dataType, digits)
				return
			}
			plain(o, cell)
			if text && !page && encoded && !isUTF8(digits) {
				inexact(o, "text that is not UTF-8 is shown as its bytes")
			}
		}
	case dbselectv1.Engine_ENGINE_DYNAMODB:
		return dynamoLiteral(column.GetDataType())
	case dbselectv1.Engine_ENGINE_TRINO:
		return trinoLiteral(column.GetDataType(), plain)
	case dbselectv1.Engine_ENGINE_ORACLE:
		return oracleLiteral(column, plain)
	}
	return plain
}

const (
	// largestFloat is the largest FLOAT as a page shows it, whose digits are past it, and largestDouble the same number.
	largestFloat  = "3.4028235e38"
	largestDouble = "3.4028234663852886e38"
)

// mysqlFloat notes each number of a query's result but zero: MySQL and MariaDB send six digits of a FLOAT, and leave out
// the zeros that end them, so 2500001 is 2.5e+06.
func mysqlFloat(o *out, text string, page bool) {
	if strings.TrimPrefix(text, "-") == largestFloat {
		text = strings.Replace(text, largestFloat, largestDouble, 1)
	}
	o.str("'" + text + "'")
	mantissa, _, _ := strings.Cut(text, "e")
	if !page && strings.ContainsAny(mantissa, "123456789") {
		inexact(o, "a result shows six digits of a FLOAT")
	}
}

var anyTime = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(\.\d+)?$`)

// dumpedLiteral notes a time of a dump's or a backup's whose text a server may take for another. MySQL and MariaDB read a
// TIMESTAMP in their session's time zone, and SQL Server a datetime in the login's language, unless its type is known, as
// it is in a table's page and not in a query's result.
func dumpedLiteral(engine dbselectv1.Engine, column *dbselectv1.ResultColumn, page bool, of literal) literal {
	why := ""
	switch engine {
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB:
		if page && !strings.HasPrefix(strings.ToLower(column.GetDataType()), "timestamp") {
			return of
		}
		why = "a TIMESTAMP is in the dump's time zone, mostly UTC"
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		if page {
			return of
		}
		why = "the type is not known, and a datetime is read in the login's language"
	default:
		return of
	}
	return func(o *out, cell *dbselectv1.Cell) {
		of(o, cell)
		if anyTime.MatchString(cell.GetText()) {
			inexact(o, why)
		}
	}
}

var mysqlDate = regexp.MustCompile(`^\d{4}-\d\d-\d\d\b`)

// mysqlModes is the sql_mode that a row's INSERT needs, empty where the server's default takes each value: a date with a
// zero in it or one that no month has, and the empty text that stands for a value an ENUM has not.
func mysqlModes(columns []*dbselectv1.ResultColumn, cells []*dbselectv1.Cell) string {
	date, empty := false, false
	for i, column := range columns {
		text, null, _ := value(cells, i)
		if null {
			continue
		}
		switch column.GetCategory() {
		case dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME:
			if found := mysqlDate.FindString(text); found != "" {
				_, err := time.Parse(time.DateOnly, found)
				date = date || err != nil
			}
		case dbselectv1.TypeCategory_TYPE_CATEGORY_ENUM:
			empty = empty || text == ""
		}
	}
	switch {
	case empty:
		return "ALLOW_INVALID_DATES"
	case date:
		return "STRICT_TRANS_TABLES,ALLOW_INVALID_DATES"
	}
	return ""
}

var (
	sqliteText = regexp.MustCompile(`char|clob|text`)
	// sqliteNumber is a number as SQLite prints it.
	sqliteNumber = regexp.MustCompile(`^-?(0|[1-9]\d*)(\.\d+(e[+-]\d+)?)?$`)
)

// sqliteLiteral writes what SQLite holds in any column: a number as one, which a column without a type stores apart from
// its text, and an infinity as a number past the largest, since its word is text in every column.
func sqliteLiteral(dataType string, plain literal) literal {
	textual := sqliteText.MatchString(dataType) && !strings.Contains(dataType, "int")
	return func(o *out, cell *dbselectv1.Cell) {
		text, class := cell.GetText(), cell.GetClass()
		if class == dbselectv1.CellClass_CELL_CLASS_ENCODED {
			o.str("CAST(x'" + strings.TrimPrefix(text, `\x`) + "' AS TEXT)")
			return
		}
		if class == dbselectv1.CellClass_CELL_CLASS_NUMBER || (class == dbselectv1.CellClass_CELL_CLASS_UNSPECIFIED && !textual) {
			if sign, ok := strings.CutSuffix(text, "Inf"); ok && (sign == "" || sign == "-") {
				o.str(sign + "9e999")
				return
			}
			if sqliteNumber.MatchString(text) {
				o.str(text)
				return
			}
		}
		if strings.ContainsAny(text, "\x00\r") {
			// A statement ends at a zero byte, and an editor that it is pasted into leaves a carriage return out.
			o.str("CAST(x'" + hex.EncodeToString([]byte(text)) + "' AS TEXT)")
			return
		}
		if class == dbselectv1.CellClass_CELL_CLASS_TEXT {
			sqlText(o, dbselectv1.Engine_ENGINE_SQLITE, text)
			return
		}
		plain(o, cell)
	}
}

// clickHouseLiteral casts what is no UTF-8 in a type that is not text, which a result shows as the bytes of its text.
func clickHouseLiteral(column *dbselectv1.ResultColumn, plain literal) literal {
	dataType, binary := column.GetDataType(), column.GetCategory() == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY
	lower := strings.ToLower(dataType)
	if strings.HasPrefix(lower, "variant(") || strings.HasPrefix(lower, "dynamic") {
		return func(o *out, cell *dbselectv1.Cell) {
			plain(o, cell)
			inexact(o, "the value's own type is not known")
		}
	}
	if clickHouseText.MatchString(lower) {
		return plain
	}
	asText := dbselectv1.ResultColumn_builder{DataType: proto.String("String")}.Build()
	return func(o *out, cell *dbselectv1.Cell) {
		if digits, ok := bytesOf(dbselectv1.Engine_ENGINE_CLICKHOUSE, asText, cell.GetText()); ok && !binary {
			o.str("CAST(unhex('" + digits + "') AS " + dataType + ")")
			return
		}
		plain(o, cell)
	}
}

// firebirdChars is how many characters of text a literal of Firebird's is given, which holds 16,383.
const firebirdChars = 16_000

func firebirdText(o *out, text string) {
	cut := textPieces(text, firebirdChars, func(rune) int { return 1 })
	if len(cut) == 1 {
		sqlText(o, dbselectv1.Engine_ENGINE_FIREBIRD, text)
		return
	}
	o.str("CAST(")
	sqlText(o, dbselectv1.Engine_ENGINE_FIREBIRD, cut[0])
	o.str(" AS BLOB SUB_TYPE TEXT CHARACTER SET UTF8)")
	for _, piece := range cut[1:] {
		o.str(" || ")
		sqlText(o, dbselectv1.Engine_ENGINE_FIREBIRD, piece)
	}
}

// textPieces cuts a text into those of at most n each, as size counts a character.
func textPieces(text string, n int, size func(rune) int) []string {
	var out []string
	from, held := 0, 0
	for at, r := range text {
		more := size(r)
		if held+more > n {
			out = append(out, text[from:at])
			from, held = at, 0
		}
		held += more
	}
	return append(out, text[from:])
}
