package sqlsplit

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// shown writes an item as a line: a statement's text, with what it repeats and the rows under it, or a command's name,
// what becomes of it, and what it is given.
func shown(it Item) string {
	if it.Command == nil {
		line := it.SQL
		if it.Repeat > 1 {
			line += fmt.Sprintf(" ×%d", it.Repeat)
		}
		if it.Input != nil {
			line += " < " + *it.Input
		}
		return line
	}
	does := map[Does]string{CommandPasses: "passes", CommandSays: "says", CommandDescribes: "describes", CommandEnds: "ends", CommandRefused: "refused"}[it.Command.Does]
	line := "[" + it.Command.Name + " " + does
	if it.Command.System {
		line += " S"
	}
	if it.Command.More {
		line += " +"
	}
	if it.Command.Does == CommandDescribes {
		for _, arg := range it.Command.Args {
			line += " " + arg
		}
	}
	return line + "]"
}

func TestScript(t *testing.T) {
	for name, tt := range map[string]struct {
		syntax Syntax
		sql    string
		want   []string
	}{
		"psql: nothing of its own":                 {PostgreSQL, "SELECT 1; SELECT 2", []string{"SELECT 1", "SELECT 2"}},
		"psql: describe":                           {PostgreSQL, `\d users`, []string{`[\d describes users]`}},
		"psql: describe without a name":            {PostgreSQL, "\\d", []string{`[\d describes]`}},
		"psql: letters, more, and system":          {PostgreSQL, "\\dtv+\n\\dtS+ pg_*\n\\dfn x", []string{`[\dtv describes +]`, `[\dt describes S + pg_*]`, `[\dfn describes x]`}},
		"psql: a semicolon after a name":           {PostgreSQL, "\\dt;\n\\d users;\nSELECT 1", []string{`[\dt describes]`, `[\d describes users]`, "SELECT 1"}},
		"psql: quotes of a pattern are kept":       {PostgreSQL, `\d "My Table"."a b"`, []string{`[\d describes "My Table"."a b"]`}},
		"psql: after a statement":                  {PostgreSQL, "SELECT 1;\n\\dt\nSELECT 2;", []string{"SELECT 1", `[\dt describes]`, "SELECT 2"}},
		"psql: two on a line":                      {PostgreSQL, `\a\t \d users \dt`, []string{`[\a passes]`, `[\t passes]`, `[\d describes users]`, `[\dt describes]`}},
		"psql: SQL after two backslashes":          {PostgreSQL, `\x \\ SELECT 1; \d`, []string{`[\x passes]`, "SELECT 1", `[\d describes]`}},
		"psql: after a comment":                    {PostgreSQL, "-- all\n/* of */ \\dt", []string{`[\dt describes]`}},
		"psql: after a statement on its line":      {PostgreSQL, `SELECT 1; \dt`, []string{"SELECT 1", `[\dt describes]`}},
		"psql: g ends a statement":                 {PostgreSQL, "SELECT 1 \\g\nSELECT 2 \\gx\nSELECT 3\\g (format=csv)\nSELECT 4 \\g \\dt", []string{"SELECT 1", "SELECT 2", "SELECT 3", "SELECT 4", `[\dt describes]`}},
		"psql: g to a file or a program":           {PostgreSQL, "SELECT 1 \\g out.txt\nSELECT 2 \\g |cat", []string{`[\g refused]`, `[\g refused]`}},
		"psql: what runs a result":                 {PostgreSQL, "SELECT 1 \\gexec\nSELECT 2 \\gset\nSELECT 3 \\watch 5", []string{`[\gexec refused]`, `[\gset refused]`, `[\watch refused]`}},
		"psql: a command inside a statement":       {PostgreSQL, "SELECT 1\n\\echo x\n+ 1;", []string{`[\echo refused]`, "+ 1"}},
		"psql: a shell or a file":                  {PostgreSQL, "\\! rm -rf /\n\\i a.sql\n\\ir b.sql\n\\o x\n\\copy t from 'a.csv'\n\\w f\n\\e", []string{`[\! refused]`, `[\i refused]`, `[\ir refused]`, `[\o refused]`, `[\copy refused]`, `[\w refused]`, `[\e refused]`}},
		"psql: a shell with no space":              {PostgreSQL, "\\!ls", []string{`[\! refused]`}},
		"psql: a shell in backquotes":              {PostgreSQL, "\\set d `date`\n\\echo `whoami`", []string{`[\set refused]`, `[\echo refused]`}},
		"psql: another connection":                 {PostgreSQL, "\\c other\n\\connect other", []string{`[\c refused]`, `[\connect refused]`}},
		"psql: conditions":                         {PostgreSQL, "\\if true\nSELECT 1;\n\\endif", []string{`[\if refused]`, "SELECT 1", `[\endif refused]`}},
		"psql: one nobody has":                     {PostgreSQL, "\\foo bar", []string{`[\foo refused]`}},
		"psql: autocommit off":                     {PostgreSQL, "\\set AUTOCOMMIT off", []string{`[\set AUTOCOMMIT off refused]`}},
		"psql: autocommit on":                      {PostgreSQL, "\\set AUTOCOMMIT on", []string{`[\set passes]`}},
		"psql: a quote with no end":                {PostgreSQL, "\\echo 'a\nSELECT 1", []string{`[\echo refused]`, "SELECT 1"}},
		"psql: the script's end":                   {PostgreSQL, "\\q\nSELECT 1", []string{`[\q ends]`, "SELECT 1"}},
		"psql: a backslash in a string":            {PostgreSQL, `SELECT 'a\d', E'\\d \' \dt', "x\d"; SELECT 1`, []string{`SELECT 'a\d', E'\\d \' \dt', "x\d"`, "SELECT 1"}},
		"psql: a line in a string":                 {PostgreSQL, "SELECT '\n\\! ls\n'", []string{"SELECT '\n\\! ls\n'"}},
		"psql: a line in a dollar quote":           {PostgreSQL, "DO $x$\n\\d users\n$x$;", []string{"DO $x$\n\\d users\n$x$"}},
		"psql: a line in a comment":                {PostgreSQL, "SELECT 1 /*\n\\! ls\n*/ -- \\! ls", []string{"SELECT 1 /*\n\\! ls\n*/ -- \\! ls"}},
		"psql: a pattern's own backslash":          {PostgreSQL, `SELECT x ~ '\d+'`, []string{`SELECT x ~ '\d+'`}},
		"psql: one inside a statement nobody has":  {PostgreSQL, `SELECT 1 \foo`, []string{`SELECT 1 \foo`}},
		"psql: rows under a COPY":                  {PostgreSQL, "COPY t (a) FROM stdin;\n1\t\\N\n\\\\! x\n\\.\n\\dt\n", []string{"COPY t (a) FROM stdin < 1\t\\N\n\\\\! x\n", `[\dt describes]`}},
		"psql: no rows under a COPY":               {PostgreSQL, "COPY t FROM STDIN;\n\\.\nSELECT 1", []string{"COPY t FROM STDIN < ", "SELECT 1"}},
		"psql: rows with Windows' lines":           {PostgreSQL, "COPY t FROM STDIN;\r\n1\r\n\\.\r\nSELECT 1", []string{"COPY t FROM STDIN < 1\r\n", "SELECT 1"}},
		"psql: a COPY whose rows never end":        {PostgreSQL, "COPY t FROM STDIN;\nSELECT 1;", []string{"[COPY … FROM STDIN refused]", "SELECT 1"}},
		"psql: a COPY to its client":               {PostgreSQL, "COPY t TO STDOUT; SELECT 1", []string{"COPY t TO STDOUT", "SELECT 1"}},
		"psql: a table named stdin":                {PostgreSQL, "SELECT * FROM stdin; SELECT 1", []string{"SELECT * FROM stdin", "SELECT 1"}},
		"SQL*Plus: describe":                       {Oracle, "DESC hr.employees\ndescribe dual;\nSELECT 1 FROM dual;", []string{"[DESCRIBE describes hr.employees]", "[DESCRIBE describes dual]", "SELECT 1 FROM dual"}},
		"SQL*Plus: DESC of an ORDER BY":            {Oracle, "SELECT a FROM t ORDER BY a\nDESC\n;\nSELECT a FROM t ORDER BY\n  a\n  desc, b", []string{"SELECT a FROM t ORDER BY a\nDESC", "SELECT a FROM t ORDER BY\n  a\n  desc, b"}},
		"SQL*Plus: execute":                        {Oracle, "EXEC p(1);\nexecute q", []string{"BEGIN p(1); END;", "BEGIN q; END;"}},
		"SQL*Plus: execute two, and a comment":     {Oracle, "EXEC p(';--'); q; -- done", []string{"BEGIN p(';--'); q; END;"}},
		"SQL*Plus: execute over lines":             {Oracle, "EXEC p( -\n  1, -\n  2)\nSELECT 1 FROM dual", []string{"BEGIN p(  \n  1,  \n  2); END;", "SELECT 1 FROM dual"}},
		"SQL*Plus: execute into a variable":        {Oracle, "EXEC :r := f(1)", []string{"[EXECUTE refused]"}},
		"SQL*Plus: SET is SQL's too":               {Oracle, "SET ROLE admin;\nSET TRANSACTION READ ONLY;\nSET CONSTRAINTS ALL DEFERRED;\nSET pagesize 0 linesize 200\nSET echo off;", []string{"SET ROLE admin", "SET TRANSACTION READ ONLY", "SET CONSTRAINTS ALL DEFERRED", "[SET passes]", "[SET passes]"}},
		"SQL*Plus: a SET nobody has":               {Oracle, "SET wrong 1;", []string{"SET wrong 1"}},
		"SQL*Plus: autocommit":                     {Oracle, "SET AUTOCOMMIT ON\nSET AUTO OFF", []string{"[SET refused]", "[SET passes]"}},
		"SQL*Plus: what changes how it is read":    {Oracle, "SET DEFINE ^\nSET ESCAPE \\\nSET SQLTERMINATOR OFF\nSET SQLT ;", []string{"[SET refused]", "[SET refused]", "[SET refused]", "[SET passes]"}},
		"SQL*Plus: prompt holds anything":          {Oracle, "PROMPT it's; done\nprompt\nSELECT 1 FROM dual", []string{"[PROMPT says]", "[PROMPT says]", "SELECT 1 FROM dual"}},
		"SQL*Plus: a remark":                       {Oracle, "REM it's nothing; at all\nSELECT 1 FROM dual", []string{"SELECT 1 FROM dual"}},
		"SQL*Plus: reports":                        {Oracle, "COL a FORMAT a20\nBREAK ON a\nTTITLE 'x'\nCLEAR SCREEN", []string{"[COLUMN passes]", "[BREAK passes]", "[TTITLE passes]", "[CLEAR passes]"}},
		"SQL*Plus: a shell or a file":              {Oracle, "@a.sql\n@@b\nSTART c\nSPOOL x.log\nSPOOL OFF\nHOST ls\n!ls\nCONN a/b\nGET x", []string{"[@ refused]", "[@@ refused]", "[START refused]", "[SPOOL refused]", "[SPOOL refused]", "[HOST refused]", "[! refused]", "[CONNECT refused]", "[GET refused]"}},
		"SQL*Plus: on an error":                    {Oracle, "WHENEVER SQLERROR EXIT FAILURE ROLLBACK\nWHENEVER SQLERROR CONTINUE", []string{"[WHENEVER passes]", "[WHENEVER refused]"}},
		"SQL*Plus: show":                           {Oracle, "SHOW ERRORS\nSHOW ERR PROCEDURE p\nSHO USER\nSHOW LINESIZE\nSHOW SGA", []string{"[SHOW ERRORS describes]", "[SHOW ERRORS describes PROCEDURE p]", "[SHOW USER describes]", "[SHOW passes]", "[SHOW refused]"}},
		"SQL*Plus: its bind variables":             {Oracle, "VAR x NUMBER\nPRINT x", []string{"[VARIABLE refused]", "[PRINT refused]"}},
		"SQL*Plus: the script's end":               {Oracle, "EXIT;\nQUIT", []string{"[EXIT ends]", "[QUIT ends]"}},
		"SQL*Plus: words that only begin like one": {Oracle, "SAVEPOINT a; COMMIT; COMMENT ON TABLE t IS 'x'; EXPLAIN PLAN FOR SELECT 1 FROM dual; RENAME a TO b", []string{"SAVEPOINT a", "COMMIT", "COMMENT ON TABLE t IS 'x'", "EXPLAIN PLAN FOR SELECT 1 FROM dual", "RENAME a TO b"}},
		"SQL*Plus: inside a block":                 {Oracle, "BEGIN\n  EXECUTE IMMEDIATE 'x';\n  exit;\nEND;\n/\nDESC t", []string{"BEGIN\n  EXECUTE IMMEDIATE 'x';\n  exit;\nEND;", "[DESCRIBE describes t]"}},
		"SQL*Plus: a line in a string":             {Oracle, "SELECT '\nDESC t\n@x\n' FROM dual", []string{"SELECT '\nDESC t\n@x\n' FROM dual"}},
		"SQL*Plus: a division over lines":          {Oracle, "SELECT 4\n/ 2 FROM dual;\nSELECT 1 FROM dual\n/\n", []string{"SELECT 4\n/ 2 FROM dual", "SELECT 1 FROM dual"}},
		"SQL*Plus: CONNECT BY at a line's start":   {Oracle, "SELECT a FROM t\nSTART WITH a = 1\nCONNECT BY PRIOR a = b", []string{"SELECT a FROM t\nSTART WITH a = 1\nCONNECT BY PRIOR a = b"}},
		"sqlcmd: GO with a count":                  {TSQL, "SELECT 1; SELECT 2\nGO 5\nSELECT 3\nGO", []string{"SELECT 1; SELECT 2 ×5", "SELECT 3"}},
		"sqlcmd: GO with a count, after another":   {TSQL, "SELECT 0\nGO\nSELECT 1;\n go 3 -- times\nSELECT 2", []string{"SELECT 0", "SELECT 1; ×3", "SELECT 2"}},
		"sqlcmd: GO once":                          {TSQL, "SELECT 1; SELECT 2\nGO 1", []string{"SELECT 1", "SELECT 2"}},
		"sqlcmd: a count that is none":             {TSQL, "SELECT 1\nGO 0", []string{"SELECT 1\nGO 0"}},
		"sqlcmd: a count and more":                 {TSQL, "SELECT 1\nGO 5 6", []string{"SELECT 1\nGO 5 6"}},
		"sqlcmd: GO within a line":                 {TSQL, "SELECT 1 GO 5", []string{"SELECT 1 GO 5"}},
		"sqlcmd: GO in a string and a comment":     {TSQL, "SELECT '\nGO 5\n' /*\nGO 5\n*/", []string{"SELECT '\nGO 5\n' /*\nGO 5\n*/"}},
		"sqlcmd: GO after nothing":                 {TSQL, "GO 5\nSELECT 1", []string{"SELECT 1"}},
		"sqlcmd: a program":                        {TSQL, "CREATE PROC p AS SELECT 1; SELECT 2\nGO 2", []string{"CREATE PROC p AS SELECT 1; SELECT 2 ×2"}},
		"sqlcmd: its commands":                     {TSQL, ":on error exit\n:r a.sql\n:setvar x 1\n:!!ls\n!!ls\n:connect y\nSELECT 1", []string{"[:on passes]", "[:r refused]", "[:setvar refused]", "[:!! refused]", "[!! refused]", "[:connect refused]", "SELECT 1"}},
		"sqlcmd: a file within a batch":            {TSQL, "SELECT 1\n:r a.sql\nGO", []string{"[:r refused]"}},
		"sqlcmd: a parameter at a line's start":    {TSQL, "SELECT\n:x", []string{"SELECT\n:x"}},
		"another engine: has no commands":          {MySQL, "DESC t; SELECT 1", []string{"DESC t", "SELECT 1"}},
		"another engine: a backslash":              {SQLite, "\\d t", []string{"\\d t"}},
		"another engine: PL/SQL's words":           {PostgreSQL, "EXECUTE p; SHOW x; SET a = 1", []string{"EXECUTE p", "SHOW x", "SET a = 1"}},
		"another engine: Trino's EXECUTE and DESC": {Trino, "DESCRIBE t; EXECUTE p", []string{"DESCRIBE t", "EXECUTE p"}},
		"nothing at all":                           {PostgreSQL, " -- x\n", nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			r := []rune(tt.sql)
			for _, it := range Script(tt.sql, tt.syntax) {
				got = append(got, shown(it))
				if !it.Moved() && it.SQL != string(r[it.Offset:it.Offset+it.Length]) {
					t.Errorf("%q is placed at %q", it.SQL, string(r[it.Offset:it.Offset+it.Length]))
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Script(%q)\n got %q\nwant %q", tt.sql, got, tt.want)
			}
		})
	}
}

