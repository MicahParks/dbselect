package oracle

import (
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

const typedCall = "(SELECT "

// typedJSON is a JSON column read and written with the types that JSON text has no words for: a date, a timestamp, an
// interval, a float, and bytes. A document that holds one is read EXTENDED, each such value an object of Oracle's, such as
// {"$oracleDate": …}, after a space, which no text of Oracle's begins with. Any other is read as it is shown: EXTENDED
// would take an object that is spelled so, as a document of MongoDB's is, for the type. One that holds both is read as it
// is shown, and its types are lost.
func typedJSON() *engine.DataColumn {
	return &engine.DataColumn{
		Type: engine.DataType{Kind: engine.KindJSON, Own: "JSON"}, Alone: true,
		Read: func(expr string) string {
			plain, extended := "JSON_SERIALIZE("+expr+" RETURNING CLOB)", "JSON_SERIALIZE("+expr+" RETURNING CLOB EXTENDED)"
			return "CASE WHEN SYS.DBMS_LOB.COMPARE(" + plain + ", " + extended + ") <> 0 AND NOT REGEXP_LIKE(" + plain + `, '"\$[A-Za-z]+":')` +
				" THEN TO_CLOB(' ' || " + extended + ") ELSE TO_CLOB(" + plain + ") END"
		},
		// Oracle takes JSON(v EXTENDED) and JSON(v) of one statement for the same, but not where the text differs.
		Write: func(param string) string {
			return "(SELECT CASE WHEN v LIKE ' %' THEN JSON(SUBSTR(v, 2) EXTENDED) ELSE JSON(v) END FROM " + typedCall + param + " AS v FROM SYS.DUAL))"
		},
		Show: func(value []byte) string { return strings.TrimPrefix(string(value), " ") },
	}
}
