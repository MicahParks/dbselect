package engine

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestMayWrite(t *testing.T) {
	tests := map[string]struct {
		sql    string
		syntax sqlsplit.Syntax
		want   bool
	}{
		"a select":                         {sql: "SELECT * FROM t WHERE note = 'delete me'", syntax: sqlsplit.PostgreSQL},
		"a comment that names a write":     {sql: "/* UPDATE t */ SELECT 1 -- DROP TABLE t", syntax: sqlsplit.PostgreSQL},
		"a quoted name":                    {sql: `SELECT "update" FROM t`, syntax: sqlsplit.PostgreSQL},
		"a read CTE":                       {sql: "WITH a AS (SELECT 1) SELECT * FROM a", syntax: sqlsplit.PostgreSQL},
		"a CTE that deletes":               {sql: "WITH d AS (DELETE FROM t RETURNING *) SELECT * FROM d", syntax: sqlsplit.PostgreSQL, want: true},
		"a select into a table":            {sql: "SELECT * INTO copy FROM t", syntax: sqlsplit.TSQL, want: true},
		"an update":                        {sql: "update t set a = 1", syntax: sqlsplit.MySQL, want: true},
		"an explain":                       {sql: "EXPLAIN DELETE FROM t", syntax: sqlsplit.PostgreSQL},
		"an explain analyze of a read":     {sql: "EXPLAIN (ANALYZE, BUFFERS) SELECT * FROM t", syntax: sqlsplit.PostgreSQL},
		"an explain analyze of a write":    {sql: "EXPLAIN ANALYZE DELETE FROM t", syntax: sqlsplit.PostgreSQL, want: true},
		"a batch that writes later":        {sql: "DECLARE @n int = 1\nUPDATE t SET a = @n", syntax: sqlsplit.TSQL, want: true},
		"a procedure":                      {sql: "CALL refresh()", syntax: sqlsplit.MySQL, want: true},
		"a show":                           {sql: "SHOW TABLES", syntax: sqlsplit.MySQL},
		"a transaction's end":              {sql: "COMMIT", syntax: sqlsplit.PostgreSQL},
		"ddl":                              {sql: "CREATE INDEX i ON t (a)", syntax: sqlsplit.PostgreSQL, want: true},
		"a select for update":              {sql: "SELECT * FROM t FOR UPDATE", syntax: sqlsplit.PostgreSQL, want: true},
		"nothing":                          {sql: "-- nothing", syntax: sqlsplit.PostgreSQL},
		"code in a comment":                {sql: "SELECT 1 /*!50000 INTO OUTFILE '/tmp/x' */", syntax: sqlsplit.MySQL, want: true},
		"MariaDB's code in a comment":      {sql: "SELECT 1 /*M!100000 INTO OUTFILE '/tmp/x' */", syntax: sqlsplit.MySQL, want: true},
		"two minuses that are no comment":  {sql: "SELECT 1--1 INTO OUTFILE '/tmp/x'", syntax: sqlsplit.MySQL, want: true},
		"a comment of MySQL's":             {sql: "SELECT '/*! x */' -- /*! x */\n/* !x */ # --x", syntax: sqlsplit.MySQL},
		"a PostgreSQL comment":             {sql: "SELECT 1 /*! INTO copy */", syntax: sqlsplit.PostgreSQL},
		"an explain analyse of a write":    {sql: "EXPLAIN ANALYSE DELETE FROM t", syntax: sqlsplit.PostgreSQL, want: true},
		"an explain analyse of options":    {sql: "EXPLAIN (ANALYSE, BUFFERS) DELETE FROM t", syntax: sqlsplit.PostgreSQL, want: true},
		"an explain of a refresh":          {sql: "EXPLAIN ANALYZE REFRESH MATERIALIZED VIEW v", syntax: sqlsplit.PostgreSQL, want: true},
		"a write past an escape string":    {sql: `WITH a AS (SELECT E'it\'s'), d AS (DELETE FROM t RETURNING 1) SELECT 'x'`, syntax: sqlsplit.PostgreSQL, want: true},
		"an escape string":                 {sql: `SELECT E'it\' DELETE FROM t'`, syntax: sqlsplit.PostgreSQL},
		"a write past a name with $$":      {sql: "WITH a$$ AS (DELETE FROM t RETURNING 1) SELECT 1 AS b$$", syntax: sqlsplit.PostgreSQL, want: true},
		"a write past a q string":          {sql: "WITH FUNCTION f RETURN NUMBER IS BEGIN x := q'[it's]'; DELETE FROM t; RETURN 1; END; SELECT f, 'x' FROM dual", syntax: sqlsplit.Oracle, want: true},
		"a write past Firebird's":          {sql: "WITH a AS (SELECT q'[it's]' FROM t) UPDATE t SET a = 'x'", syntax: sqlsplit.Firebird, want: true},
		"a batch that restores":            {sql: "SET NOCOUNT ON RESTORE DATABASE x FROM DISK = 'x'", syntax: sqlsplit.TSQL, want: true},
		"a batch that backs up":            {sql: "USE x BACKUP DATABASE x TO DISK = 'x'", syntax: sqlsplit.TSQL, want: true},
		"a batch that checks":              {sql: "USE x DBCC SHRINKDATABASE (x)", syntax: sqlsplit.TSQL, want: true},
		"a batch that denies":              {sql: "SET NOCOUNT ON DENY SELECT ON t TO u", syntax: sqlsplit.TSQL, want: true},
		"a batch that turns a trigger off": {sql: "SET NOCOUNT ON DISABLE TRIGGER g ON t", syntax: sqlsplit.TSQL, want: true},
		"a batch that turns a trigger on":  {sql: "USE x ENABLE TRIGGER g ON t", syntax: sqlsplit.TSQL, want: true},
		"a batch that ends the server":     {sql: "SELECT 1 SHUTDOWN WITH NOWAIT", syntax: sqlsplit.TSQL, want: true},
		"a batch that reconfigures":        {sql: "SET NOCOUNT ON RECONFIGURE", syntax: sqlsplit.TSQL, want: true},
		"a batch that writes text":         {sql: "DECLARE @p binary(16) WRITETEXT t.a @p 'x'", syntax: sqlsplit.TSQL, want: true},
		"a batch that updates text":        {sql: "DECLARE @p binary(16) UPDATETEXT t.a @p 0 0 'x'", syntax: sqlsplit.TSQL, want: true},
		"a query of another server":        {sql: "SELECT * FROM OPENQUERY(far, 'DELETE FROM t')", syntax: sqlsplit.TSQL, want: true},
		"a batch that only sets":           {sql: "SET NOCOUNT ON SELECT enable, disable FROM t", syntax: sqlsplit.TSQL},
		"columns named as T-SQL's words":   {sql: "SELECT backup, restore FROM t", syntax: sqlsplit.PostgreSQL},
		"MariaDB's setting for a write":    {sql: "SET STATEMENT max_statement_time = 1 FOR REPLACE t VALUES (1)", syntax: sqlsplit.MySQL, want: true},
		"MariaDB's program":                {sql: "BEGIN NOT ATOMIC REPLACE t VALUES (1); END", syntax: sqlsplit.MySQL, want: true},
		"a password":                       {sql: "SET PASSWORD FOR u = 'x'", syntax: sqlsplit.MySQL, want: true},
		"a setting of the session":         {sql: "SET sql_mode = ''", syntax: sqlsplit.MySQL},
		"an option of EXPLAIN in quotes":   {sql: `EXPLAIN ("analyze") DELETE FROM t`, syntax: sqlsplit.PostgreSQL, want: true},
		"a write an escape string hides":   {sql: "SELECT E'a'\n'\\'' INTO b --'", syntax: sqlsplit.PostgreSQL, want: true},
		"a transaction begun":              {sql: "START TRANSACTION READ WRITE", syntax: sqlsplit.MySQL},
		"replication begun":                {sql: "START REPLICA", syntax: sqlsplit.MySQL, want: true},
		"a prepared transaction's commit":  {sql: "COMMIT PREPARED 'x'", syntax: sqlsplit.PostgreSQL, want: true},
		"a server's setting after another": {sql: "SET SESSION a = 1, GLOBAL b = 2", syntax: sqlsplit.MySQL, want: true},
		"a default role":                   {sql: "SET DEFAULT ROLE ALL TO u", syntax: sqlsplit.MySQL, want: true},
		"T-SQL's statistics":               {sql: "SET STATISTICS IO ON SELECT 1", syntax: sqlsplit.TSQL},
		"a Firebird sequence set":          {sql: "SET GENERATOR g TO 5", syntax: sqlsplit.Firebird, want: true},
		"a PL/SQL block that calls":        {sql: "BEGIN tidy(1); END;", syntax: sqlsplit.Oracle, want: true},
		"a PL/SQL block that declares":     {sql: "DECLARE n NUMBER; BEGIN tidy(n); END;", syntax: sqlsplit.Oracle, want: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := MayWrite(tc.sql, tc.syntax); got != tc.want {
				t.Errorf("MayWrite(%q) = %v, want %v", tc.sql, got, tc.want)
			}
		})
	}
}