// A run that takes no commands divides text as the database's own language alone: SQL*Plus's and sqlcmd's go as text.
func TestSplitTakesNoCommands(t *testing.T) {
	for name, tt := range map[string]struct {
		syntax Syntax
		sql    string
		want   []string
	}{
		"DESCRIBE": {Oracle, "DESCRIBE dual", []string{"DESCRIBE dual"}},
		"EXECUTE":  {Oracle, "EXECUTE p; SELECT 1 FROM dual", []string{"EXECUTE p", "SELECT 1 FROM dual"}},
		"HOST":     {Oracle, "HOST ls", []string{"HOST ls"}},
		"GO 5":     {TSQL, "SELECT 1\nGO 5", []string{"SELECT 1\nGO 5"}},
		":r":       {TSQL, ":r a.sql", []string{":r a.sql"}},
	} {
		t.Run(name, func(t *testing.T) {
			stmts, err := Split(tt.sql, tt.syntax)
			var got []string
			for _, s := range stmts {
				got = append(got, s.SQL)
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("Split = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

// Each placeholder is written as its kind, its name, and where it stands in the text, with the rest of its string.
func TestScriptPlaceholders(t *testing.T) {
	kinds := map[PlaceholderKind]string{PlaceholderValue: "value", PlaceholderText: "text", PlaceholderName: "name"}
	for name, tt := range map[string]struct {
		syntax Syntax
		sql    string
		want   []string
	}{
		"psql's three":              {PostgreSQL, `SELECT :a, :'b' FROM :"c".:"d"`, []string{"value a at :a", "text b at :'b'", `name c at :"c"`, `name d at :"d"`}},
		"a slice, a pair, a string": {PostgreSQL, `SELECT a[1:'2'], json_object('a':'b', k:'c'), ':''d'''`, nil},
		"a cast":                    {PostgreSQL, `SELECT x::"t", :'b'::int`, []string{"text b at :'b'"}},
		"a comparison":              {PostgreSQL, `SELECT 1 WHERE a=:'b' AND c = :'d'`, []string{"text b at :'b'", "text d at :'d'"}},
		"a function's body":         {PostgreSQL, `CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT :'b' $$`, nil},
		"SQL*Plus's own":            {Oracle, "SELECT * FROM t WHERE a = &a AND b = &&B AND c IN (&1)", []string{"value &a at &a", "value &b at &&B", "value &1 at &1"}},
		"its dot":                   {Oracle, "SELECT &a. FROM dual", []string{"value &a at &a."}},
		"a whole string":            {Oracle, "SELECT '&a', N'&b', q'[&c]' FROM dual", []string{"text &a at '&a'", "text &b at N'&b'", "text &c at q'[&c]'"}},
		"a part of a string":        {Oracle, "SELECT '%&a%' FROM dual", []string{"text &a at '%&a%' in ('%'||…||'%')"}},
		"two in a string":           {Oracle, "SELECT '&a-&b' FROM dual", []string{"text &a at '&a in (…", "text &b at -&b' in ||'-'||…)"}},
		"quotes beside it":          {Oracle, "SELECT q'{it's &a}', 'it''s &a' FROM dual", []string{"text &a at q'{it's &a}' in ('it''s '||…)", "text &a at 'it''s &a' in ('it''s '||…)"}},
		"inside a word":             {Oracle, "SELECT 'R&D', 'a=1&b=2', '&nbsp;', 'Q & A' FROM dual", nil},
		"inside a word, defined":    {Oracle, "DEFINE d = x\nSELECT 'R&D' FROM dual", []string{"text &d at 'R&D' in ('R'||…)"}},
		"in a comment":              {Oracle, "SELECT 1 /* &a */ FROM dual -- &b", nil},
		"turned off":                {Oracle, "SET DEFINE OFF\nSELECT '&a', &b FROM dual", nil},
		"turned off and on":         {Oracle, "SET DEFINE OFF\nSET DEFINE ON\nSELECT &b FROM dual", []string{"value &b at &b"}},
		"a part of a name":          {Oracle, `SELECT a_&b, &c.d, "&e" FROM &o..t`, []string{"value &b at &b !", "value &c at &c. !", `text &e at "&e" !`, "value &o at &o. !"}},
		"within a date":             {Oracle, "SELECT DATE '&d' FROM dual", []string{"text &d at '&d' !"}},
		"in a stored program":       {Oracle, "CREATE PROCEDURE p IS BEGIN q('&a', &b, :c); END;", []string{"text &a at '&a' !", "value &b at &b !"}},
		"in what EXECUTE runs":      {Oracle, "EXEC p('&a', &b, :c)", []string{"text &a at '&a'", "value &b at &b", "value c at :c"}},
		"on another engine":         {TSQL, "SELECT 5 &a, :'b'", nil},
	} {
		t.Run(name, func(t *testing.T) {
			items := Script(tt.sql, tt.syntax)
			it := items[len(items)-1]
			r := []rune(it.SQL)
			var got []string
			for _, p := range it.Placeholders() {
				line := kinds[p.Kind] + " " + p.Name + " at " + string(r[p.Offset:p.Offset+p.Length])
				if p.Open+p.Close != "" && p.Unbindable == "" {
					line += " in " + p.Open + "…" + p.Close
				}
				if p.Unbindable != "" {
					line += " !"
				}
				got = append(got, line)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Placeholders(%q)\n got %q\nwant %q", it.SQL, got, tt.want)
			}
		})
	}
}

// A variable is its last value above the statement that names it.
func TestScriptVariables(t *testing.T) {
	for name, tt := range map[string]struct {
		syntax Syntax
		sql    string
		of     string
		want   string
		unset  bool
	}{
		"set":                  {PostgreSQL, "\\set x 5\nSELECT :x", "x", "5", false},
		"set again":            {PostgreSQL, "\\set x 5\n\\set x 6\nSELECT :x", "x", "6", false},
		"set below":            {PostgreSQL, "SELECT :x;\n\\set x 5", "x", "", true},
		"unset":                {PostgreSQL, "\\set x 5\n\\unset x\nSELECT :x", "x", "", true},
		"asked for":            {PostgreSQL, "\\set x 5\n\\prompt 'x?' x\nSELECT :x", "x", "", true},
		"its words are joined": {PostgreSQL, "\\set x a 'b c' d\nSELECT :x", "x", "ab cd", false},
		"quotes and escapes":   {PostgreSQL, `\set x 'it''s\t\'\x41\101'` + "\nSELECT :x", "x", "it's\t'AA", false},
		"of another":           {PostgreSQL, "\\set y 5\n\\set x a:y:z\nSELECT :x", "x", "a5:z", false},
		"of another, quoted":   {PostgreSQL, "\\set y 'it''s'\n\\set x :'y'\nSELECT :x", "x", "'it''s'", false},
		"empty":                {PostgreSQL, "\\set x\nSELECT :x", "x", "", false},
		"defined":              {Oracle, "DEFINE x = 5\nSELECT &X FROM dual", "&x", "5", false},
		"in quotes":            {Oracle, "DEF X = 'a b';\nSELECT '&x' FROM dual", "&x", "a b", false},
		"of another defined":   {Oracle, "DEF y = 5\nDEF x = a&y.b\nSELECT '&x' FROM dual", "&x", "a5b", false},
		"undefined":            {Oracle, "DEF x = 5\nUNDEF x\nSELECT &x FROM dual", "&x", "", true},
		"accepted":             {Oracle, "DEF x = 5\nACCEPT x NUMBER PROMPT 'x?'\nSELECT &x FROM dual", "&x", "", true},
		"a column's":           {Oracle, "DEF x = 5\nCOL a NEW_VALUE x\nSELECT &x FROM dual", "&x", "", true},
	} {
		t.Run(name, func(t *testing.T) {
			var got string
			var set bool
			for _, it := range Script(tt.sql, tt.syntax) {
				if it.Command == nil {
					got, set = it.Variable(tt.of)
				}
			}
			if got != tt.want || set == tt.unset {
				t.Errorf("%s = %q, %v; want %q", tt.of, got, set, tt.want)
			}
		})
	}
}

func TestItemAt(t *testing.T) {
	const sql = "\\set x 5\nSELECT 1 \\gset\nSELECT :x;"
	items := Script(sql, PostgreSQL)
	for name, tt := range map[string]struct {
		cursor int
		want   string
	}{
		"in a command":                       {3, `\set x 5`},
		"in a statement a command ends":      {12, `\gset`},
		"in the command":                     {20, `\gset`},
		"in the statement under it":          {30, "SELECT :x"},
		"past the end, the statement before": {len(sql), "SELECT :x"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ItemAt(items, tt.cursor); got.SQL != tt.want {
				t.Errorf("ItemAt(%d) = %q, want %q", tt.cursor, got.SQL, tt.want)
			}
		})
	}
}

// An error's position in the block EXECUTE is sent as is moved to the text the customer wrote.
func TestItemOrigin(t *testing.T) {
	it := Script("  EXEC p(1)", Oracle)[0]
	if at := strings.Index(it.SQL, "p("); it.Origin(at) != len("EXEC ") {
		t.Errorf("Origin(%d) = %d", at, it.Origin(at))
	}
	if got := it.Origin(len(it.SQL)); got != it.Length {
		t.Errorf("Origin of the end = %d, want %d", got, it.Length)
	}
	if got := it.Origin(2); got < 0 || got > it.Length {
		t.Errorf("Origin(2) = %d", got)
	}
}

func TestPsqlHelp(t *testing.T) {
	for _, h := range PsqlHelp {
		sql := h.Command + " x y"
		if h.Command == `\g` {
			sql = "SELECT 1 " + h.Command
		}
		for _, it := range Script(sql, PostgreSQL) {
			if it.Command != nil && it.Command.Does == CommandRefused {
				t.Errorf("%s is offered and refused: %s", h.Command, it.Command.Says)
			}
		}
	}
}

// A script of any text ends, and gives each item once, in order, each on its own text.
func FuzzScript(f *testing.F) {
	for _, sql := range []string{
		"\\d x\nSELECT 1 \\gset", "\\set a 'b\\x4", "COPY t FROM STDIN;\n1\n\\.", "\\echo `ls`", "SELECT :'a' \\g |x", "\\\\\\d",
		"DESC t\nEXEC p( -\n1)\nDEF x = 'a", "SELECT '&a-&&b.' FROM &c..d", "SET DEF OFF ESC \\", "N'&a' q'[&b]' q'&c&'",
		"SELECT 1\nGO 5\n:r x\n!!", ":", "\\", "@", "&", "GO 2\nGO 3",
	} {
		f.Add(sql)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		for _, syntax := range []Syntax{PostgreSQL, Oracle, TSQL, MySQL} {
			r := []rune(sql)
			end := 0
			for _, it := range Script(sql, syntax) {
				if it.Offset < end || it.Length < 0 || it.Offset+it.Length > len(r) {
					t.Fatalf("Script(%q) = %+v, after %d", sql, it, end)
				}
				if !it.Moved() && it.SQL != string(r[it.Offset:it.Offset+it.Length]) {
					t.Fatalf("Script(%q): %q is placed at %q", sql, it.SQL, string(r[it.Offset:it.Offset+it.Length]))
				}
				end = it.Offset + it.Length
				at := 0
				for _, p := range it.Placeholders() {
					if p.Offset < at || p.Length <= 0 || p.Offset+p.Length > len([]rune(it.SQL)) || p.Name == "" {
						t.Fatalf("Placeholders(%q) = %+v", it.SQL, p)
					}
					at = p.Offset + p.Length
				}
			}
			if stmts, err := Split(sql, syntax); err == nil {
				for _, s := range stmts {
					if s.SQL != string(r[s.Offset:s.Offset+s.Length]) {
						t.Fatalf("Split(%q): %q is placed at %q", sql, s.SQL, string(r[s.Offset:s.Offset+s.Length]))
					}
				}
			}
		}
	})
}
