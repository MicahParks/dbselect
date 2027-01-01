package sqlsplit

import (
	"slices"
	"testing"
)

// A SET of how a session reads its strings holds for the statements under it. One whose words do not tell what it sets
// leaves the reading as it was, and is Unsure.
func TestModesSetMidway(t *testing.T) {
	tests := map[string]struct {
		syntax Syntax
		sql    string
		want   []string
		unsure bool
	}{
		"a backslash is itself": {
			syntax: MySQL, sql: `SET sql_mode = 'NO_BACKSLASH_ESCAPES'; INSERT INTO t VALUES ('C:\'); DELETE FROM t WHERE v = '\'`,
			want: []string{`SET sql_mode = 'NO_BACKSLASH_ESCAPES'`, `INSERT INTO t VALUES ('C:\')`, `DELETE FROM t WHERE v = '\'`},
		},
		"and escapes again": {
			syntax: MySQL, sql: `SET SESSION sql_mode='NO_BACKSLASH_ESCAPES'; SELECT '\'; SET @@session.sql_mode := ''; SELECT '\'; '; SELECT 2`,
			want: []string{`SET SESSION sql_mode='NO_BACKSLASH_ESCAPES'`, `SELECT '\'`, `SET @@session.sql_mode := ''`, `SELECT '\'; '`, `SELECT 2`},
		},
		"double quotes are a name's": {
			syntax: MySQL, sql: `SET @@sql_mode = "strict_all_tables,ansi"; SELECT 1 AS "a\"; SELECT 2 AS "b"`,
			want: []string{`SET @@sql_mode = "strict_all_tables,ansi"`, `SELECT 1 AS "a\"`, `SELECT 2 AS "b"`},
		},
		"a bare word": {
			syntax: MySQL, sql: `SET LOCAL sql_mode = ANSI_QUOTES; SELECT 1 AS "a\"; SELECT 2 AS "b"`,
			want: []string{`SET LOCAL sql_mode = ANSI_QUOTES`, `SELECT 1 AS "a\"`, `SELECT 2 AS "b"`},
		},
		"every other session's": {
			syntax: MySQL, sql: `SET GLOBAL sql_mode = 'NO_BACKSLASH_ESCAPES'; SELECT 'it\'s; 1'`,
			want: []string{`SET GLOBAL sql_mode = 'NO_BACKSLASH_ESCAPES'`, `SELECT 'it\'s; 1'`},
		},
		"a mode read, and kept": {
			syntax: MySQL, sql: `SELECT @@sql_mode; SET @old = @@sql_mode; CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET sql_mode = ''; SELECT 1`,
			want: []string{`SELECT @@sql_mode`, `SET @old = @@sql_mode`, `CREATE TRIGGER g BEFORE INSERT ON t FOR EACH ROW SET sql_mode = ''`, `SELECT 1`},
		},
		"a mode put back": {
			syntax: MySQL, sql: `SET sql_mode = @old; SELECT '\'; '; SELECT 2`, unsure: true,
			want: []string{`SET sql_mode = @old`, `SELECT '\'; '`, `SELECT 2`},
		},
		"a mode worked out": {
			syntax: MySQL, sql: `SET sql_mode = CONCAT(@@sql_mode, ',ANSI_QUOTES'); SELECT 2`, unsure: true,
			want: []string{`SET sql_mode = CONCAT(@@sql_mode, ',ANSI_QUOTES')`, `SELECT 2`},
		},
		"two settings": {
			syntax: MySQL, sql: `SET sql_mode = '', @x = 1; SELECT 2`, unsure: true, want: []string{`SET sql_mode = '', @x = 1`, `SELECT 2`},
		},
		"a dump's comment": {
			syntax: MySQL, sql: `/*!40101 SET sql_mode = 'ANSI' */; SELECT 2`, unsure: true, want: []string{`/*!40101 SET sql_mode = 'ANSI' */`, `SELECT 2`},
		},
		"a prepared text": {
			syntax: MySQL, sql: `PREPARE s FROM 'SET sql_mode = ""'; EXECUTE s; SELECT 2`, unsure: true,
			want: []string{`PREPARE s FROM 'SET sql_mode = ""'`, `EXECUTE s`, `SELECT 2`},
		},
		"a mode's name in other letters": {
			syntax: MySQL, sql: `SET sql_móde = ''; SELECT 2`, unsure: true, want: []string{`SET sql_móde = ''`, `SELECT 2`},
		},
		"a value in other letters": {
			syntax: MySQL, sql: `SET @a = 'é'; UPDATE t SET a = 'é'; SELECT 2`, want: []string{`SET @a = 'é'`, `UPDATE t SET a = 'é'`, `SELECT 2`},
		},
		"PostgreSQL's backslash escapes": {
			syntax: PostgreSQL, sql: `SET standard_conforming_strings = off; SELECT 'it\'s; 1'; SET SESSION standard_conforming_strings TO 'on'; SELECT 'C:\'; SELECT 2`,
			want: []string{`SET standard_conforming_strings = off`, `SELECT 'it\'s; 1'`, `SET SESSION standard_conforming_strings TO 'on'`, `SELECT 'C:\'`, `SELECT 2`},
		},
		"a setting of the transaction": {
			syntax: PostgreSQL, sql: `SET LOCAL standard_conforming_strings = off; SELECT 2`, unsure: true,
			want: []string{`SET LOCAL standard_conforming_strings = off`, `SELECT 2`},
		},
		"a transaction's end": {
			syntax: PostgreSQL, sql: `BEGIN; SET standard_conforming_strings = off; ROLLBACK; SELECT 2`, unsure: true,
			want: []string{`BEGIN`, `SET standard_conforming_strings = off`, `ROLLBACK`, `SELECT 2`},
		},
		"every setting put back": {syntax: PostgreSQL, sql: `RESET ALL; SELECT 2`, unsure: true, want: []string{`RESET ALL`, `SELECT 2`}},
		"another setting":        {syntax: PostgreSQL, sql: `SET search_path = a; COMMIT; SELECT 2`, want: []string{`SET search_path = a`, `COMMIT`, `SELECT 2`}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			items, err := Divide(tt.sql, tt.syntax)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			unsure := false
			for _, it := range items {
				got = append(got, it.SQL)
				unsure = unsure || it.Unsure()
			}
			if !slices.Equal(got, tt.want) || unsure != tt.unsure {
				t.Errorf("got %q, unsure %v\nwant %q, unsure %v", got, unsure, tt.want, tt.unsure)
			}
		})
	}
}

