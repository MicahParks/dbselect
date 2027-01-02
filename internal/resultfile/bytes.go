package resultfile

import (
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	// oracleBytes is the most bytes a literal of Oracle's SQL holds, and oracleLine how many a line of a script does:
	// SQL*Plus reads none of more than 2,499 characters.
	oracleBytes = 2000
	oracleLine  = 1000
	// firebirdBytes is how many bytes a literal of Firebird's is given, which holds 65,535 characters.
	firebirdBytes = 30000
)

// clickHouseText are the types of ClickHouse's whose values are text or bytes.
var clickHouseText = regexp.MustCompile(`^(lowcardinality\()?(nullable\()?(string|fixedstring\(\d+\))\)*$`)

// bytesOf is the hex of a value that is bytes, which a result shows as \x and their hex. The column's type says so where
// it can. It cannot in SQLite, where any column holds bytes beside text; in ClickHouse, whose String shows what is no
// UTF-8 as bytes; of a BLOB of Firebird's with a type of its owner's; and in the types of SQL Server's that are no bytes
// by name.
func bytesOf(engine dbselectv1.Engine, column *dbselectv1.ResultColumn, text string) (string, bool) {
	digits, ok := strings.CutPrefix(text, `\x`)
	if !ok || strings.Trim(digits, "0123456789abcdefABCDEF") != "" {
		return "", false
	}
	category := column.GetCategory()
	if category == dbselectv1.TypeCategory_TYPE_CATEGORY_BINARY {
		return digits, true
	}
	if len(digits)%2 != 0 || strings.ContainsAny(digits, "ABCDEF") {
		return "", false
	}
	dataType := strings.ToLower(column.GetDataType())
	switch engine {
	case dbselectv1.Engine_ENGINE_SQLITE:
		return digits, true
	case dbselectv1.Engine_ENGINE_FILES, dbselectv1.Engine_ENGINE_ACCESS, dbselectv1.Engine_ENGINE_ACROSS:
		return digits, category != dbselectv1.TypeCategory_TYPE_CATEGORY_TEXT
	case dbselectv1.Engine_ENGINE_FIREBIRD:
		return digits, category == dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER && strings.HasPrefix(dataType, "blob")
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		return digits, dataType == "sql_variant" || dataType == "hierarchyid" || dataType == "geometry" || dataType == "geography"
	case dbselectv1.Engine_ENGINE_CLICKHOUSE:
		if clickHouseText.MatchString(dataType) {
			value, err := hex.DecodeString(digits)
			return digits, err == nil && !utf8.Valid(value)
		}
	}
	return "", false
}

// bytesLiteral writes bytes as the engine's own literal of them, and is false where it has none but the text that a result
// shows, as PostgreSQL has.
func bytesLiteral(o *out, engine dbselectv1.Engine, dataType, digits string) bool {
	// MariaDB compares a BIT with x'01' as the number 0, and with 0x01 as the number 1.
	mysql := engine == dbselectv1.Engine_ENGINE_MYSQL || engine == dbselectv1.Engine_ENGINE_MARIADB
	if mysql && strings.HasPrefix(dataType, "bit") {
		o.str("0x")
		o.str(digits)
		return true
	}
	switch engine {
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_SQLITE,
		dbselectv1.Engine_ENGINE_FILES, dbselectv1.Engine_ENGINE_ACCESS, dbselectv1.Engine_ENGINE_ACROSS:
		o.str("x'")
		o.str(digits)
		o.str("'")
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		o.str("0x")
		o.str(digits)
	case dbselectv1.Engine_ENGINE_ORACLE:
		if digits == "" && dataType == "blob" {
			// HEXTORAW('') is NULL, as an empty RAW is.
			o.str("EMPTY_BLOB()")
			return true
		}
		o.str("HEXTORAW('")
		o.str(strings.Join(pieces(digits, oracleLine), "' ||\n    '"))
		o.str("')")
	case dbselectv1.Engine_ENGINE_FIREBIRD:
		cut := pieces(digits, firebirdBytes)
		if len(cut) == 1 {
			o.str("x'")
			o.str(digits)
			o.str("'")
			return true
		}
		o.str("CAST(x'")
		o.str(cut[0])
		o.str("' AS BLOB SUB_TYPE BINARY)")
		for _, piece := range cut[1:] {
			o.str(" || x'")
			o.str(piece)
			o.str("'")
		}
	case dbselectv1.Engine_ENGINE_TRINO:
		// A sketch's type takes its bytes by a cast alone.
		cast := dataType != "" && dataType != "varbinary"
		if cast {
			o.str("CAST(")
		}
		o.str("X'")
		o.str(digits)
		o.str("'")
		if cast {
			o.str(" AS " + dataType + ")")
		}
	case dbselectv1.Engine_ENGINE_CLICKHOUSE:
		o.str("unhex('")
		o.str(digits)
		o.str("')")
	default:
		return false
	}
	return true
}

// pieces cuts hex into that of n bytes each, the last of what is left.
func pieces(digits string, n int) []string {
	var out []string
	for len(digits) > 2*n {
		out, digits = append(out, digits[:2*n]), digits[2*n:]
	}
	return append(out, digits)
}

// oracleLong are the cells of a row whose bytes no literal of Oracle's SQL holds, each by the variable of a block that the
// row's INSERT takes it from.
func oracleLong(engine dbselectv1.Engine, columns []*dbselectv1.ResultColumn, cells []*dbselectv1.Cell) map[int]string {
	if engine != dbselectv1.Engine_ENGINE_ORACLE {
		return nil
	}
	var out map[int]string
	for i, column := range columns {
		text, null, _ := value(cells, i)
		if null || len(text) <= len(`\x`)+2*oracleBytes {
			continue
		}
		if _, ok := bytesOf(engine, column, text); ok {
			if out == nil {
				out = map[int]string{}
			}
			out[i] = "bytes" + strconv.Itoa(len(out)+1)
		}
	}
	return out
}

// oracleBlock writes the head of a PL/SQL block that holds such cells, which the row's INSERT and its END follow.
func oracleBlock(o *out, long map[int]string, cells []*dbselectv1.Cell) {
	o.str("DECLARE\n")
	for i := range cells {
		if name := long[i]; name != "" {
			o.str("  " + name + " BLOB;\n")
		}
	}
	o.str("BEGIN\n")
	for i := range cells {
		name := long[i]
		if name == "" {
			continue
		}
		o.str("  DBMS_LOB.CREATETEMPORARY(" + name + ", TRUE);\n")
		text, _, _ := value(cells, i)
		for _, piece := range pieces(text[len(`\x`):], oracleLine) {
			o.str("  DBMS_LOB.WRITEAPPEND(" + name + ", " + strconv.Itoa(len(piece)/2) + ", HEXTORAW('")
			o.str(piece)
			o.str("'));\n")
		}
	}
	o.str("  ")
}
