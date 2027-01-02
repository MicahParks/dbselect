package resultfile

import (
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

var clickHouseName = strings.NewReplacer(`\`, `\\`, "`", "\\`")

// quoteIdent quotes a name as the engine's SQL does: in backticks on MySQL, MariaDB, and ClickHouse, brackets on
// SQL Server, double quotes elsewhere.
func quoteIdent(engine dbselectv1.Engine, name string) string {
	switch engine {
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
	case dbselectv1.Engine_ENGINE_CLICKHOUSE:
		return "`" + clickHouseName.Replace(name) + "`"
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB:
		return "`" + strings.ReplaceAll(name, "`", "``") + "`"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// shownDatetime is a datetime as a result shows it, which SQL Server reads by the login's language: as 3 April in
// 2026-03-04 12:00:00.000 where dates are day first. With a T for the space, every language reads it alike.
var shownDatetime = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(\.\d{3})?$`)

// sqlLiteral writes a value as a string literal of the engine's SQL, or as its literal of bytes where the value is those:
// MySQL, MariaDB, and ClickHouse take a backslash as an escape, and so does PostgreSQL with standard_conforming_strings
// off, which reads E'…' alike either way. SQL Server's Unicode literal is N'…'. Oracle's time with a zone is a TIMESTAMP
// literal, which no session's format changes.
func sqlLiteral(o *out, engine dbselectv1.Engine, column *dbselectv1.ResultColumn, text string) {
	dataType := strings.ToLower(column.GetDataType())
	if digits, ok := bytesOf(engine, column, text); ok && bytesLiteral(o, engine, dataType, digits) {
		return
	}
	switch engine {
	case dbselectv1.Engine_ENGINE_ORACLE:
		if strings.HasSuffix(dataType, " time zone") {
			o.str("TIMESTAMP ")
		}
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_CLICKHOUSE:
		text = strings.ReplaceAll(text, `\`, `\\`)
	case dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_COCKROACHDB:
		if strings.Contains(text, `\`) {
			o.str("E")
			text = strings.ReplaceAll(text, `\`, `\\`)
		}
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		if (dataType == "datetime" || dataType == "smalldatetime") && shownDatetime.MatchString(text) {
			text = strings.Replace(text, " ", "T", 1)
		}
		o.str("N")
	}
	o.str("'")
	o.str(strings.ReplaceAll(text, "'", "''"))
	o.str("'")
}