func TestOnlyReads(t *testing.T) {
	tests := map[string]struct {
		sql    string
		syntax sqlsplit.Syntax
		want   bool
	}{
		"a select":                {sql: "SELECT 1", syntax: sqlsplit.PostgreSQL, want: true},
		"a select in parentheses": {sql: "((SELECT 1) UNION (SELECT 2))", syntax: sqlsplit.PostgreSQL, want: true},
		"a comment first":         {sql: "-- all\n/* of */ table t", syntax: sqlsplit.PostgreSQL, want: true},
		"a CTE":                   {sql: "WITH a AS (SELECT 1) SELECT * FROM a", syntax: sqlsplit.TSQL, want: true},
		"a show":                  {sql: "SHOW TABLES", syntax: sqlsplit.MySQL, want: true},
		"an explain":              {sql: "EXPLAIN SELECT 1", syntax: sqlsplit.MySQL, want: true},
		"a CTE that writes":       {sql: "WITH a AS (INSERT INTO t VALUES (1) RETURNING 1) SELECT * FROM a", syntax: sqlsplit.PostgreSQL},
		"a setting of the server": {sql: "SET GLOBAL max_connections = 1", syntax: sqlsplit.MySQL},
		"a setting":               {sql: "SET default_transaction_read_only = off", syntax: sqlsplit.PostgreSQL},
		"a transaction":           {sql: "BEGIN", syntax: sqlsplit.PostgreSQL},
		"its end":                 {sql: "COMMIT", syntax: sqlsplit.PostgreSQL},
		"a cursor":                {sql: "DECLARE c CURSOR FOR SELECT 1", syntax: sqlsplit.PostgreSQL},
		"another database":        {sql: "USE master", syntax: sqlsplit.TSQL},
		"a sequence moved on":     {sql: "SELECT NEXT VALUE FOR s", syntax: sqlsplit.TSQL},
		"a sequence's nextval":    {sql: "SELECT s.nextval FROM dual", syntax: sqlsplit.Oracle},
		"a column named next":     {sql: "SELECT next, value FROM t", syntax: sqlsplit.TSQL, want: true},
		"a word no engine knows":  {sql: "FROB t", syntax: sqlsplit.PostgreSQL},
		"nothing":                 {sql: "-- nothing", syntax: sqlsplit.PostgreSQL},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := OnlyReads(tc.sql, tc.syntax); got != tc.want {
				t.Errorf("OnlyReads(%q) = %v, want %v", tc.sql, got, tc.want)
			}
		})
	}
}

