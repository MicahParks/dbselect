package sqlsplit

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

func TestSplit(t *testing.T) {
	cases := map[string]struct {
		syntax  Syntax
		sql     string
		want    []Statement
		wantErr error
	}{
		"empty":            {sql: ""},
		"whitespace only":  {sql: " \n\t"},
		"comment only":     {sql: "-- nothing\n/* here */"},
		"single statement": {sql: "SELECT 1", want: []Statement{{"SELECT 1", 0, 8}}},
		"trailing semicolon and whitespace": {
			sql:  "SELECT 1 ;  \n",
			want: []Statement{{"SELECT 1", 0, 8}},
		},
		"two statements": {
			sql:  "SELECT 1;\nSELECT 2;",
			want: []Statement{{"SELECT 1", 0, 8}, {"SELECT 2", 10, 8}},
		},
		"semicolon inside quotes": {
			sql:  `SELECT 'a;b', "c;d"; SELECT 2`,
			want: []Statement{{`SELECT 'a;b', "c;d"`, 0, 19}, {"SELECT 2", 21, 8}},
		},
		"doubled quote stays inside the string": {
			sql:  `SELECT 'it''s; fine'; SELECT 2`,
			want: []Statement{{`SELECT 'it''s; fine'`, 0, 20}, {"SELECT 2", 22, 8}},
		},
		"escape string with backslash quote": {
			sql:  `SELECT E'a\'b;c'; SELECT 2`,
			want: []Statement{{`SELECT E'a\'b;c'`, 0, 16}, {"SELECT 2", 18, 8}},
		},
		"identifier ending in e is not an escape prefix": {
			sql:  "SELECT name'x';SELECT 2",
			want: []Statement{{"SELECT name'x'", 0, 14}, {"SELECT 2", 15, 8}},
		},
		"dollar quoted body with semicolons": {
			sql: "CREATE FUNCTION f() RETURNS void AS $$ BEGIN PERFORM 1; END; $$ LANGUAGE plpgsql; SELECT 2",
			want: []Statement{
				{"CREATE FUNCTION f() RETURNS void AS $$ BEGIN PERFORM 1; END; $$ LANGUAGE plpgsql", 0, 80},
				{"SELECT 2", 82, 8},
			},
		},
		"the statements of BEGIN ATOMIC are its function's": {
			sql:  "CREATE FUNCTION f(n int) RETURNS int BEGIN ATOMIC SELECT CASE n WHEN 1 THEN 2 END; SELECT 3; END; BEGIN; SELECT 2",
			want: []Statement{{"CREATE FUNCTION f(n int) RETURNS int BEGIN ATOMIC SELECT CASE n WHEN 1 THEN 2 END; SELECT 3; END", 0, 96}, {"BEGIN", 98, 5}, {"SELECT 2", 105, 8}},
		},
		"tagged dollar quote": {
			sql:  "SELECT $tag$a;$$b$tag$; SELECT 2",
			want: []Statement{{"SELECT $tag$a;$$b$tag$", 0, 22}, {"SELECT 2", 24, 8}},
		},
		"a routine's SQL body keeps its semicolons": {
			sql: `CREATE OR REPLACE FUNCTION f(a int) RETURNS int BEGIN ATOMIC INSERT INTO t VALUES (a); SELECT a; END; SELECT 2`,
			want: []Statement{
				{`CREATE OR REPLACE FUNCTION f(a int) RETURNS int BEGIN ATOMIC INSERT INTO t VALUES (a); SELECT a; END`, 0, 100},
				{`SELECT 2`, 102, 8},
			},
		},
		"a procedure's SQL body, a comment in its BEGIN ATOMIC": {
			sql: `create procedure p() begin /* ; */ atomic
 delete from t; -- END;
 end ; select 2`,
			want: []Statement{
				{`create procedure p() begin /* ; */ atomic
 delete from t; -- END;
 end`, 0, 70},
				{`select 2`, 73, 8},
			},
		},
		"an END in a SQL body that closes no body": {
			sql: `CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN x THEN (CASE 1 WHEN 1 THEN 2 END) END FROM t; SELECT 1 AS end; SELECT t.end, 'END;', $$; END;$$, "end;" FROM t; END; SELECT 2`,
			want: []Statement{
				{`CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT CASE WHEN x THEN (CASE 1 WHEN 1 THEN 2 END) END FROM t; SELECT 1 AS end; SELECT t.end, 'END;', $$; END;$$, "end;" FROM t; END`, 0, 177},
				{`SELECT 2`, 179, 8},
			},
		},
		"an empty SQL body": {
			sql: `CREATE PROCEDURE p() BEGIN ATOMIC END; SELECT 2`,
			want: []Statement{
				{`CREATE PROCEDURE p() BEGIN ATOMIC END`, 0, 37},
				{`SELECT 2`, 39, 8},
			},
		},
		"a SQL body with no END goes on": {
			sql: `CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1; SELECT 2`,
			want: []Statement{
				{`CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1; SELECT 2`, 0, 63},
			},
		},
		"a routine of names begin and atomic has no body": {
			sql: `CREATE FUNCTION f(begin atomic) RETURNS int RETURN 1; SELECT 2`,
			want: []Statement{
				{`CREATE FUNCTION f(begin atomic) RETURNS int RETURN 1`, 0, 52},
				{`SELECT 2`, 54, 8},
			},
		},
		"BEGIN outside a routine is a transaction's": {
			sql: `BEGIN; CREATE TABLE f (a int); END; SELECT 2`,
			want: []Statement{
				{`BEGIN`, 0, 5},
				{`CREATE TABLE f (a int)`, 7, 22},
				{`END`, 31, 3},
				{`SELECT 2`, 36, 8},
			},
		},
		"a rule keeps the semicolons in its parentheses": {
			sql: `CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO (INSERT INTO a VALUES (new.id); -- );
 DELETE FROM b WHERE (c = ')')); SELECT 2`,
			want: []Statement{
				{`CREATE OR REPLACE RULE r AS ON INSERT TO t DO ALSO (INSERT INTO a VALUES (new.id); -- );
 DELETE FROM b WHERE (c = ')'))`, 0, 120},
				{`SELECT 2`, 122, 8},
			},
		},
		"a rule of one command": {
			sql: `CREATE RULE r AS ON DELETE TO t DO INSTEAD NOTHING; SELECT 2`,
			want: []Statement{
				{`CREATE RULE r AS ON DELETE TO t DO INSTEAD NOTHING`, 0, 50},
				{`SELECT 2`, 52, 8},
			},
		},
		"a parenthesis left open elsewhere ends at its semicolon": {
			sql: `SELECT (1; SELECT 2`,
			want: []Statement{
				{`SELECT (1`, 0, 9},
				{`SELECT 2`, 11, 8},
			},
		},
		"a T-SQL variable's statements are one": {
			syntax: TSQL,
			sql:    `SELECT 0; DECLARE @id INT = 5; SELECT @ID; /* @id; */ DELETE FROM t WHERE id = 7; SELECT 2`,
			want: []Statement{
				{`SELECT 0`, 0, 8},
				{`DECLARE @id INT = 5; SELECT @ID`, 10, 31},
				{`/* @id; */ DELETE FROM t WHERE id = 7`, 43, 37},
				{`SELECT 2`, 82, 8},
			},
		},
		"what stands between a T-SQL variable's uses is with them": {
			syntax: TSQL,
			sql:    `DECLARE @a INT, @b INT = (SELECT 1); SELECT 1; SET @b = 2; SELECT 3`,
			want: []Statement{
				{`DECLARE @a INT, @b INT = (SELECT 1); SELECT 1; SET @b = 2`, 0, 57},
				{`SELECT 3`, 59, 8},
			},
		},
		"T-SQL variables that overlap are one": {
			syntax: TSQL,
			sql:    `DECLARE @a INT = 1; DECLARE @b INT = @a; SELECT 1; SELECT @b; SELECT 2`,
			want: []Statement{
				{`DECLARE @a INT = 1; DECLARE @b INT = @a; SELECT 1; SELECT @b`, 0, 60},
				{`SELECT 2`, 62, 8},
			},
		},
		"T-SQL variables that do not are apart, and one declared again is another": {
			syntax: TSQL,
			sql:    `DECLARE @a INT = 1; SELECT @a; DECLARE @a INT = 2; SELECT @a`,
			want: []Statement{
				{`DECLARE @a INT = 1; SELECT @a`, 0, 29},
				{`DECLARE @a INT = 2; SELECT @a`, 31, 29},
			},
		},
		"a T-SQL variable after a DECLARE with no semicolon": {
			syntax: TSQL,
			sql:    `DECLARE @a INT = 1; DECLARE @b INT SELECT @b, @a; SELECT 2`,
			want: []Statement{
				{`DECLARE @a INT = 1; DECLARE @b INT SELECT @b, @a`, 0, 48},
				{`SELECT 2`, 50, 8},
			},
		},
		"a T-SQL variable ends with its batch": {
			syntax: TSQL,
			sql: `DECLARE @a INT = 1; SELECT 1;
GO
SELECT @a; SELECT 2`,
			want: []Statement{
				{`DECLARE @a INT = 1`, 0, 18},
				{`SELECT 1`, 20, 8},
				{`SELECT @a`, 33, 9},
				{`SELECT 2`, 44, 8},
			},
		},
		"a T-SQL name in quotes, a server's variable, and a parameter are not the variable": {
			syntax: TSQL,
			sql:    `DECLARE @a INT = 1; SELECT '@a', [@a]; SELECT @@ROWCOUNT; EXEC p @b = 1`,
			want: []Statement{
				{`DECLARE @a INT = 1`, 0, 18},
				{`SELECT '@a', [@a]`, 20, 17},
				{`SELECT @@ROWCOUNT`, 39, 17},
				{`EXEC p @b = 1`, 58, 13},
			},
		},
		"a T-SQL cursor's statements are one": {
			syntax: TSQL,
			sql:    `DECLARE c CURSOR LOCAL FOR SELECT id FROM t; OPEN c; FETCH NEXT FROM c; CLOSE c; DEALLOCATE [c]; SELECT c FROM t`,
			want: []Statement{
				{`DECLARE c CURSOR LOCAL FOR SELECT id FROM t; OPEN c; FETCH NEXT FROM c; CLOSE c; DEALLOCATE [c]`, 0, 95},
				{`SELECT c FROM t`, 97, 15},
			},
		},
		"a T-SQL block is one": {
			syntax: TSQL,
			sql:    `WHILE @@TRANCOUNT > 0 BEGIN COMMIT; SELECT CASE WHEN 1 = 1 THEN 1 END; END; SELECT 2`,
			want: []Statement{
				{`WHILE @@TRANCOUNT > 0 BEGIN COMMIT; SELECT CASE WHEN 1 = 1 THEN 1 END; END`, 0, 74},
				{`SELECT 2`, 76, 8},
			},
		},
		"a T-SQL TRY and its CATCH are one": {
			syntax: TSQL,
			sql:    `BEGIN TRY SELECT 1; END TRY BEGIN CATCH THROW; END CATCH; SELECT 2`,
			want: []Statement{
				{`BEGIN TRY SELECT 1; END TRY BEGIN CATCH THROW; END CATCH`, 0, 56},
				{`SELECT 2`, 58, 8},
			},
		},
		"a T-SQL ELSE goes with its IF": {
			syntax: TSQL,
			sql: `IF 1 = 1 SELECT 1; -- or
ELSE SELECT 2; SELECT 3`,
			want: []Statement{
				{`IF 1 = 1 SELECT 1; -- or
ELSE SELECT 2`, 0, 38},
				{`SELECT 3`, 40, 8},
			},
		},
		"a T-SQL transaction is no block": {
			syntax: TSQL,
			sql:    `BEGIN TRAN; DELETE FROM t; COMMIT; BEGIN /* a */ TRANSACTION x; ROLLBACK`,
			want: []Statement{
				{`BEGIN TRAN`, 0, 10},
				{`DELETE FROM t`, 12, 13},
				{`COMMIT`, 27, 6},
				{`BEGIN /* a */ TRANSACTION x`, 35, 27},
				{`ROLLBACK`, 64, 8},
			},
		},
		"a T-SQL block with no END ends with its batch": {
			syntax: TSQL,
			sql: `BEGIN SELECT 1;
GO
SELECT 2`,
			want: []Statement{
				{`BEGIN SELECT 1;`, 0, 15},
				{`SELECT 2`, 19, 8},
			},
		},
		"positional parameter is not a dollar quote": {
			sql:  "SELECT $1; SELECT 2",
			want: []Statement{{"SELECT $1", 0, 9}, {"SELECT 2", 11, 8}},
		},
		"line comment hides a semicolon": {
			sql:  "SELECT 1 -- ; not here\n; SELECT 2",
			want: []Statement{{"SELECT 1 -- ; not here", 0, 22}, {"SELECT 2", 25, 8}},
		},
		"nested block comment": {
			sql:  "SELECT /* a /* b; */ c; */ 1; SELECT 2",
			want: []Statement{{"SELECT /* a /* b; */ c; */ 1", 0, 28}, {"SELECT 2", 30, 8}},
		},
		"leading comment belongs to the statement": {
			sql:  "-- note\nSELECT 1",
			want: []Statement{{"-- note\nSELECT 1", 0, 16}},
		},
		"offsets count characters not bytes": {
			sql:  "SELECT 'é';  SELECT 2",
			want: []Statement{{"SELECT 'é'", 0, 10}, {"SELECT 2", 13, 8}},
		},
		"empty statements are dropped": {
			sql:  ";; SELECT 1;;",
			want: []Statement{{"SELECT 1", 3, 8}},
		},
		"unterminated string runs to the end": {
			sql:  "SELECT 'abc",
			want: []Statement{{"SELECT 'abc", 0, 11}},
		},
		"MySQL: a backslash escapes a quote": {
			syntax: MySQL,
			sql:    `SELECT 'a\'b;c'; SELECT 2`,
			want:   []Statement{{`SELECT 'a\'b;c'`, 0, 15}, {"SELECT 2", 17, 8}},
		},
		"MySQL: backticks and a hash comment hide semicolons": {
			syntax: MySQL,
			sql:    "SELECT `a;b` # not; here\n; SELECT 2",
			want:   []Statement{{"SELECT `a;b` # not; here", 0, 24}, {"SELECT 2", 27, 8}},
		},
		"MySQL: a dollar sign is no quote and a backslash no meta-command": {
			syntax: MySQL,
			sql:    "SELECT $$; \\d",
			want:   []Statement{{"SELECT $$", 0, 9}, {"\\d", 11, 2}},
		},
		"MySQL: a block comment does not nest": {
			syntax: MySQL,
			sql:    "SELECT /* a /* b */ 1; SELECT 2",
			want:   []Statement{{"SELECT /* a /* b */ 1", 0, 21}, {"SELECT 2", 23, 8}},
		},
		"MySQL: a procedure keeps the semicolons of its body": {
			syntax: MySQL,
			sql:    "CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; SELECT CASE WHEN 1 THEN 2 END; END; SELECT 2",
			want: []Statement{
				{"CREATE PROCEDURE p() BEGIN IF 1 THEN SELECT 1; END IF; SELECT CASE WHEN 1 THEN 2 END; END", 0, 89},
				{"SELECT 2", 91, 8},
			},
		},
		"MySQL: a one-statement trigger ends at its semicolon": {
			syntax: MySQL,
			sql:    "CREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW SET NEW.a = 1; SELECT 2",
			want: []Statement{
				{"CREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW SET NEW.a = 1", 0, 62},
				{"SELECT 2", 64, 8},
			},
		},
		"MySQL: BEGIN as a transaction is a statement": {
			syntax: MySQL,
			sql:    "BEGIN; SELECT 1; COMMIT",
			want:   []Statement{{"BEGIN", 0, 5}, {"SELECT 1", 7, 8}, {"COMMIT", 17, 6}},
		},
		"MySQL: a column named like a program does not open a block": {
			syntax: MySQL,
			sql:    "CREATE TABLE t (`event` INT, begin INT); SELECT 2",
			want:   []Statement{{"CREATE TABLE t (`event` INT, begin INT)", 0, 39}, {"SELECT 2", 41, 8}},
		},
		"SQLite: a trigger keeps the semicolons of its body": {
			syntax: SQLite,
			sql:    "CREATE TRIGGER t AFTER INSERT ON x BEGIN UPDATE y SET n = n + 1; DELETE FROM z; END; SELECT 2",
			want: []Statement{
				{"CREATE TRIGGER t AFTER INSERT ON x BEGIN UPDATE y SET n = n + 1; DELETE FROM z; END", 0, 83},
				{"SELECT 2", 85, 8},
			},
		},
		"SQLite: brackets quote an identifier": {
			syntax: SQLite,
			sql:    "SELECT [a;b] FROM t; SELECT 2",
			want:   []Statement{{"SELECT [a;b] FROM t", 0, 19}, {"SELECT 2", 21, 8}},
		},
		"meta command": {sql: "\\d users", wantErr: ErrMetaCommand},
		"meta command after a statement": {
			sql:     "SELECT 1;\n\\x\nSELECT 2",
			wantErr: ErrMetaCommand,
		},
		"T-SQL: a GO line ends a statement": {
			syntax: TSQL,
			sql:    "SELECT 1\nGO\nSELECT 2\n  go  -- done\n",
			want:   []Statement{{"SELECT 1", 0, 8}, {"SELECT 2", 12, 8}},
		},
		"T-SQL: semicolons end statements in a batch": {
			syntax: TSQL,
			sql:    "SELECT 1; SELECT 2\nGO",
			want:   []Statement{{"SELECT 1", 0, 8}, {"SELECT 2", 10, 8}},
		},
		"T-SQL: GO inside a line, a string, a name, or a comment is not one": {
			syntax: TSQL,
			sql:    "SELECT 'x\nGO\n' AS go, [\nGO\n] /*\nGO\n*/ FROM t GO",
			want:   []Statement{{"SELECT 'x\nGO\n' AS go, [\nGO\n] /*\nGO\n*/ FROM t GO", 0, 47}},
		},
		"T-SQL: GO with a count reaches the server": {
			syntax: TSQL,
			sql:    "SELECT 1\nGO 5",
			want:   []Statement{{"SELECT 1\nGO 5", 0, 13}},
		},
		"T-SQL: a procedure runs to its batch's end": {
			syntax: TSQL,
			sql:    "CREATE OR ALTER PROCEDURE p AS\nBEGIN\n  BEGIN TRAN; SELECT 1; COMMIT;\nEND;\nGO\nEXEC p;",
			want: []Statement{
				{"CREATE OR ALTER PROCEDURE p AS\nBEGIN\n  BEGIN TRAN; SELECT 1; COMMIT;\nEND;", 0, 73},
				{"EXEC p", 77, 6},
			},
		},
		"T-SQL: CREATE PROC and ALTER TRIGGER are programs": {
			syntax: TSQL,
			sql:    "CREATE PROC p AS SELECT 1; SELECT 2\nGO\nALTER TRIGGER t ON x AFTER INSERT AS SELECT 1; SELECT 2",
			want: []Statement{
				{"CREATE PROC p AS SELECT 1; SELECT 2", 0, 35},
				{"ALTER TRIGGER t ON x AFTER INSERT AS SELECT 1; SELECT 2", 39, 55},
			},
		},
		"T-SQL: a trigger named later in a statement is not a program": {
			syntax: TSQL,
			sql:    "ALTER TABLE x ENABLE TRIGGER t; SELECT 2",
			want:   []Statement{{"ALTER TABLE x ENABLE TRIGGER t", 0, 30}, {"SELECT 2", 32, 8}},
		},
		"T-SQL: comments nest": {
			syntax: TSQL,
			sql:    "SELECT /* a /* b; */ c; */ 1; SELECT 2",
			want:   []Statement{{"SELECT /* a /* b; */ c; */ 1", 0, 28}, {"SELECT 2", 30, 8}},
		},
		"ClickHouse: heredocs, nested comments, and hash comments hold semicolons": {
			syntax: ClickHouse,
			sql:    "SELECT $$a;b$$, $t$c;d$t$ /* e /* f; */ g; */ # h;\n; SELECT 2",
			want:   []Statement{{"SELECT $$a;b$$, $t$c;d$t$ /* e /* f; */ g; */ # h;", 0, 50}, {"SELECT 2", 53, 8}},
		},
		"ClickHouse: a backslash escapes in a string and in a name": {
			syntax: ClickHouse,
			sql:    "SELECT 'a\\';b', 1 AS `c\\`;d`; SELECT 2",
			want:   []Statement{{"SELECT 'a\\';b', 1 AS `c\\`;d`", 0, 28}, {"SELECT 2", 30, 8}},
		},
		"Trino: a function's body keeps its semicolons": {
			syntax: Trino,
			sql:    "CREATE FUNCTION f(x bigint) RETURNS bigint BEGIN IF x > 0 THEN RETURN x; END IF; RETURN 0; END; SELECT 'a;b' AS \"c;d\" -- e;\n; SELECT 2",
			want: []Statement{
				{"CREATE FUNCTION f(x bigint) RETURNS bigint BEGIN IF x > 0 THEN RETURN x; END IF; RETURN 0; END", 0, 94},
				{"SELECT 'a;b' AS \"c;d\" -- e;", 96, 27},
				{"SELECT 2", 126, 8},
			},
		},
		"Trino: a backslash escapes nothing, and a comment does not nest": {
			syntax: Trino,
			sql:    "SELECT 'a\\'; SELECT /* b /* c */ 2",
			want:   []Statement{{"SELECT 'a\\'", 0, 11}, {"SELECT /* b /* c */ 2", 13, 21}},
		},
		"MySQL: DO is a statement, and MariaDB's END FOR closes no block": {
			syntax: MySQL,
			sql:    "DO 0; CREATE PROCEDURE p() BEGIN FOR i IN 1..2 DO SELECT i; END FOR; DELETE FROM t; END; SELECT 2",
			want:   []Statement{{"DO 0", 0, 4}, {"CREATE PROCEDURE p() BEGIN FOR i IN 1..2 DO SELECT i; END FOR; DELETE FROM t; END", 6, 81}, {"SELECT 2", 89, 8}},
		},
		"Oracle: a block runs to a lone slash and keeps its END;": {
			syntax: Oracle,
			sql:    "BEGIN\n  NULL;\nEND;\n/\nSELECT 1 FROM dual;",
			want:   []Statement{{"BEGIN\n  NULL;\nEND;", 0, 18}, {"SELECT 1 FROM dual", 21, 18}},
		},
		"Oracle: a unit without a slash runs to the end": {
			syntax: Oracle,
			sql:    "CREATE OR REPLACE PROCEDURE p IS\nBEGIN\n  NULL;\nEND;\nSELECT 1 FROM dual",
			want:   []Statement{{"CREATE OR REPLACE PROCEDURE p IS\nBEGIN\n  NULL;\nEND;\nSELECT 1 FROM dual", 0, 70}},
		},
		"Oracle: a slash ends a statement, and alone it is none": {
			syntax: Oracle,
			sql:    "SELECT 1 FROM dual\n/\nSELECT 2 FROM dual;\n/\n",
			want:   []Statement{{"SELECT 1 FROM dual", 0, 18}, {"SELECT 2 FROM dual", 21, 18}},
		},
		"Oracle: a slash inside a line divides": {
			syntax: Oracle,
			sql:    "SELECT 4 / 2 FROM dual; SELECT 2",
			want:   []Statement{{"SELECT 4 / 2 FROM dual", 0, 22}, {"SELECT 2", 24, 8}},
		},
		"Oracle: q-quotes hold semicolons and quotes": {
			syntax: Oracle,
			sql:    "SELECT q'[it's; ok]', nq'{a;b}' FROM dual; SELECT 2",
			want:   []Statement{{"SELECT q'[it's; ok]', nq'{a;b}' FROM dual", 0, 41}, {"SELECT 2", 43, 8}},
		},
		"Oracle: a view that selects a column named type is no unit": {
			syntax: Oracle,
			sql:    "CREATE VIEW v AS SELECT type FROM t; SELECT 2",
			want:   []Statement{{"CREATE VIEW v AS SELECT type FROM t", 0, 35}, {"SELECT 2", 37, 8}},
		},
		"Oracle: a type and a query's WITH FUNCTION are units": {
			syntax: Oracle,
			sql:    "CREATE TYPE pt AS OBJECT (x NUMBER);\n/\nWITH FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END;\nSELECT f FROM dual\n/",
			want: []Statement{
				{"CREATE TYPE pt AS OBJECT (x NUMBER);", 0, 36},
				{"WITH FUNCTION f RETURN NUMBER IS BEGIN RETURN 1; END;\nSELECT f FROM dual", 39, 72},
			},
		},
		"Oracle: a slash in a string or a comment is no end": {
			syntax: Oracle,
			sql:    "SELECT '\n/\n' FROM dual /*\n/\n*/; SELECT 2",
			want:   []Statement{{"SELECT '\n/\n' FROM dual /*\n/\n*/", 0, 30}, {"SELECT 2", 32, 8}},
		},
		"Firebird: a procedure keeps its declarations' and body's semicolons": {
			syntax: Firebird,
			sql:    "CREATE PROCEDURE p AS DECLARE v INTEGER; BEGIN v = 1; END; SELECT 2 FROM RDB$DATABASE",
			want: []Statement{
				{"CREATE PROCEDURE p AS DECLARE v INTEGER; BEGIN v = 1; END", 0, 57},
				{"SELECT 2 FROM RDB$DATABASE", 59, 26},
			},
		},
		"Firebird: an execute block's subroutine and CASE end no statement": {
			syntax: Firebird,
			sql:    "EXECUTE BLOCK RETURNS (o INTEGER) AS DECLARE PROCEDURE s AS BEGIN EXIT; END DECLARE v INTEGER; BEGIN o = CASE WHEN 1 = 1 THEN 1 END; SUSPEND; END; SELECT 2",
			want: []Statement{
				{"EXECUTE BLOCK RETURNS (o INTEGER) AS DECLARE PROCEDURE s AS BEGIN EXIT; END DECLARE v INTEGER; BEGIN o = CASE WHEN 1 = 1 THEN 1 END; SUSPEND; END", 0, 145},
				{"SELECT 2", 147, 8},
			},
		},
		"Firebird: a module without a body, and EXECUTE PROCEDURE, end at their semicolon": {
			syntax: Firebird,
			sql:    "ALTER TRIGGER t INACTIVE; EXECUTE PROCEDURE p; CREATE VIEW v AS SELECT 1 AS a FROM RDB$DATABASE; SELECT 2",
			want: []Statement{
				{"ALTER TRIGGER t INACTIVE", 0, 24},
				{"EXECUTE PROCEDURE p", 26, 19},
				{"CREATE VIEW v AS SELECT 1 AS a FROM RDB$DATABASE", 47, 48},
				{"SELECT 2", 97, 8},
			},
		},
		"Firebird: a package body's routines run to its last END": {
			syntax: Firebird,
			sql:    "CREATE OR ALTER PACKAGE BODY k AS BEGIN PROCEDURE a AS BEGIN EXIT; END FUNCTION b RETURNS INT AS BEGIN RETURN 1; END END; SELECT 2",
			want: []Statement{
				{"CREATE OR ALTER PACKAGE BODY k AS BEGIN PROCEDURE a AS BEGIN EXIT; END FUNCTION b RETURNS INT AS BEGIN RETURN 1; END END", 0, 120},
				{"SELECT 2", 122, 8},
			},
		},
		"MySQL: DELIMITER sets the terminator to its line's end and is no statement": {
			syntax: MySQL,
			sql:    "SELECT 1;\n-- one\ndelimiter $$\nCREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN SET NEW.a = 1; END\n$$\nDELIMITER ;\nSELECT delimiter FROM t; SELECT 2",
			want: []Statement{
				{"SELECT 1", 0, 8},
				{"CREATE TRIGGER t BEFORE INSERT ON x FOR EACH ROW BEGIN SET NEW.a = 1; END", 30, 73},
				{"SELECT delimiter FROM t", 119, 23},
				{"SELECT 2", 144, 8},
			},
		},
		"Firebird: SET TERM sets the terminator and is no statement": {
			syntax: Firebird,
			sql:    "SET TERM ^ ;\nCREATE TRIGGER t FOR x AS BEGIN NEW.a = 1; END^\nSET TERM ; ^\nSELECT 'a^b' FROM RDB$DATABASE; SELECT 2",
			want: []Statement{
				{"CREATE TRIGGER t FOR x AS BEGIN NEW.a = 1; END", 13, 46},
				{"SELECT 'a^b' FROM RDB$DATABASE", 74, 30},
				{"SELECT 2", 106, 8},
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			syntax := tc.syntax
			if syntax == (Syntax{}) {
				syntax = PostgreSQL
			}
			got, err := Split(tc.sql, syntax)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("error = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %#v\nwant %#v", got, tc.want)
			}
		})
	}
}

