package sqlsplit

import (
	"slices"
	"strings"
	"testing"
)

// oldStrings are PostgreSQL's with standard_conforming_strings off; ansiQuotes, MySQL's with that sql_mode.
var oldStrings, ansiQuotes = func() (Syntax, Syntax) {
	old, ansi := PostgreSQL, MySQL
	old.BackslashEscapes, ansi.StringQuotes = true, false
	return old, ansi
}()

func TestPlaceholders(t *testing.T) {
	for name, tt := range map[string]struct {
		sql    string
		syntax Syntax
		// want is each placeholder's name, one an occurrence.
		want []string
	}{
		"none":                       {"SELECT 1", PostgreSQL, nil},
		"one":                        {"SELECT * FROM t WHERE id = :id", PostgreSQL, []string{"id"}},
		"twice":                      {"SELECT :a, :b, :a", PostgreSQL, []string{"a", "b", "a"}},
		"touching an operator":       {"SELECT 1 WHERE a=:a AND b>:b AND c||:c<>''", PostgreSQL, []string{"a", "b", "c"}},
		"an underscore and digits":   {"SELECT :_a1", PostgreSQL, []string{"_a1"}},
		"another alphabet":           {"SELECT :naïve, :имя", PostgreSQL, []string{"naïve", "имя"}},
		"after keywords":             {"SELECT x FROM t WHERE :a LIMIT :n OFFSET :m", PostgreSQL, []string{"a", "n", "m"}},
		"in a list":                  {"SELECT * FROM t WHERE id IN (:a, :b)", PostgreSQL, []string{"a", "b"}},
		"in a call":                  {"SELECT f(:a), g( :b )", MySQL, []string{"a", "b"}},
		"over lines":                 {"SELECT *\nFROM t\nWHERE a = :a\n  AND b = :b", PostgreSQL, []string{"a", "b"}},
		"after a comment":            {"SELECT /* x */ :a -- :b\n, :c", PostgreSQL, []string{"a", "c"}},
		"interval":                   {"SELECT now() - INTERVAL :n DAY", MySQL, []string{"n"}},
		"no name":                    {"SELECT : a, :1, :-1, :", PostgreSQL, nil},
		"numbered":                   {"SELECT :1, :2 FROM dual", Oracle, nil},
		"a colon alone in the end":   {"SELECT 1 :", PostgreSQL, nil},
		"starts a statement":         {":name", PostgreSQL, nil},
		"psql's quoted variables":    {`SELECT :'name', :"name"`, PostgreSQL, nil},
		"SQL*Plus's own":             {"SELECT &name, &&name FROM dual", Oracle, nil},
		"in a string":                {"SELECT ':a', 'it''s :b', :c", PostgreSQL, []string{"c"}},
		"in a name":                  {`SELECT ":a" FROM "t:b" WHERE x = :c`, PostgreSQL, []string{"c"}},
		"in a line comment":          {"SELECT 1 -- :a", PostgreSQL, nil},
		"in a block comment":         {"SELECT 1 /* :a */", PostgreSQL, nil},
		"in a nested comment":        {"SELECT /* /* :a */ :b */ :c", PostgreSQL, []string{"c"}},
		"a time in a string":         {"SELECT '10:00:00', TIME '10:30', :t", PostgreSQL, []string{"t"}},
		"a class in a pattern":       {"SELECT x ~ '[[:digit:]]+' FROM t", PostgreSQL, nil},
		"a JSON path in a string":    {`SELECT doc @? '$.a ? (@.b == ":c")', doc->>'a:b'`, PostgreSQL, nil},
		"a key test":                 {"SELECT doc ? :key", PostgreSQL, []string{"key"}},
		"cast":                       {"SELECT x::int, '1'::text, (y)::date", PostgreSQL, nil},
		"cast of a placeholder":      {"SELECT :a::int, :b :: text", PostgreSQL, []string{"a", "b"}},
		"cast with space":            {"SELECT x :: int", PostgreSQL, nil},
		"cockroach's annotation":     {"SELECT 1:::INT8, :a:::STRING", PostgreSQL, []string{"a"}},
		"slice":                      {"SELECT a[1:2], a[1:n], a[lo:hi], a[:n], a[n:], a[ :n], a[lo :hi]", PostgreSQL, nil},
		"slice of a call":            {"SELECT (f(x))[1:n], t.a[b[1:n]:c]", PostgreSQL, nil},
		"slice by placeholders":      {"SELECT a[f(:x):n]", PostgreSQL, []string{"x"}},
		"array of placeholders":      {"SELECT ARRAY[:a, :b], ARRAY[[:c], [:d]]", PostgreSQL, []string{"a", "b", "c", "d"}},
		"in a dollar quote":          {"SELECT $$ :a $$, $f$ :b $f$, :c", PostgreSQL, []string{"c"}},
		"beside its own parameter":   {"SELECT $1, :a", PostgreSQL, []string{"a"}},
		"in an escape string":        {`SELECT E'it\'s :a', :b`, PostgreSQL, []string{"b"}},
		"in a DO block":              {"DO $$ BEGIN RAISE NOTICE ':a'; END $$", PostgreSQL, nil},
		"in a function":              {"CREATE FUNCTION f(a int[]) RETURNS int RETURN a[1:n] + :x", PostgreSQL, nil},
		"json_object's pair":         {"SELECT json_object('a':b, 'c' : d, k :v, 'e': :f)", PostgreSQL, []string{"f"}},
		"assignment":                 {"SELECT @a:=1, @b := :c", MySQL, []string{"c"}},
		"a label":                    {"CREATE PROCEDURE p() BEGIN again: LOOP LEAVE again; END LOOP; SET @x = :y; END", MySQL, nil},
		"a label in a block":         {"BEGIN NOT ATOMIC again:LOOP LEAVE again; END LOOP; END", MySQL, nil},
		"in MySQL's strings":         {`SELECT ":a", 'it\'s :b', ` + "`:c`" + `, :d`, MySQL, []string{"d"}},
		"in MySQL's hash comment":    {"SELECT 1 # :a\n, :b", MySQL, []string{"b"}},
		"in MySQL's version comment": {"SELECT /*!80000 :a, */ :b", MySQL, []string{"b"}},
		"JSON arrow":                 {`SELECT doc->'$.a:b', doc->>"$.c :d" FROM t`, MySQL, nil},
		"in SQLite's names":          {"SELECT [:a], `:b`, \":c\", :d", SQLite, []string{"d"}},
		"in SQLite's trigger":        {"CREATE TEMP TRIGGER tr AFTER INSERT ON t BEGIN UPDATE u SET a = :a; END", SQLite, nil},
		"in T-SQL's names":           {"SELECT [a:b], [ :c ] FROM t WHERE d = :d", TSQL, []string{"d"}},
		"T-SQL's static method":      {"SELECT geography::Point(:lat, :lon, 4326), hierarchyid::GetRoot()", TSQL, []string{"lat", "lon"}},
		"T-SQL's label":              {"again: SELECT 1; IF @x < 5 GOTO again", TSQL, nil},
		"T-SQL's procedure":          {"CREATE OR ALTER PROC p AS again: SELECT :a", TSQL, nil},
		"beside T-SQL's variable":    {"SELECT * FROM t WHERE a = @a AND b = :b", TSQL, []string{"b"}},
		"sqlcmd's commands":          {"SELECT 1\n:setvar db x\n:r file.sql", TSQL, nil},
		"a line that starts with one": {
			"SELECT 1 WHERE 1 =\n  :r2", TSQL, []string{"r2"},
		},
		"in Oracle's quotes": {"SELECT q'[it's :a]', Nq'{:b}', q'!:c!', :d FROM dual", Oracle, []string{"d"}},
		"in a trigger": {
			"CREATE OR REPLACE TRIGGER tr BEFORE INSERT ON t FOR EACH ROW BEGIN :new.id := :old.id; SELECT :x INTO y FROM dual; END;", Oracle, nil,
		},
		"in an editionable trigger": {"CREATE OR REPLACE EDITIONABLE TRIGGER tr BEFORE INSERT ON t BEGIN x := :new; END;", Oracle, nil},
		"a package":                 {"CREATE PACKAGE p AS x NUMBER := :a; END;", Oracle, nil},
		"a block's rows":            {"BEGIN p(:new, :old, :NEW.id, :parent); END;", Oracle, nil},
		"a block's binds":           {"DECLARE x NUMBER := :a; BEGIN p(:b, y => :c); END;", Oracle, []string{"a", "b", "c"}},
		"a block's result":          {"BEGIN :r := f(:a); :s:=1; END;", Oracle, []string{"a"}},
		"a block's INTO":            {"BEGIN SELECT a INTO :x FROM t WHERE b = :y; END;", Oracle, []string{"y"}},
		"new and old in a query":    {"UPDATE t SET a = :new WHERE a = :old", Oracle, []string{"new", "old"}},
		"with function":             {"WITH FUNCTION f RETURN NUMBER IS BEGIN RETURN :a; END; SELECT f FROM dual", Oracle, nil},
		"Oracle's JSON":             {"SELECT JSON_OBJECT('id':id, KEY 'x' VALUE :x), JSON {'a' : b, 'c' : :c} FROM t", Oracle, []string{"x", "c"}},
		"with a query":              {"WITH a AS (SELECT :x AS x FROM dual) SELECT * FROM a", Oracle, []string{"x"}},
		"ClickHouse's ternary":      {"SELECT a ? b : c, a ? b :c, (a ? :x : :y), a = 1 ? 'x' :z", ClickHouse, []string{"x", "y"}},
		"ClickHouse's parameter":    {"SELECT {a:String}, {b: UInt8}, :c", ClickHouse, []string{"c"}},
		"ClickHouse's map":          {"SELECT {'a':b, 'c': :d}, map('a', :e)", ClickHouse, []string{"d", "e"}},
		"ClickHouse's cast":         {"SELECT a::String, [1, :b]::Array(UInt8)", ClickHouse, []string{"b"}},
		"ClickHouse's lambda":       {"SELECT arrayMap(x -> x + :a, [1])", ClickHouse, []string{"a"}},
		"Trino's JSON":              {"SELECT json_object('a' : b, 'c' : :d)", Trino, []string{"d"}},
		"Firebird's block":          {"EXECUTE BLOCK (x INT = ?) RETURNS (y INT) AS BEGIN y = :x; SUSPEND; END", Firebird, nil},
		"Firebird's procedure":      {"RECREATE PROCEDURE p (x INT) AS DECLARE y INT; BEGIN SELECT 1 FROM t WHERE a = :x INTO :y; END", Firebird, nil},
		"Firebird's query":          {"SELECT FIRST 1 * FROM t WHERE a = :x", Firebird, []string{"x"}},
		"a table named for one":     {"CREATE TABLE t AS SELECT :a AS function", PostgreSQL, []string{"a"}},
		"altering a table":          {"ALTER TABLE t ADD CHECK (a > :a)", PostgreSQL, []string{"a"}},
		"not Firebird's":            {"EXECUTE p(:a)", PostgreSQL, []string{"a"}},
		"a backslash in a name, PostgreSQL's old strings": {
			`SELECT 1 AS "a\", 'it\'s :b', :c AS "d\"`, oldStrings, []string{"c"},
		},
		"a backslash in a name, MySQL's ANSI_QUOTES": {"SELECT 1 AS \"a\\\", :b, '\\' :c', :d", ansiQuotes, []string{"b", "d"}},
		"a backslash in ClickHouse's name":           {`SELECT 1 AS "a\" :b", 2 AS ` + "`c\\` :d`" + `, :e`, ClickHouse, []string{"e"}},
		"an open string":                             {"SELECT 'a :b", PostgreSQL, nil},
		"an open comment":                            {"SELECT 1 /* :b", PostgreSQL, nil},
		"unbalanced":                                 {"SELECT 1)) + :a", PostgreSQL, []string{"a"}},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			r := []rune(tt.sql)
			for _, p := range Placeholders(tt.sql, tt.syntax) {
				if text := string(r[p.Offset : p.Offset+p.Length]); text != ":"+p.Name {
					t.Errorf("%s is placed at %q", p.Name, text)
				}
				got = append(got, p.Name)
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("Placeholders(%q) = %q, want %q", tt.sql, got, tt.want)
			}
		})
	}
}

