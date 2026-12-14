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

func TestStopAt(t *testing.T) {
	const read, write = "SELECT * FROM t", "UPDATE t SET a = 1 RETURNING a"
	writes := func(sql string) bool { return sql == write }
	tests := map[string]struct {
		params ExecParams
		sql    string
		want   int
	}{
		"a read stops at the rows kept":          {params: ExecParams{MaxRows: 100, MayWrite: writes}, sql: read, want: 100},
		"a write is read to its end":             {params: ExecParams{MaxRows: 100, MayWrite: writes}, sql: write},
		"a statement no one classified is too":   {params: ExecParams{MaxRows: 100}, sql: read},
		"a read that counts all is too":          {params: ExecParams{MaxRows: 100, CountAll: true, MayWrite: writes}, sql: read},
		"a run that keeps no rows has no stop":   {params: ExecParams{MayWrite: writes}, sql: read},
		"a count limit stops a read":             {params: ExecParams{MaxRows: 100, CountLimit: 500, MayWrite: writes}, sql: read, want: 500},
		"a count limit stops a write":            {params: ExecParams{MaxRows: 100, CountLimit: 500, MayWrite: writes}, sql: write, want: 500},
		"a count limit stops a count of all":     {params: ExecParams{MaxRows: 100, CountLimit: 500, CountAll: true, MayWrite: writes}, sql: read, want: 500},
		"the syntax classifies where no one did": {params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.PostgreSQL), sql: read, want: 100},
		"the syntax sees a write":                {params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.PostgreSQL), sql: write},
		"the syntax leaves a classifier":         {params: ExecParams{MaxRows: 100, MayWrite: func(string) bool { return true }}.WithSyntax(sqlsplit.PostgreSQL), sql: read},
		"a read that locks its rows is read to its end": {
			params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.PostgreSQL), sql: "SELECT * FROM t WHERE a > 1 FOR SHARE",
		},
		"a read that locks them by a key is too": {
			params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.PostgreSQL), sql: "select * from t for key share skip locked",
		},
		"a read with a lock hint is too": {
			params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.TSQL), sql: "SELECT * FROM t WITH (updlock, holdlock)",
		},
		"a lock's word in a string and a comment is none": {
			params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.PostgreSQL), sql: "SELECT 'FOR SHARE' FROM t -- holdlock", want: 100,
		},
		"a read that skips locks stops": {
			params: ExecParams{MaxRows: 100}.WithSyntax(sqlsplit.TSQL), sql: "SELECT * FROM t WITH (NOLOCK)", want: 100,
		},
		"a count limit stops a read that locks its rows": {
			params: ExecParams{MaxRows: 100, CountLimit: 500}.WithSyntax(sqlsplit.PostgreSQL), sql: "SELECT * FROM t FOR SHARE", want: 500,
		},
		"a classifier of its own sees no lock": {
			params: ExecParams{MaxRows: 100, MayWrite: writes}, sql: "SELECT * FROM t FOR SHARE", want: 100,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tc.params.StopAt(tc.sql); got != tc.want {
				t.Errorf("StopAt(%q) = %d, want %d", tc.sql, got, tc.want)
			}
		})
	}
}
