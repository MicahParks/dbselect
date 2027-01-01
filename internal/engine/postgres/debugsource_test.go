package postgres

import (
	"fmt"
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestReadPL(t *testing.T) {
	tests := map[string]struct {
		source string
		lines  []int
		first  int
		// after are the lines each line goes on to, and whether the call may end there.
		after    map[int]string
		declared []string
		commits  bool
		empty    bool
		wantErr  bool
	}{
		"plain": {
			source: "\nDECLARE\n  a int := 1; b numeric(10,\n 2) NOT NULL = 2;\nBEGIN\n  a := 1;\n  RETURN a;\nEND",
			lines:  []int{6, 7}, first: 6,
			after:    map[int]string{5: "[6] false", 6: "[7] false", 7: "[] true"},
			declared: []string{"a int 3", "b numeric(10, 2) 3"},
		},
		"on the quote's own line": {source: "BEGIN RETURN 1; END", lines: []int{1}, first: 1, after: map[int]string{1: "[1] true"}},
		"a block first is not the routine's start": {
			source: "\nBEGIN\n  BEGIN\n    a := 1;\n  END;\n  b := 1;\nEND",
			lines:  []int{4, 6}, first: 0, after: map[int]string{4: "[6] false", 6: "[] true"},
		},
		"a NULL first": {source: "\nBEGIN\n  NULL;\n  a := 1;\nEND;", lines: []int{4}, first: 4, after: map[int]string{4: "[] true"}},
		"if": {
			source: "\nBEGIN\n  IF a THEN\n    b := 1;\n  ELSIF (CASE WHEN c THEN d END) THEN\n    NULL;\n  ELSE\n    b := 2;\n  END IF;\n  c := 1;\nEND",
			lines:  []int{3, 4, 8, 10}, first: 3,
			after: map[int]string{3: "[4 8 10] false", 4: "[10] false", 8: "[10] false"},
		},
		"loop": {
			source: "\nBEGIN\n  <<l>>\n  FOR i IN 1..3 LOOP\n    a := 1;\n    CONTINUE WHEN b;\n    EXIT l;\n  END LOOP l;\n  c := 1;\nEND",
			lines:  []int{4, 5, 6, 7, 9}, first: 4,
			after: map[int]string{4: "[5 9] false", 5: "[6] false", 6: "[5 7 9] true", 7: "[5 9] true", 9: "[] true"},
		},
		"handlers": {
			source: "\nBEGIN\n  a := 1;\n  b := 1;\nEXCEPTION\n  WHEN OTHERS THEN\n    c := 1;\n  WHEN no_data_found THEN\n    RETURN;\nEND",
			lines:  []int{3, 4, 7, 9}, first: 3,
			after: map[int]string{3: "[4 7 9] false", 4: "[7 9] true", 7: "[] true", 9: "[] true"},
		},
		"return next goes on": {source: "\nBEGIN\n  RETURN NEXT 1;\n  RETURN QUERY SELECT 1;\n  RETURN;\nEND", lines: []int{3, 4, 5}, first: 3, after: map[int]string{3: "[4] false", 4: "[5] false", 5: "[] true"}},
		"words in strings, comments, and names": {
			source: "\nBEGIN\n  a := 'BEGIN; END'; -- END;\n  \"end\" := $q$ IF x THEN $q$;\n  /* BEGIN /* nested */ */ PERFORM f(begin_at => 1);\nEND",
			lines:  []int{3, 4, 5}, first: 3, after: map[int]string{3: "[4] false", 5: "[] true"},
		},
		"a transaction's end":   {source: "\nBEGIN\n  COMMIT;\n  a := 1;\nEND", lines: []int{3, 4}, first: 3, commits: true},
		"no statement":          {source: "BEGIN END", empty: true},
		"NULL alone":            {source: "BEGIN NULL; END", empty: true},
		"an option and a label": {source: "\n#variable_conflict use_column\n<<outside>>\nBEGIN\n  a := 1;\nEND outside;", lines: []int{5}, first: 5},
		"a cursor and an alias": {
			source: "DECLARE\n c CURSOR (k int) FOR SELECT 1;\n x ALIAS FOR $1;\n \"Odd Name\" t.c%TYPE;\n r t%ROWTYPE;\n k CONSTANT int DEFAULT 1;\nBEGIN\n OPEN c(1);\nEND",
			lines:  []int{8}, first: 8, declared: []string{"c CURSOR (k int) 2", "Odd Name t.c%TYPE 4", "r t%ROWTYPE 5", "k int 6"},
		},
		"cut short":  {source: "BEGIN IF a THEN", wantErr: true},
		"not PL":     {source: "SELECT 1", wantErr: true},
		"no end if":  {source: "BEGIN IF a THEN b := 1; END; END", wantErr: true},
		"no content": {source: "", wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			b, err := readPL(tt.source)
			if err != nil || tt.wantErr {
				if (err != nil) != tt.wantErr {
					t.Fatalf("error = %v, want one: %t", err, tt.wantErr)
				}
				return
			}
			if got := b.lines(); !slices.Equal(got, tt.lines) {
				t.Errorf("lines = %v, want %v", got, tt.lines)
			}
			if got := b.first(); got != tt.first {
				t.Errorf("first = %d, want %d", got, tt.first)
			}
			for line, want := range tt.after {
				lines, ends := b.after(line)
				if got := fmt.Sprint(lines, ends); got != want {
					t.Errorf("after line %d: %s, want %s", line, got, want)
				}
			}
			var declared []string
			for _, d := range b.declared {
				declared = append(declared, fmt.Sprint(d.name, " ", d.dataType, " ", d.line))
			}
			if !slices.Equal(declared, tt.declared) {
				t.Errorf("declared = %q, want %q", declared, tt.declared)
			}
			if b.commits() != tt.commits || b.empty() != tt.empty {
				t.Errorf("commits %t, empty %t, want %t, %t", b.commits(), b.empty(), tt.commits, tt.empty)
			}
		})
	}
}