func TestPlaceholderAfter(t *testing.T) {
	for name, tt := range map[string]struct {
		sql  string
		want string
	}{
		"a keyword":     {"SELECT 1 limit :n", "LIMIT"},
		"over a line":   {"SELECT 1 FROM\n-- the table\n:t", "FROM"},
		"an operator":   {"SELECT a = :n", ""},
		"a parenthesis": {"SELECT * FROM t WHERE a = (:n)", ""},
		"a part's FROM": {"SELECT extract(year FROM :n)", ""},
		"IS DISTINCT":   {"SELECT 1 WHERE a IS DISTINCT FROM :n", ""},
		"a subquery's":  {"SELECT f((SELECT 1 FROM :n))", "FROM"},
	} {
		t.Run(name, func(t *testing.T) {
			got := Placeholders(tt.sql, PostgreSQL)
			if len(got) != 1 || got[0].After != tt.want {
				t.Errorf("Placeholders(%q) = %+v, want one after %q", tt.sql, got, tt.want)
			}
		})
	}
}

func TestOwnParameter(t *testing.T) {
	for name, tt := range map[string]struct {
		sql    string
		syntax Syntax
		want   string
	}{
		"none":                 {"SELECT :a, '$1', $$ $2 $$, a$3, E'\\'$4' -- $5", PostgreSQL, ""},
		"one":                  {"SELECT :a, $12::int", PostgreSQL, "$12"},
		"in a tag":             {"SELECT $a$ $1 $a$, $2", PostgreSQL, "$2"},
		"a backslash in names": {`SELECT 1 AS "a\", '\' $1', $2 AS "b\"`, oldStrings, "$2"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := OwnParameter(tt.sql, tt.syntax); got != tt.want {
				t.Errorf("OwnParameter(%q) = %q, want %q", tt.sql, got, tt.want)
			}
		})
	}
}

