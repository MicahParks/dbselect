package resultfile

import (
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

// sqlLiteral writes a value as a string literal of the engine's SQL: MySQL, MariaDB, and ClickHouse take a
// backslash as an escape, and SQL Server's Unicode literal is N'…'.
func sqlLiteral(o *out, engine dbselectv1.Engine, text string) {
	switch engine {
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_CLICKHOUSE:
		text = strings.ReplaceAll(text, `\`, `\\`)
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		o.str("N")
	}
	o.str("'")
	o.str(strings.ReplaceAll(text, "'", "''"))
	o.str("'")
}