func TestCutLead(t *testing.T) {
	for name, tc := range map[string]struct {
		sql   string
		words []string
		lead  []string
		rest  string
	}{
		"the words it starts with":      {sql: "explain Analyze SELECT 1", words: []string{"EXPLAIN", "ANALYZE"}, lead: []string{"EXPLAIN", "ANALYZE"}, rest: " SELECT 1"},
		"past space and comments":       {sql: " -- one\n/* two */ EXPLAIN/**/ANALYZE (x)", words: []string{"EXPLAIN", "ANALYZE"}, lead: []string{"EXPLAIN", "ANALYZE"}, rest: " (x)"},
		"a word that is none of them":   {sql: "EXPLAIN SELECT 1", words: []string{"ANALYZE"}, rest: "EXPLAIN SELECT 1"},
		"a longer word is another word": {sql: "EXPLAINED", words: []string{"EXPLAIN"}, rest: "EXPLAINED"},
		"a quoted name is no word":      {sql: `"EXPLAIN" x`, words: []string{"EXPLAIN"}, rest: `"EXPLAIN" x`},
		"every word taken":              {sql: "EXPLAIN", words: []string{"EXPLAIN"}, lead: []string{"EXPLAIN"}},
	} {
		t.Run(name, func(t *testing.T) {
			lead, rest := CutLead(tc.sql, PostgreSQL, tc.words...)
			if !reflect.DeepEqual(lead, tc.lead) || rest != tc.rest {
				t.Fatalf("CutLead = %q, %q", lead, rest)
			}
		})
	}
}