// What a script set above it still holds for a text divided again: the mysql client's delimiter, and psql's variables.
func TestRest(t *testing.T) {
	sql := "DELIMITER //\nSET sql_mode = @m// SELECT 'a\\'// SELECT 1; SELECT 2//\nDELIMITER ;\nSELECT 3; SELECT 4"
	items, err := Divide(sql, MySQL)
	if err != nil || len(items) == 0 || !items[0].Unsure() {
		t.Fatalf("%v, %v", items, err)
	}
	itself := MySQL
	itself.BackslashEscapes = false
	rest, err := items[0].Rest(itself, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range rest {
		got = append(got, it.SQL)
		if string([]rune(sql)[it.Offset:it.Offset+it.Length]) != it.SQL {
			t.Errorf("%q is not at %d", it.SQL, it.Offset)
		}
	}
	if want := []string{`SELECT 'a\'`, "SELECT 1; SELECT 2", "SELECT 3", "SELECT 4"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	sql = "\\set id 7\nSELECT set_config('standard_conforming_strings', 'off', false); SELECT 'it\\'s; ', :id"
	script := Script(sql, PostgreSQL)
	escapes := PostgreSQL
	escapes.BackslashEscapes = true
	if rest, err = script[1].Rest(escapes, true, nil); err != nil || len(rest) != 1 {
		t.Fatalf("%v, %v", rest, err)
	}
	if value, set := rest[0].Variable("id"); !set || value != "7" || len(rest[0].Placeholders()) != 1 {
		t.Errorf("id is %q in %q", value, rest[0].SQL)
	}
}
