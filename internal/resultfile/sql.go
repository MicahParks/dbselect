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

// languageless are the types of SQL Server's whose text every language reads alike: all of a time but datetime,
// smalldatetime, and the types of a database's own that are made from them.
var languageless = regexp.MustCompile(`^(date|time|datetime2|datetimeoffset)(\(\d\))?$`)

// shownDatetime is a datetime as a result shows it, which SQL Server reads by the login's language: as 3 April in
// 2026-03-04 12:00:00.000 where dates are day first. With a T for the space, every language reads it alike.
var shownDatetime = regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d(\.\d{3})?$`)

// sqlText writes a text as a string literal of the engine's SQL: MySQL, MariaDB, and ClickHouse take a backslash as an
// escape, and so does PostgreSQL with standard_conforming_strings off, which reads E'…' alike either way. SQL Server's
// Unicode literal is N'…'.
func sqlText(o *out, engine dbselectv1.Engine, text string) {
	switch engine {
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB, dbselectv1.Engine_ENGINE_CLICKHOUSE:
		// A client may end the statement at a zero byte.
		text = strings.ReplaceAll(escapedText(text), "\x00", `\0`)
	case dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_COCKROACHDB:
		if strings.ContainsAny(text, "\\\r") {
			o.str("E")
			text = escapedText(text)
		}
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		o.str(sqlServerText(text))
		return
	}
	o.str("'")
	o.str(strings.ReplaceAll(text, "'", "''"))
	o.str("'")
}

// escapedText writes backslashes twice, and as escapes the line breaks of a text with a carriage return, which an editor
// that the statement is pasted into leaves out.
func escapedText(text string) string {
	text = strings.ReplaceAll(text, `\`, `\\`)
	if strings.Contains(text, "\r") {
		text = strings.NewReplacer("\r", `\r`, "\n", `\n`).Replace(text)
	}
	return text
}