func TestPlaceholderListed(t *testing.T) {
	for name, tt := range map[string]struct {
		sql  string
		want bool
	}{
		"IN":             {"SELECT 1 WHERE a IN (:n)", true},
		"NOT IN":         {"SELECT 1 WHERE a not in( /* x */ :n )", true},
		"beside another": {"SELECT 1 WHERE a IN (1, :n)", false},
		"before another": {"SELECT 1 WHERE a IN (:n, 1)", false},
		"a comparison":   {"SELECT 1 WHERE a = (:n)", false},
		"a call in it":   {"SELECT 1 WHERE a IN (f(:n))", false},
		"a subquery":     {"SELECT 1 WHERE a IN (SELECT b FROM t WHERE c = :n)", false},
		"ANY":            {"SELECT 1 WHERE a = ANY (:n)", false},
	} {
		t.Run(name, func(t *testing.T) {
			got := Placeholders(tt.sql, PostgreSQL)
			if len(got) != 1 || got[0].Listed != tt.want {
				t.Errorf("Placeholders(%q) = %+v, want Listed %v", tt.sql, got, tt.want)
			}
		})
	}
}

func TestTakesParameters(t *testing.T) {
	for name, tt := range map[string]struct {
		sql    string
		syntax Syntax
		want   bool
	}{
		"a query":                  {"/* x */ select 1", PostgreSQL, true},
		"a write":                  {"INSERT INTO t VALUES (1)", Oracle, true},
		"a table":                  {"CREATE TABLE t (a int DEFAULT 1)", PostgreSQL, false},
		"a table of a query":       {"CREATE TABLE t AS SELECT 1", PostgreSQL, true},
		"Oracle's":                 {"CREATE TABLE t AS SELECT 1 FROM dual", Oracle, false},
		"a view":                   {"CREATE VIEW v AS SELECT 1", MySQL, false},
		"a drop":                   {"drop table t", MySQL, false},
		"PostgreSQL's setting":     {"SET work_mem = '1MB'", PostgreSQL, false},
		"MySQL's and SQL Server's": {"SET @a = 1", TSQL, true},
		"a block":                  {"BEGIN NULL; END;", Oracle, true},
		"nothing":                  {"-- x", PostgreSQL, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := TakesParameters(tt.sql, tt.syntax); got != tt.want {
				t.Errorf("TakesParameters(%q) = %v", tt.sql, got)
			}
		})
	}
}

// A scan of any text ends, and places each placeholder on its own text.
func FuzzPlaceholders(f *testing.F) {
	for _, sql := range []string{"SELECT :a", "a[:b", "{'a' :b", "q'[:", "a ? :b", ":a::b", "$$:a"} {
		f.Add(sql)
	}
	f.Fuzz(func(t *testing.T, sql string) {
		for _, syntax := range []Syntax{PostgreSQL, MySQL, SQLite, TSQL, Oracle, ClickHouse, Firebird} {
			r := []rune(sql)
			end := 0
			for _, p := range Placeholders(sql, syntax) {
				if p.Offset < end || string(r[p.Offset:p.Offset+p.Length]) != ":"+p.Name || strings.TrimSpace(p.Name) == "" {
					t.Fatalf("Placeholders(%q) = %+v", sql, p)
				}
				end = p.Offset + p.Length
			}
		}
	})
}
