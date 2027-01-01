package engine

import (
	"errors"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestScript(t *testing.T) {
	cursor := func(sql string) (string, *int) {
		at := strings.Index(sql, "|")
		if at < 0 {
			return sql, nil
		}
		return sql[:at] + sql[at+1:], &at
	}
	for name, tt := range map[string]struct {
		syntax  sqlsplit.Syntax
		sql     string
		p       ExecParams
		runs    []string
		refused string
	}{
		"commands and statements":      {sqlsplit.PostgreSQL, "\\x\nSELECT 1;\n\\dt", ExecParams{}, []string{"\\x", "SELECT 1", "\\dt"}, ""},
		"what ends the script":         {sqlsplit.PostgreSQL, "SELECT 1;\n\\q\nSELECT 2;", ExecParams{}, []string{"SELECT 1", "\\q"}, ""},
		"a refusal under what ends it": {sqlsplit.PostgreSQL, "\\q\n\\! rm", ExecParams{}, nil, "line 2: \\!"},
		"the one at the cursor":        {sqlsplit.PostgreSQL, "\\! rm\nSELECT |1;", ExecParams{}, []string{"SELECT 1"}, ""},
		"a refused one at the cursor":  {sqlsplit.PostgreSQL, "SELECT 1;\n\\i |x.sql", ExecParams{}, nil, "line 2: \\i"},
		"two for an export":            {sqlsplit.PostgreSQL, "\\dt\nSELECT 1", ExecParams{Single: true}, nil, "one statement"},
		"one and a setting for it":     {sqlsplit.PostgreSQL, "\\x\nSELECT 1", ExecParams{Single: true}, []string{"\\x", "SELECT 1"}, ""},
		"a command's plan":             {sqlsplit.PostgreSQL, "\\dt", ExecParams{Explain: dbselectv1.ExplainMode_EXPLAIN_MODE_PLAN}, nil, "has no plan"},
		"EXECUTE confirmed":            {sqlsplit.Oracle, "PROMPT hi\nEXEC tidy(1)", ExecParams{ConfirmWrites: true}, nil, "may write"},
		"a describe confirms nothing":  {sqlsplit.Oracle, "DESC people", ExecParams{ConfirmWrites: true}, []string{"DESC people"}, ""},
		"a variable for a value":       {sqlsplit.Oracle, "DEFINE n = 5\nSELECT &n FROM dual;", ExecParams{}, []string{"DEFINE n = 5", "SELECT &n FROM dual"}, ""},
		"a variable for a name":        {sqlsplit.Oracle, "DEFINE t = people\nSELECT * FROM &t;", ExecParams{}, nil, "line 2: &t: it stands where a name goes"},
		"a variable never set":         {sqlsplit.Oracle, "SELECT &n FROM dual;", ExecParams{}, nil, "no value was given for &n"},
		"a variable of loose text":     {sqlsplit.PostgreSQL, "\\set w 'id > 1'\nSELECT 1 WHERE :w;", ExecParams{}, nil, "line 2: :w: it is set to text"},
		"one as a string":              {sqlsplit.PostgreSQL, "\\set w 'id > 1'\nSELECT :'w';", ExecParams{}, []string{"\\set w 'id > 1'", "SELECT :'w'"}, ""},
		"a bare one for a name":        {sqlsplit.PostgreSQL, "\\set t people\nTABLE x; SELECT * FROM :t;", ExecParams{}, nil, `write :"t"`},
		"nothing":                      {sqlsplit.PostgreSQL, "-- only this", ExecParams{}, nil, "no statement"},
	} {
		t.Run(name, func(t *testing.T) {
			p := tt.p
			p.SQL, p.Cursor = cursor(tt.sql)
			p.Commands, p.AskParameters = true, true
			items, err := p.Script(tt.syntax)
			if tt.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tt.refused) || items != nil {
					t.Fatalf("Script = %v, %v; want %q", items, err, tt.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, it := range items {
				got = append(got, strings.TrimSpace(string([]rune(p.SQL)[it.Offset:it.Offset+it.Length])))
			}
			if !slices.Equal(got, tt.runs) {
				t.Errorf("runs %q", got)
			}
		})
	}
}

// Without Commands, as an AI client's call and a chart are, a command is the statement's text it always was.
func TestScriptWithoutCommands(t *testing.T) {
	if _, err := (ExecParams{SQL: "\\dt"}).Script(sqlsplit.PostgreSQL); !errors.Is(err, sqlsplit.ErrMetaCommand) {
		t.Errorf("a psql command: %v", err)
	}
	for name, tt := range map[string]struct {
		syntax sqlsplit.Syntax
		sql    string
	}{
		"SQL*Plus's": {sqlsplit.Oracle, "EXEC tidy(1)"},
		"a variable": {sqlsplit.Oracle, "SELECT &n FROM dual"},
		"a file's":   {sqlsplit.Oracle, "@more.sql"},
		"sqlcmd's":   {sqlsplit.TSQL, ":r more.sql"},
	} {
		items, err := ExecParams{SQL: tt.sql}.Script(tt.syntax)
		if err != nil || len(items) != 1 || items[0].Command != nil || items[0].SQL != tt.sql || len(items[0].Placeholders()) != 0 {
			t.Errorf("%s: %+v, %v", name, items, err)
		}
	}
}

func TestBindScript(t *testing.T) {
	for name, tt := range map[string]struct {
		syntax sqlsplit.Syntax
		sql    string
		given  []*dbselectv1.QueryParameter
		want   string
		args   []any
		bad    bool
	}{
		"psql's three":           {sqlsplit.PostgreSQL, "\\set n 5\n\\set s 'it''s'\nSELECT :n, :'s', :\"s\"", nil, `SELECT CAST($1 AS int), $2, "it's"`, []any{"5", "it's"}, false},
		"a name that would end":  {sqlsplit.PostgreSQL, "\\set s 'a\"; DROP TABLE t; --'\nTABLE :\"s\"", nil, `TABLE "a""; DROP TABLE t; --"`, nil, false},
		"a string that would":    {sqlsplit.PostgreSQL, "\\set s 'a''; DROP TABLE t; --'\nSELECT :'s'", nil, "SELECT $1", []any{"a'; DROP TABLE t; --"}, false},
		"a literal":              {sqlsplit.PostgreSQL, "\\set s '\\'a b\\''\nSELECT :s", nil, "SELECT $1", []any{"a b"}, false},
		"a name asked for":       {sqlsplit.PostgreSQL, "TABLE :\"s\"", []*dbselectv1.QueryParameter{param("s", auto, "My t")}, `TABLE "My t"`, nil, false},
		"a name of nothing":      {sqlsplit.PostgreSQL, "TABLE :\"s\"", []*dbselectv1.QueryParameter{param("s", text, "")}, "", nil, true},
		"SQL*Plus's in a string": {sqlsplit.Oracle, "DEFINE d = 'X''Y'\nSELECT 'a &d b' FROM t WHERE c = '&d'", nil, "SELECT ('a '||$1||' b') FROM t WHERE c = $1", []any{"X''Y"}, false},
		"EXECUTE":                {sqlsplit.Oracle, "DEFINE d = 3\nEXEC tidy(&d)", nil, "BEGIN tidy(CAST($1 AS int)); END;", []any{"3"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := ExecParams{SQL: tt.sql, Commands: true, AskParameters: true, Parameters: tt.given}
			items, err := p.Script(tt.syntax)
			if err != nil {
				t.Fatal(err)
			}
			b := dollars
			b.Syntax = tt.syntax
			got, err := p.Bind(items[len(items)-1], b)
			if tt.bad {
				if !errors.Is(err, ErrParameterValue) {
					t.Fatalf("Bind = %v, %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.SQL != tt.want || !slices.Equal(got.Args, tt.args) {
				t.Errorf("Bind = %q, %q", got.SQL, got.Args)
			}
		})
	}
}

// An error in EXECUTE's block is marked in the command as it was written.
func TestExecutePosition(t *testing.T) {
	const sql = "PROMPT x\nEXEC tidy(nope)"
	p := ExecParams{SQL: sql, Commands: true, AskParameters: true}
	items, err := p.Script(sqlsplit.Oracle)
	if err != nil {
		t.Fatal(err)
	}
	b := dollars
	b.Syntax = sqlsplit.Oracle
	bound, err := p.Bind(items[1], b)
	if err != nil {
		t.Fatal(err)
	}
	var at uint32
	send := bound.Send(func(e *dbselectv1.ExecuteQueryResponse) error {
		at = e.GetFailed().GetError().GetPosition()
		return nil
	})
	position := uint32(strings.Index(bound.SQL, "nope") + 1)
	if err := Fail(send, 0, dbselectv1.QueryError_builder{Position: &position}.Build()); !errors.Is(err, ErrStop) {
		t.Fatal(err)
	}
	if want := uint32(strings.Index("EXEC tidy(nope)", "nope") + 1); at != want {
		t.Errorf("position = %d, want %d", at, want)
	}
}

func TestRepeat(t *testing.T) {
	batch := func(send Send, fails bool) error {
		for _, e := range []*dbselectv1.ExecuteQueryResponse_builder{
			{Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(3)}.Build()},
			{ResultDone: dbselectv1.ResultDone_builder{Index: proto.Uint32(3)}.Build()},
			{Columns: dbselectv1.ResultColumns_builder{Index: proto.Uint32(3), Result: proto.Uint32(1)}.Build()},
		} {
			if err := send(e.Build()); err != nil {
				return err
			}
		}
		if fails {
			return Fail(send, 3, &dbselectv1.QueryError{})
		}
		return send(dbselectv1.ExecuteQueryResponse_builder{Done: dbselectv1.StatementDone_builder{Index: proto.Uint32(3), RowCount: proto.Uint64(7), CommandTag: proto.String("INSERT 2"), RowsAffected: proto.Uint64(2)}.Build()}.Build())
	}
	for name, tt := range map[string]struct {
		times, fails int
		sets, ends   int
		tag, hint    string
	}{
		"once":            {1, 0, 2, 1, "INSERT 2", ""},
		"three times":     {3, 0, 6, 5, "INSERT 6 ×3", ""},
		"the second bad":  {3, 2, 4, 3, "", "failed the 2nd of 3 times"},
		"past what shows": {60, 0, joinedSets, joinedSets - 1, "INSERT 120 ×60, the first 100 results shown", ""},
	} {
		t.Run(name, func(t *testing.T) {
			sets, ends, ran := 0, 0, 0
			var tag, hint string
			err := Repeat(sqlsplit.Item{Repeat: tt.times}, 3, func(e *dbselectv1.ExecuteQueryResponse) error {
				switch {
				case e.HasColumns():
					if int(e.GetColumns().GetResult()) != sets {
						t.Errorf("result %d began after %d", e.GetColumns().GetResult(), sets)
					}
					sets++
				case e.HasResultDone():
					if int(e.GetResultDone().GetResult()) != ends || e.GetResultDone().GetIndex() != 3 {
						t.Errorf("result %d ended after %d", e.GetResultDone().GetResult(), ends)
					}
					ends++
				case e.HasDone():
					tag = e.GetDone().GetCommandTag()
				case e.HasFailed():
					hint = e.GetFailed().GetError().GetHint()
				}
				return nil
			}, func(send Send) error {
				ran++
				return batch(send, ran == tt.fails)
			})
			if err != nil && !errors.Is(err, ErrStop) {
				t.Fatal(err)
			}
			if sets != tt.sets || ends != tt.ends || tag != tt.tag || !strings.Contains(hint, tt.hint) || (tt.hint == "") != (hint == "") {
				t.Errorf("%d results, %d ended, tag %q, hint %q", sets, ends, tag, hint)
			}
			if want := max(tt.fails, 1); tt.fails > 0 && ran != want {
				t.Errorf("ran %d times", ran)
			}
		})
	}
}

func TestScriptConfirmNoWhere(t *testing.T) {
	tests := map[string]struct {
		syntax sqlsplit.Syntax
		sql    string
		// want are the statements as sent, and times each runs.
		want  []string
		times int
	}{
		"after psql's commands":           {sqlsplit.PostgreSQL, "\\timing on\n\\echo hi\nDELETE FROM a;\nDELETE FROM b WHERE id = 1;", []string{"DELETE FROM a"}, 0},
		"a value set by the script":       {sqlsplit.PostgreSQL, "\\set v 1\nUPDATE a SET n = :v;", []string{"UPDATE a SET n = :v"}, 0},
		"after SQL*Plus's":                {sqlsplit.Oracle, "SET ECHO ON\nPROMPT hi\nDELETE FROM a;", []string{"DELETE FROM a"}, 0},
		"in the block EXECUTE makes":      {sqlsplit.Oracle, "EXEC DELETE FROM a", []string{"BEGIN DELETE FROM a; END;"}, 0},
		"in a batch that repeats":         {sqlsplit.TSQL, "DELETE FROM a\nGO 5", []string{"DELETE FROM a"}, 5},
		"one that has a WHERE is not one": {sqlsplit.TSQL, "DELETE FROM a WHERE id = 1\nGO 5", nil, 0},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			p := ExecParams{SQL: tc.sql, Commands: true, ConfirmNoWhere: true}
			_, err := p.Script(tc.syntax)
			refusal, asked := errors.AsType[*WritesNeedConfirming](err)
			if !asked {
				if err != nil || len(tc.want) > 0 {
					t.Fatalf("Script = %v, want a refusal of %q", err, tc.want)
				}
				return
			}
			var got []string
			for _, n := range refusal.NoWhere {
				got = append(got, n.Statement.SQL)
				if n.Repeat != tc.times {
					t.Errorf("%q runs %d times, want %d", n.Statement.SQL, n.Repeat, tc.times)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("refused %q, want %q", got, tc.want)
			}
		})
	}
}

// TestScriptCost asks of scripts four times as long as others: what it takes to judge one grows as the script does, not
// as its square, in which a dump of a few thousand routines takes minutes.
func TestScriptCost(t *testing.T) {
	routine := "/*!50003 SET @saved_sql_mode = @@sql_mode */ ;\n/*!50003 SET sql_mode = 'NO_ENGINE_SUBSTITUTION' */ ;\nDELIMITER ;;\n" +
		"CREATE PROCEDURE p()\nBEGIN\n  UPDATE t SET a = 1 WHERE b = 2;\nEND ;;\nDELIMITER ;\n/*!50003 SET sql_mode = @saved_sql_mode */ ;\n"
	for name, tt := range map[string]struct {
		part   string
		syntax sqlsplit.Syntax
	}{
		"a dump of routines":      {part: routine, syntax: sqlsplit.MySQL},
		"blocks that set a mode":  {part: "BEGIN; SET LOCAL standard_conforming_strings = off; SELECT 1; COMMIT;\n", syntax: sqlsplit.PostgreSQL},
		"statements and no modes": {part: "INSERT INTO t VALUES (1);\n", syntax: sqlsplit.PostgreSQL},
	} {
		t.Run(name, func(t *testing.T) {
			cost := func(parts int) uint64 {
				p := ExecParams{SQL: strings.Repeat(tt.part, parts), ConfirmNoWhere: true}
				var before, after runtime.MemStats
				runtime.ReadMemStats(&before)
				var asked *WritesNeedConfirming
				if _, err := p.Script(tt.syntax); err != nil && !errors.As(err, &asked) {
					t.Fatal(err)
				}
				runtime.ReadMemStats(&after)
				return after.TotalAlloc - before.TotalAlloc
			}
			if short, long := cost(50), cost(200); long > 6*short {
				t.Errorf("%d bytes for 50 parts and %d for 200", short, long)
			}
		})
	}
}

// TestSpans takes in no two statements that overlap, in whatever order they come.
func TestSpans(t *testing.T) {
	var s spans
	for _, tt := range []struct {
		offset, length int
		want           bool
	}{{10, 5, true}, {20, 5, true}, {0, 10, true}, {15, 5, true}, {10, 5, false}, {12, 1, false}, {24, 3, false}, {8, 30, false}, {25, 1, true}, {10, 1, false}} {
		if got := s.add(sqlsplit.Statement{Offset: tt.offset, Length: tt.length}); got != tt.want {
			t.Errorf("%d+%d: %v", tt.offset, tt.length, got)
		}
	}
	if len(s) != 5 || !slices.IsSortedFunc(s, func(a, b sqlsplit.Statement) int { return a.Offset - b.Offset }) {
		t.Errorf("%v", s)
	}
}

// TestReread runs random scripts whose statements change how the session reads the rest, and compares what runs with what
// does when the rest is divided again after every statement.
func TestReread(t *testing.T) {
	kinds := map[string]struct {
		syntax sqlsplit.Syntax
		parts  []string
	}{
		"PostgreSQL": {sqlsplit.PostgreSQL, []string{
			"SELECT mode('on');", "SELECT mode('off');", "SET standard_conforming_strings = on;", "SET standard_conforming_strings = off;",
			"SELECT 'a\\'; SELECT '; SELECT 2; --'\n", "SELECT 'it\\'s; 1';", "SELECT 3;", "\\set v 1\n", "SELECT :v;", "SELECT '",
		}},
		"MySQL": {sqlsplit.MySQL, []string{
			"SET sql_mode = mode('on');", "SET sql_mode = mode('off')//", "SET sql_mode = mode('off');", "SELECT 'a\\'; SELECT '; SELECT 2; -- '\n",
			"SELECT 'it\\'s; 1';", "SELECT 3;", "\nDELIMITER //\n", "\nDELIMITER ;\n", "SELECT 4//", "SELECT '",
		}},
	}
	for name, tt := range kinds {
		t.Run(name, func(t *testing.T) {
			for seed := range uint64(3000) {
				r := rand.New(rand.NewPCG(seed, 1))
				var script strings.Builder
				for range 2 + r.IntN(12) {
					script.WriteString(tt.parts[r.IntN(len(tt.parts))])
				}
				run := func(again bool) (ran []string) {
					p := ExecParams{SQL: script.String(), Commands: true}
					items, err := p.Script(tt.syntax)
					if err != nil {
						return []string{err.Error()}
					}
					session, reread := tt.syntax, p.Reread(items)
					for len(items) > 0 {
						it := items[0]
						items = items[1:]
						ran = append(ran, it.SQL)
						switch {
						case it.Command != nil:
							continue
						case strings.Contains(it.SQL, "mode('on')"), strings.HasSuffix(it.SQL, "= on"):
							session.BackslashEscapes = tt.syntax.BackslashEscapes
						case strings.Contains(it.SQL, "mode('off')"), strings.HasSuffix(it.SQL, "= off"):
							session.BackslashEscapes = !tt.syntax.BackslashEscapes
						}
						if again && len(items) > 0 {
							items, err = it.Rest(session, true, nil)
							items = ended(items)
						} else {
							items, err = reread(it, items, session)
						}
						if err != nil {
							return append(ran, err.Error())
						}
					}
					return ran
				}
				got, want := run(false), run(true)
				// A reading that holds what is refused ends the run.
				if last := len(got) - 1; strings.HasPrefix(got[last], "the run stopped here") {
					got, want = got[:last], want[:min(last, len(want))]
				}
				if !slices.Equal(got, want) {
					t.Fatalf("%q runs\n%q\nwant\n%q", script.String(), got, want)
				}
			}
		})
	}
}

// TestRereadAsks runs on in another reading than the one predicted: a write that overlaps one agreed to was asked about.
func TestRereadAsks(t *testing.T) {
	tests := map[string]struct {
		sql     string
		asked   Asked
		stopped string
	}{
		"nothing that writes":             {`SELECT f(); SELECT 'a\'; SELECT '; SELECT 2; --'`, Asked{Writes: true, NoWhere: true}, ""},
		"a write":                         {`SELECT f(); SELECT 'a\'; SELECT '; INSERT INTO t VALUES (1); --'`, Asked{Writes: true}, "INSERT INTO t"},
		"a write that is not asked about": {`SELECT f(); SELECT 'a\'; SELECT '; INSERT INTO t VALUES (1); --'`, Asked{NoWhere: true}, ""},
		"a write beside one agreed to":    {`SELECT f(); DELETE FROM u; SELECT 'a\'; SELECT '; DELETE FROM t; --'`, Asked{NoWhere: true}, "DELETE FROM t"},
		"a write agreed to":               {`SELECT f(); INSERT INTO t VALUES ('it\'s'), ('; 2')`, Asked{Writes: true}, ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := ExecParams{SQL: tt.sql, Agreed: tt.asked}
			items, err := p.Script(sqlsplit.PostgreSQL)
			if err != nil {
				t.Fatal(err)
			}
			now := sqlsplit.PostgreSQL
			now.BackslashEscapes = true
			_, err = p.Reread(items)(items[0], items[1:], now)
			if (err != nil) != (tt.stopped != "") || err != nil && !strings.Contains(err.Error(), "no one was asked: "+tt.stopped) {
				t.Errorf("err = %v, want it to stop at %q", err, tt.stopped)
			}
		})
	}
}
