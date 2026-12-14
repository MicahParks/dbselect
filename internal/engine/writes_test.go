package engine

import (
	"errors"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestMayWrite(t *testing.T) {
	tests := map[string]struct {
		sql    string
		syntax sqlsplit.Syntax
		want   bool
	}{
		"a select":                      {sql: "SELECT * FROM t WHERE note = 'delete me'", syntax: sqlsplit.PostgreSQL},
		"a comment that names a write":  {sql: "/* UPDATE t */ SELECT 1 -- DROP TABLE t", syntax: sqlsplit.PostgreSQL},
		"a quoted name":                 {sql: `SELECT "update" FROM t`, syntax: sqlsplit.PostgreSQL},
		"a read CTE":                    {sql: "WITH a AS (SELECT 1) SELECT * FROM a", syntax: sqlsplit.PostgreSQL},
		"a CTE that deletes":            {sql: "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", syntax: sqlsplit.PostgreSQL, want: true},
		"a select into a table":         {sql: "SELECT * INTO copy FROM t", syntax: sqlsplit.TSQL, want: true},
		"an update":                     {sql: "update t set a = 1", syntax: sqlsplit.MySQL, want: true},
		"an explain":                    {sql: "EXPLAIN DELETE FROM t", syntax: sqlsplit.PostgreSQL},
		"an explain analyze of a read":  {sql: "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM t", syntax: sqlsplit.PostgreSQL},
		"an explain analyze of a write": {sql: "EXPLAIN ANALYZE DELETE FROM t", syntax: sqlsplit.PostgreSQL, want: true},
		"a batch that writes later":     {sql: "DECLARE @n int = 1\nUPDATE t SET a = @n", syntax: sqlsplit.TSQL, want: true},
		"a procedure":                   {sql: "CALL refresh()", syntax: sqlsplit.MySQL, want: true},
		"a show":                        {sql: "SHOW TABLES", syntax: sqlsplit.MySQL},
		"a transaction's end":           {sql: "COMMIT", syntax: sqlsplit.PostgreSQL},
		"ddl":                           {sql: "CREATE INDEX i ON t (a)", syntax: sqlsplit.PostgreSQL, want: true},
		"a select for update":           {sql: "SELECT * FROM t FOR UPDATE", syntax: sqlsplit.PostgreSQL, want: true},
		"nothing":                       {sql: "-- nothing", syntax: sqlsplit.PostgreSQL},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := MayWrite(tc.sql, tc.syntax); got != tc.want {
				t.Errorf("MayWrite(%q) = %v, want %v", tc.sql, got, tc.want)
			}
		})
	}
}

func TestPickConfirmWrites(t *testing.T) {
	tests := map[string]struct {
		sql     string
		confirm bool
		refused int
	}{
		"reads alone run":             {sql: "SELECT 1; SELECT 2", confirm: true},
		"a write is refused":          {sql: "SELECT 1; DELETE FROM t", confirm: true, refused: 1},
		"unconfirmed connections run": {sql: "DELETE FROM t"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			p := ExecParams{SQL: tc.sql, ConfirmWrites: tc.confirm}
			_, err := p.Statements(sqlsplit.PostgreSQL)
			var refusal *WritesNeedConfirming
			switch {
			case tc.refused == 0 && err != nil:
				t.Fatalf("Statements: %v", err)
			case tc.refused > 0 && !errors.As(err, &refusal):
				t.Fatalf("Statements = %v, want a WritesNeedConfirming", err)
			case tc.refused > 0 && len(refusal.Statements) != tc.refused:
				t.Errorf("refused %d statements, want %d", len(refusal.Statements), tc.refused)
			}
		})
	}
}
