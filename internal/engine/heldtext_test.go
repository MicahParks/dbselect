package engine

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestRunsAlone(t *testing.T) {
	tests := map[string]struct {
		sql     string
		syntax  sqlsplit.Syntax
		refused string
	}{
		"a view":                            {sql: "CREATE VIEW v AS SELECT 1 AS a", syntax: sqlsplit.PostgreSQL},
		"a view and a statement":            {sql: "CREATE VIEW v AS SELECT 1 AS a; DROP TABLE t", syntax: sqlsplit.PostgreSQL, refused: "it holds 2 statements"},
		"a view and a command":              {sql: `CREATE VIEW v AS SELECT 1 AS a \! touch x`, syntax: sqlsplit.PostgreSQL, refused: "a command of the database's own client"},
		"a MySQL trigger whose body is IF":  {sql: "CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW IF FALSE THEN SET NEW.a = 1;\nEND IF", syntax: sqlsplit.MySQL},
		"a MySQL trigger and a command":     {sql: `CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET NEW.a = 1 \! touch x`, syntax: sqlsplit.MySQL, refused: "a command of the database's own client"},
		"a MySQL column in a comment":       {sql: "ALTER TABLE t MODIFY a int /*!80023 INVISIBLE */ COMMENT 'b', ADD FULLTEXT INDEX (b) /*!50100 WITH PARSER `ngram` */", syntax: sqlsplit.MySQL},
		"a MySQL statement in a comment":    {sql: "ALTER TABLE t MODIFY a int /*! ; DROP TABLE t */", syntax: sqlsplit.MySQL, refused: "a comment in it may hold code"},
		"a MySQL view named for a trigger":  {sql: "CREATE VIEW `trigger` AS SELECT 1 AS a; DROP TABLE t", syntax: sqlsplit.MySQL, refused: "it holds 2 statements"},
		"two statements of a T-SQL batch":   {sql: "DECLARE @sql nvarchar(max) = N'';\nEXEC (@sql)", syntax: sqlsplit.TSQL},
		"a block of Oracle's with two ends": {sql: "BEGIN\n  EXECUTE IMMEDIATE 'DROP TABLE t';\nEND;", syntax: sqlsplit.Oracle},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			err := runsAlone([]Statement{DDL(tt.sql)}, tt.syntax)
			if (err == nil) != (tt.refused == "") || err != nil && !strings.Contains(err.Error(), tt.refused) {
				t.Errorf("got %v, want %q", err, tt.refused)
			}
		})
	}
}
