package resultfile

import (
	"encoding/hex"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// literal writes a value of one column as the engine's SQL takes it there and stores the same value.
type literal func(o *out, cell *dbselectv1.Cell)

// inexact follows a literal that may store another value than the row's.
func inexact(o *out, why string) {
	o.str(" /* Not exact: " + why + " */")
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
	case dbselectv1.Engine_ENGINE_SQLITE:
		return sqliteLiteral(dataType, plain)
	case dbselectv1.Engine_ENGINE_CLICKHOUSE:
		return clickHouseLiteral(column, plain)
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		switch dataType {
		case "datetime", "smalldatetime":
			return func(o *out, cell *dbselectv1.Cell) {
				text := cell.GetText()
				if shownDatetime.MatchString(text) {
					text = strings.Replace(text, " ", "T", 1)
				}
				sqlText(o, engine, text)
			}
		case "sql_variant":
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
	// mysqlDigits is how many digits MySQL and MariaDB show of a FLOAT, but where a table's page asks for the number.
	mysqlDigits = 6
	// largestFloat is the largest FLOAT as a page shows it, whose digits are past it, and largestDouble the same number.
	largestFloat  = "3.4028235e38"
	largestDouble = "3.4028234663852886e38"
)

func mysqlFloat(o *out, text string, page bool) {
	if strings.TrimPrefix(text, "-") == largestFloat {
		text = strings.Replace(text, largestFloat, largestDouble, 1)
	}
	o.str("'" + text + "'")
	mantissa, _, _ := strings.Cut(text, "e")
	if !page && len(strings.TrimLeft(strings.ReplaceAll(mantissa, ".", ""), "-0")) == mysqlDigits {
		inexact(o, "a result shows six digits of a FLOAT")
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
		if strings.Contains(text, "\x00") {
			// A statement ends at a zero byte.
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

// continued is what SQL Server's literals leave out: a backslash and the line break after it.
var continued = regexp.MustCompile(`\\\r?\n`)

// sqlServerChars is the longest text that SQL Server joins without one of its parts being NVARCHAR(MAX).
const sqlServerChars = 4000

func sqlServerText(o *out, text string) {
	breaks := continued.FindAllStringIndex(text, -1)
	whole := len(breaks) > 0 && len(utf16.Encode([]rune(text))) > sqlServerChars
	if whole {
		o.str("CONVERT(NVARCHAR(MAX), ")
	}
	from := 0
	for i := range len(breaks) + 1 {
		to := len(text)
		if i < len(breaks) {
			to = breaks[i][0] + 1
		}
		if i > 0 {
			o.str(" + ")
		}
		o.str("N'" + strings.ReplaceAll(text[from:to], "'", "''") + "'")
		if i == 0 && whole {
			o.str(")")
		}
		from = to
	}
}
