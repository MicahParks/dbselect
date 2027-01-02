package sqlserver

import (
	"database/sql"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

const (
	// half is a text whose � is not the server's, and mayHalf one whose � may be.
	half    = "a � in it is half of a character, which is stored as U+FFFD"
	mayHalf = "a � in it may be half of a character, which is stored as U+FFFD"
)

// inexact is why a value that go-mssqldb hands over is stored as another where its text is written back.
func inexact(v any, _ *sql.ColumnType) string {
	if text, ok := v.(string); ok && strings.Contains(text, sqldb.Replaced) {
		return mayHalf
	}
	return ""
}

// heldReplaced counts the U+FFFD that a column holds.
func heldReplaced(c *dbselectv1.ResultColumn) string {
	text := "CONVERT(NVARCHAR(MAX), " + quote(c.GetName()) + ")"
	return "(DATALENGTH(" + text + ") - DATALENGTH(REPLACE(" + text + " COLLATE Latin1_General_BIN2, NCHAR(65533), N''))) / 2"
}