func TestPLUses(t *testing.T) {
	tests := map[string]struct {
		sql     string
		want    []string
		dynamic bool
	}{
		"insert":              {sql: `INSERT INTO s."T" (a) SELECT f(x) FROM u`, want: []string{"INSERT s.T", "call f"}},
		"update only":         {sql: "UPDATE ONLY t SET a = 1", want: []string{"UPDATE t"}},
		"delete in a WITH":    {sql: "WITH d AS (DELETE FROM t RETURNING *) SELECT 1", want: []string{"call as", "DELETE t"}},
		"merge":               {sql: "MERGE INTO t USING u ON t.a = u.a WHEN MATCHED THEN DO NOTHING", want: []string{"MERGE t"}},
		"truncate two":        {sql: "TRUNCATE TABLE a, b", want: []string{"TRUNCATE a", "TRUNCATE b"}},
		"locks":               {sql: "LOCK TABLE a IN SHARE MODE", want: []string{"LOCK a"}},
		"for update":          {sql: "SELECT 1 FROM t FOR UPDATE", want: []string{"SELECT FOR UPDATE t"}},
		"in a string":         {sql: "a := 'DELETE FROM t'", want: nil},
		"built as it runs":    {sql: "EXECUTE 'DELETE FROM ' || x", dynamic: true},
		"return query":        {sql: "RETURN QUERY UPDATE t SET a = 1 RETURNING a", want: []string{"UPDATE t"}},
		"for in":              {sql: "FOR r IN DELETE FROM t RETURNING a", want: []string{"DELETE t"}},
		"atomic":              {sql: "BEGIN ATOMIC INSERT INTO t SELECT 1; END", want: []string{"INSERT t"}},
		"explain analyze":     {sql: "EXPLAIN ANALYZE DELETE FROM t", want: []string{"DELETE t"}},
		"refresh":             {sql: "REFRESH MATERIALIZED VIEW CONCURRENTLY t", want: []string{"REFRESH t"}},
		"notify":              {sql: "NOTIFY jobs, 'go'", want: []string{"call pg_notify"}},
		"execute of a string": {sql: "EXECUTE 'DELETE FROM t'", dynamic: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			uses, dynamic := plUses(sqlsplit.Tokens(tt.sql, sqlsplit.PostgreSQL))
			var got []string
			for _, u := range uses {
				verb, at := u.verb, ""
				if verb == callVerb {
					verb = "call"
				}
				for i, n := range u.name {
					if i > 0 {
						at += "."
					}
					at += plFold(n)
				}
				got = append(got, verb+" "+at)
			}
			if !slices.Equal(got, tt.want) || dynamic != tt.dynamic {
				t.Errorf("uses = %q, dynamic %t, want %q, %t", got, dynamic, tt.want, tt.dynamic)
			}
		})
	}
}

func TestPLFramesOf(t *testing.T) {
	where := `SQL statement "SELECT 1"
PL/pgSQL function s.inner_one(integer,text) line 4 at PERFORM
PL/pgSQL function inline_code_block line 2 at SQL statement
PL/pgSQL function outer_one() while casting return value to function's return type
SQL function "x" statement 1
PL/pgSQL function outer_two(a.b) line 7 during statement block local variable initialization`
	want := []plFrame{{name: "s.inner_one(integer,text)", line: 4}, {name: "inline_code_block", line: 2}, {name: "outer_one()"}, {name: "outer_two(a.b)", line: 7}}
	if got := plFramesOf(where); !slices.Equal(got, want) {
		t.Errorf("frames = %v, want %v", got, want)
	}
}