func TestCutParens(t *testing.T) {
	for name, tc := range map[string]struct {
		sql    string
		inside string
		rest   string
		found  bool
	}{
		"a list":                     {sql: " (ANALYZE, BUFFERS) SELECT (1)", inside: "ANALYZE, BUFFERS", rest: " SELECT (1)", found: true},
		"a list in a list":           {sql: "((SELECT 1), 2) x", inside: "(SELECT 1), 2", rest: " x", found: true},
		"a parenthesis in a string":  {sql: "(')', \")\", $$)$$) x", inside: "')', \")\", $$)$$", rest: " x", found: true},
		"a parenthesis in a comment": {sql: "/* ( */ (a -- )\n) x", inside: "a -- )\n", rest: " x", found: true},
		"anything else":              {sql: "SELECT (1)", rest: "SELECT (1)"},
		"a list that never closes":   {sql: "(a, (b)", rest: "(a, (b)"},
		"nothing":                    {},
	} {
		t.Run(name, func(t *testing.T) {
			inside, rest, found := CutParens(tc.sql, PostgreSQL)
			if inside != tc.inside || rest != tc.rest || found != tc.found {
				t.Fatalf("CutParens = %q, %q, %v", inside, rest, found)
			}
		})
	}
}

func TestHasWord(t *testing.T) {
	cases := map[string]struct {
		sql  string
		want bool
	}{
		"a clause":              {sql: "INSERT INTO t (a) VALUES (1) returning a", want: true},
		"in a string":           {sql: "INSERT INTO t (a) VALUES ('RETURNING')"},
		"a quoted name":         {sql: `UPDATE t SET "RETURNING" = 1`},
		"in a comment":          {sql: "DELETE FROM t -- RETURNING\n/* RETURNING */"},
		"part of a longer word": {sql: "UPDATE returning_log SET a = 1"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := HasWord(tc.sql, Firebird, "RETURNING"); got != tc.want {
				t.Fatalf("HasWord = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestAt(t *testing.T) {
	sql := "-- one\nSELECT 1;\n\nSELECT 'é';  \nSELECT 3"
	stmts, err := Split(sql, PostgreSQL)
	if err != nil || len(stmts) != 3 {
		t.Fatalf("Split = %v, %v", stmts, err)
	}
	cases := map[string]struct {
		cursor int
		want   string
	}{
		"before everything":                {cursor: 0, want: "-- one\nSELECT 1"},
		"inside the first":                 {cursor: 10, want: "-- one\nSELECT 1"},
		"after a semicolon":                {cursor: 16, want: "-- one\nSELECT 1"},
		"on the blank line between":        {cursor: 17, want: "-- one\nSELECT 1"},
		"at a statement's first character": {cursor: 18, want: "SELECT 'é'"},
		"after a character of two bytes":   {cursor: 27, want: "SELECT 'é'"},
		"in the trailing white space":      {cursor: 31, want: "SELECT 'é'"},
		"at the end":                       {cursor: len([]rune(sql)), want: "SELECT 3"},
		"past the end":                     {cursor: 1000, want: "SELECT 3"},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			if got := At(stmts, tt.cursor).SQL; got != tt.want {
				t.Errorf("At(%d) = %q, want %q", tt.cursor, got, tt.want)
			}
		})
	}
}

func TestNames(t *testing.T) {
	cases := map[string]struct {
		sql    string
		syntax Syntax
		want   []Name
	}{
		"bare words and a call": {
			sql:    "ifNull(score, 0) >= 0 AND kind IN ('cat')",
			syntax: ClickHouse,
			want:   []Name{{Text: "ifNull", Called: true}, {Text: "score"}, {Text: "AND"}, {Text: "kind"}, {Text: "IN", Called: true}},
		},
		"names in backticks and double quotes, escaped": {
			sql:    "`a``b` > 0 AND \"c\\\"d\" < `e\\`f`",
			syntax: ClickHouse,
			want:   []Name{{Text: "a`b", Quoted: true}, {Text: "AND"}, {Text: `c"d`, Quoted: true}, {Text: "e`f", Quoted: true}},
		},
		"a double-quoted string": {
			sql:    "(`score` >= 0) and \"score\" <> `kind`",
			syntax: MySQL,
			want:   []Name{{Text: "score", Quoted: true}, {Text: "and"}, {Text: "kind", Quoted: true}},
		},
		"a name in brackets": {
			sql:    "([qty]>(0) AND [a]]b]<>'[c]')",
			syntax: TSQL,
			want:   []Name{{Text: "qty", Quoted: true}, {Text: "AND"}, {Text: "a]b", Quoted: true}},
		},
		"comments and numbers": {
			sql:    "x > 1e5 -- y\n/* z */ AND 0x1F < w",
			syntax: Firebird,
			want:   []Name{{Text: "x"}, {Text: "AND"}, {Text: "w"}},
		},
		"a call after white space": {
			sql:    "UPPER (name) = name",
			syntax: Trino,
			want:   []Name{{Text: "UPPER", Called: true}, {Text: "name"}, {Text: "name"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := Names(tc.sql, tc.syntax); !slices.Equal(got, tc.want) {
				t.Fatalf("Names = %+v, want %+v", got, tc.want)
			}
		})
	}
}