// TestWithoutWhere reads the cases the editor's own reading of them (editor/no-where.test.ts) is held to as well.
func TestWithoutWhere(t *testing.T) {
	syntaxes := map[string]sqlsplit.Syntax{
		"PostgreSQL": sqlsplit.PostgreSQL, "MySQL": sqlsplit.MySQL, "SQLite": sqlsplit.SQLite, "MSSQL": sqlsplit.TSQL,
		"PLSQL": sqlsplit.Oracle, "Firebird": sqlsplit.Firebird, "ClickHouse": sqlsplit.ClickHouse, "Trino": sqlsplit.Trino,
		"PartiQL": {},
	}
	data, err := os.ReadFile("testdata/nowhere.json")
	if err != nil {
		t.Fatal(err)
	}
	var tests []struct {
		Name    string
		Dialect string
		SQL     string
		Want    []string
	}
	if err := json.Unmarshal(data, &tests); err != nil {
		t.Fatal(err)
	}
	for _, tc := range tests {
		t.Run(tc.Name, func(t *testing.T) {
			syntax, ok := syntaxes[tc.Dialect]
			if !ok {
				t.Fatalf("no syntax for %s", tc.Dialect)
			}
			got := []string{}
			for _, n := range WithoutWhere(tc.SQL, syntax) {
				said := strings.TrimPrefix(n.Verb.String(), "ROW_WRITE_") + " " + n.Table
				if n.EveryRow {
					said += " every row"
				}
				got = append(got, said)
			}
			if !slices.Equal(got, tc.Want) {
				t.Errorf("WithoutWhere(%q) = %q, want %q", tc.SQL, got, tc.Want)
			}
		})
	}
}

