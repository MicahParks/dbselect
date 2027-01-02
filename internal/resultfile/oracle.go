package resultfile

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

const (
	// oracleBytes is the most bytes a literal of Oracle's SQL holds, and oracleChars of text. oracleLine is how many a line
	// of a script does: SQL*Plus reads none of more than 2,499 characters.
	oracleBytes = 2000
	oracleChars = 4000
	oracleLine  = 1000
	// oracleLongest is the most bytes a variable of PL/SQL's holds that is no LOB, the only one a LONG takes.
	oracleLongest = 32767
)

var (
	oracleNumber = regexp.MustCompile(`^-?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)
	oracleDate   = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)
	// oracleFile is a BFILE as a result shows it, the expression that makes one.
	oracleFile = regexp.MustCompile(`^bfilename\('[^']*', '[^']*'\)$`)
)

const vectorFormat = "the vector's own format is not known"

// oracleType is a type's name without its parameters, and what of a text makes a value of it.
func oracleType(dataType string) (base, before, after string) {
	base, _, _ = strings.Cut(dataType, "(")
	base = strings.TrimSpace(base)
	switch base {
	case "xmltype":
		return base, "XMLTYPE(", ")"
	case "json":
		return base, "JSON(", " EXTENDED)"
	}
	return base, "", ""
}

// oracleVector reports a vector of a column that says no format, which a text alone does not tell.
func oracleVector(dataType string) bool {
	base, inside, _ := strings.Cut(dataType, "(")
	_, format, _ := strings.Cut(strings.TrimSuffix(inside, ")"), ",")
	format, _, _ = strings.Cut(format, ",")
	format = strings.TrimSpace(format)
	return strings.TrimSpace(base) == "vector" && (format == "" || format == "*")
}

// oracleLiteral writes a date, a time, and a number as literals that no session's formats change.
func oracleLiteral(column *dbselectv1.ResultColumn, plain literal) literal {
	dataType := strings.ToLower(column.GetDataType())
	base, before, after := oracleType(dataType)
	switch {
	case base == "number" || base == "float" || base == "integer":
		return func(o *out, cell *dbselectv1.Cell) {
			if text := cell.GetText(); oracleNumber.MatchString(text) {
				o.str(text)
				return
			}
			plain(o, cell)
		}
	case base == "bfile":
		return func(o *out, cell *dbselectv1.Cell) {
			if text := cell.GetText(); oracleFile.MatchString(text) {
				o.str(text)
				return
			}
			plain(o, cell)
		}
	case base == "binary_float" || base == "binary_double":
		return func(o *out, cell *dbselectv1.Cell) { oracleFloat(o, base, cell.GetText()) }
	case base == "date" || strings.HasPrefix(base, "timestamp"):
		return func(o *out, cell *dbselectv1.Cell) {
			text := cell.GetText()
			switch {
			case strings.HasPrefix(text, "-") && !strings.HasSuffix(dataType, " time zone"):
				o.str("TO_TIMESTAMP('" + text + "', 'SYYYY-MM-DD HH24:MI:SSXFF')")
			case oracleDate.MatchString(text):
				o.str("DATE '" + text + "'")
			default:
				o.str("TIMESTAMP '" + text + "'")
			}
		}
	}
	format := oracleVector(dataType)
	return func(o *out, cell *dbselectv1.Cell) {
		text := cell.GetText()
		if _, ok := bytesOf(dbselectv1.Engine_ENGINE_ORACLE, column, text); ok {
			plain(o, cell)
			return
		}
		o.str(before)
		oracleText(o, base, text)
		o.str(after)
		if format {
			inexact(o, vectorFormat)
		}
	}
}

func oracleFloat(o *out, base, text string) {
	sign, size := "", strings.TrimPrefix(text, "-")
	if size != text {
		sign = "-"
	}
	constant := map[string]string{"nan": "_NAN", "inf": "_INFINITY", "+inf": "_INFINITY", "infinity": "_INFINITY"}[strings.ToLower(size)]
	switch {
	case constant != "":
		o.str(sign + strings.ToUpper(base) + constant)
	case oracleNumber.MatchString(text):
		o.str(text + map[string]string{"binary_float": "f", "binary_double": "d"}[base])
	default:
		sqlText(o, dbselectv1.Engine_ENGINE_ORACLE, text)
	}
}

// oracleText writes a text as one literal, or as the CLOB that several make.
func oracleText(o *out, base, text string) {
	if text == "" && (base == "clob" || base == "nclob") {
		// '' is NULL.
		o.str("EMPTY_CLOB()")
		return
	}
	cut := textPieces(text, oracleChars, utf8.RuneLen)
	if len(cut) == 1 {
		sqlText(o, dbselectv1.Engine_ENGINE_ORACLE, text)
		return
	}
	as := "TO_CLOB("
	if base == "nclob" {
		as = "TO_NCLOB("
	}
	o.str(as)
	for i, piece := range cut {
		if i > 0 {
			o.str(" || ")
		}
		sqlText(o, dbselectv1.Engine_ENGINE_ORACLE, piece)
		if i == 0 {
			o.str(")")
		}
	}
}

// oracleHeld is a cell that no literal of Oracle's SQL holds, which a row's INSERT takes from a variable of a block.
type oracleHeld struct {
	// name is the variable, empty for a cell that a block holds neither, and as its type.
	name, as string
	// value is what the INSERT names: the variable, or a call that makes a value of it.
	value string
	// fill are the block's statements that fill the variable.
	fill []string
}

// oracleHolds are a row's cells of that kind, each by its column.
func oracleHolds(columns []*dbselectv1.ResultColumn, cells []*dbselectv1.Cell) map[int]oracleHeld {
	var out map[int]oracleHeld
	counts := map[string]int{}
	name := func(as string) string {
		counts[as]++
		return as + strconv.Itoa(counts[as])
	}
	for i, column := range columns {
		text, null, _ := value(cells, i)
		if null || len(text) <= oracleChars {
			continue
		}
		if held, ok := oracleHold(column, text, name); ok {
			if out == nil {
				out = map[int]oracleHeld{}
			}
			out[i] = held
		}
	}
	return out
}

func oracleHold(column *dbselectv1.ResultColumn, text string, name func(string) string) (oracleHeld, bool) {
	base, before, after := oracleType(strings.ToLower(column.GetDataType()))
	tooLong := oracleHeld{value: "NULL /* Not exact: no statement holds a " + strings.ToUpper(base) + " of more than 32,767 bytes */"}
	digits, isBytes := bytesOf(dbselectv1.Engine_ENGINE_ORACLE, column, text)
	switch {
	case isBytes && len(digits) <= 2*oracleBytes:
		return oracleHeld{}, false
	case isBytes && base == "blob":
		held := oracleHeld{name: name("bytes"), as: "BLOB"}
		held.value = held.name
		held.fill = []string{"DBMS_LOB.CREATETEMPORARY(" + held.name + ", TRUE);"}
		for _, piece := range pieces(digits, oracleLine) {
			held.fill = append(held.fill, "DBMS_LOB.WRITEAPPEND("+held.name+", "+strconv.Itoa(len(piece)/2)+", HEXTORAW('"+piece+"'));")
		}
		return held, true
	case isBytes && len(digits) > 2*oracleLongest:
		return tooLong, true
	case isBytes:
		held := oracleHeld{name: name("bytes"), as: "RAW(" + strconv.Itoa(oracleLongest) + ")"}
		held.value = held.name
		for _, piece := range pieces(digits, oracleLine) {
			held.fill = append(held.fill, held.name+" := UTL_RAW.CONCAT("+held.name+", HEXTORAW('"+piece+"'));")
		}
		return held, true
	}
	as := "CLOB"
	switch base {
	case "nclob":
		as = "NCLOB"
	case "long", "varchar2", "nvarchar2", "char", "nchar":
		if len(text) > oracleLongest {
			return tooLong, true
		}
		as = "VARCHAR2(" + strconv.Itoa(oracleLongest) + ")"
	}
	held := oracleHeld{name: name("text"), as: as}
	held.value = before + held.name + after
	if oracleVector(strings.ToLower(column.GetDataType())) {
		held.value += " /* Not exact: " + vectorFormat + " */"
	}
	for _, piece := range textPieces(text, oracleLine, utf8.RuneLen) {
		held.fill = append(held.fill, held.name+" := "+held.name+" || '"+strings.ReplaceAll(piece, "'", "''")+"';")
	}
	return held, true
}

// oracleBlock writes the head of a PL/SQL block that holds such cells, which the row's INSERT and its END follow.
func oracleBlock(o *out, held map[int]oracleHeld) bool {
	at := slices.Sorted(maps.Keys(held))
	at = slices.DeleteFunc(at, func(i int) bool { return held[i].name == "" })
	if len(at) == 0 {
		return false
	}
	o.str("DECLARE\n")
	for _, i := range at {
		o.str("  " + held[i].name + " " + held[i].as + ";\n")
	}
	o.str("BEGIN\n")
	for _, i := range at {
		for _, line := range held[i].fill {
			o.str("  " + line + "\n")
		}
	}
	o.str("  ")
	return true
}