func TestPickConfirmNoWhere(t *testing.T) {
	tests := map[string]struct {
		sql     string
		off     bool
		writes  bool
		cursor  int
		want    []string
		refused int
	}{
		"each write with none is named with its statement": {sql: "SELECT 1; DELETE FROM a; UPDATE b SET c = 1 WHERE id = 1; UPDATE d SET c = 1", want: []string{"DELETE FROM a", "UPDATE d SET c = 1"}},
		"one that is off runs":                             {sql: "DELETE FROM a", off: true},
		"the statement at the cursor alone":                {sql: "SELECT 1; DELETE FROM a", cursor: 3},
		"with confirm writes both are one refusal":         {sql: "DELETE FROM a; DELETE FROM b WHERE id = 1", writes: true, want: []string{"DELETE FROM a"}, refused: 2},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			p := ExecParams{SQL: tc.sql, ConfirmNoWhere: !tc.off, ConfirmWrites: tc.writes}
			if tc.cursor > 0 {
				p.Cursor = &tc.cursor
			}
			_, err := p.Statements(sqlsplit.PostgreSQL)
			refusal, asked := errors.AsType[*WritesNeedConfirming](err)
			if !asked {
				if err != nil || len(tc.want) > 0 {
					t.Fatalf("Statements = %v, want a refusal of %q", err, tc.want)
				}
				return
			}
			var got []string
			for _, n := range refusal.NoWhere {
				got = append(got, n.Statement.SQL)
			}
			if !slices.Equal(got, tc.want) || len(refusal.Statements) != tc.refused {
				t.Errorf("refused %q and %d writes, want %q and %d", got, len(refusal.Statements), tc.want, tc.refused)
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

// A run is judged by each way its session may come to read it: by one alone where the script says which, and by every one
// under a setting whose value the script does not tell.
func TestPickReadsBySettings(t *testing.T) {
	tests := map[string]struct {
		sql    string
		syntax sqlsplit.Syntax
		// noWhere and writes are the statements asked about.
		noWhere, writes []string
	}{
		"a WHERE after a string that ends in a backslash": {
			syntax: sqlsplit.PostgreSQL, sql: `SET standard_conforming_strings = on; UPDATE t SET v = 'C:\' WHERE id = 1`, writes: []string{`UPDATE t SET v = 'C:\' WHERE id = 1`},
		},
		"and with a second string": {
			syntax: sqlsplit.MySQL, sql: `SET sql_mode = 'NO_BACKSLASH_ESCAPES'; UPDATE t SET v = 'C:\' WHERE w = 'D:\'; SELECT 1`,
			writes: []string{`UPDATE t SET v = 'C:\' WHERE w = 'D:\'`},
		},
		"a WHERE that is a string's": {
			syntax: sqlsplit.PostgreSQL, sql: `SET standard_conforming_strings = off; UPDATE t SET v = 'it\'s WHERE id = 1'`,
			noWhere: []string{`UPDATE t SET v = 'it\'s WHERE id = 1'`}, writes: []string{`UPDATE t SET v = 'it\'s WHERE id = 1'`},
		},
		"a write that one reading alone divides off": {
			syntax: sqlsplit.MySQL, sql: `SET sql_mode = @m; SELECT 'a\', '; SELECT '; DELETE FROM t; SELECT ''`, writes: []string{`DELETE FROM t`}, noWhere: []string{`DELETE FROM t`},
		},
		"reads alone, whatever the setting": {syntax: sqlsplit.MySQL, sql: `SET sql_mode = @m; SELECT "DELETE"; SELECT 'a\'; SELECT 2`, writes: nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			p := ExecParams{SQL: tc.sql, ConfirmNoWhere: true, ConfirmWrites: true}
			_, err := p.Statements(tc.syntax)
			refusal, asked := errors.AsType[*WritesNeedConfirming](err)
			if !asked {
				refusal = &WritesNeedConfirming{}
			}
			var noWhere, writes []string
			for _, n := range refusal.NoWhere {
				noWhere = append(noWhere, n.Statement.SQL)
			}
			for _, s := range refusal.Statements {
				writes = append(writes, s.SQL)
			}
			if !slices.Equal(noWhere, tc.noWhere) || !slices.Equal(writes, tc.writes) {
				t.Errorf("asked of writes %q and no WHERE %q, want %q and %q: %v", writes, noWhere, tc.writes, tc.noWhere, err)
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
