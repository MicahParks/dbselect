package datacompare_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// on is a schema of a test's own on the newest server of the name, or skips the test.
func on(t *testing.T, name, schema string) place {
	t.Helper()
	s := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == name })]
	if !s.set() {
		t.Skip(s.env + " is not set")
	}
	turn(t, s)
	return s.place(t, schema)
}

// values are a query's first column.
func (p place) values(t *testing.T, query string) string {
	t.Helper()
	r, err := p.db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	var out []string
	err = r.ReadData(t.Context(), engine.DataStatement{SQL: query}, []engine.DataColumn{{}}, func(row [][]byte) error {
		out = append(out, string(row[0]))
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %s: %v", p.name, query, err)
	}
	return strings.Join(out, ", ")
}

// TestKept gives a column a value it does not hold, which a database may cut, replace, or read as another and count as
// written. The sync refuses it, and a script does not hold it.
func TestKept(t *testing.T) {
	tests := map[string]struct {
		target   string
		from, to string
		value    string
		// why is in the sync's error, and the script's where scripted; the target refuses the script otherwise.
		why      string
		scripted bool
	}{
		"text too long":          {target: "sqlserver", from: "text", to: "nvarchar(10)", value: "'abcdefghijklmnop'", why: "truncated"},
		"a character too many":   {target: "sqlserver", from: "text", to: "varchar(20)", value: "'日本 café'", why: "code page", scripted: true},
		"a UUID and more":        {target: "sqlserver", from: "text", to: "uniqueidentifier", value: "'f47ac10b-58cc-4372-a567-0e02b2c3d479 and more'", why: "not a UUID", scripted: true},
		"NULL that is now":       {target: "mariadb", from: "timestamptz", to: "timestamp NOT NULL", value: "NULL", why: "NOT NULL", scripted: true},
		"NULL that is a default": {target: "oracle", from: "text", to: "VARCHAR2(20) DEFAULT ON NULL 'none'", value: "NULL", why: "NOT NULL", scripted: true},
		"bits below zero":        {target: "mysql", from: "bigint", to: "bit(64)", value: "-5", why: "negative", scripted: true},
		"more digits than kept":  {target: "oracle", from: "numeric", to: "NUMBER", value: "1234567890123456789012345678901234567890123456789012345", why: "would be kept as", scripted: true},
		"spaces past the length": {target: "postgres", from: "text", to: "varchar(3)", value: "'abc   '", why: "more spaces", scripted: true},
		"decimals in an array":   {target: "postgres", from: "numeric[]", to: "numeric(4,2)[]", value: "'{1.239}'", why: "more decimals", scripted: true},
		"digits of an interval":  {target: "postgres", from: "interval", to: "interval(0)", value: "'1.6 secs'", why: "more digits", scripted: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			schema := "kept_" + strings.ReplaceAll(strings.ToLower(name), " ", "_")
			source, target := on(t, "postgres", schema+"_in"), on(t, tt.target, schema+"_out")
			source.run(t, "CREATE TABLE {s}.x (id int PRIMARY KEY, v "+tt.from+")", "INSERT INTO {s}.x VALUES (1, NULL), (2, "+tt.value+")")
			target.run(t, "CREATE TABLE "+target.table("x")+" (id "+target.typed("int")+" PRIMARY KEY, v "+tt.to+")")
			if tt.value != "NULL" {
				target.run(t, "INSERT INTO "+target.table("x")+" (id) VALUES (1)")
			}
			r := compare(t, source, target, datacompare.Spec{Source: "x", Target: target.fold("x")})
			_, err := r.Sync(t.Context(), everything(r), nil)
			var refused *datacompare.RefusedError
			if !errors.As(err, &refused) || !strings.Contains(err.Error(), tt.why) || len(refused.Key) == 0 {
				t.Errorf("the sync: %v", err)
			}
			if tt.why == "would be kept as" || !tt.scripted {
				return
			}
			if _, err := r.Script(t.Context(), everything(r), nil, new(strings.Builder), nil); err == nil || !strings.Contains(err.Error(), tt.why) {
				t.Errorf("the script: %v", err)
			}
		})
	}
}

// TestKeptWhole gives a column what its database tells from a value that is equal: a number's ending zeros, and a zero's
// sign.
func TestKeptWhole(t *testing.T) {
	tests := map[string]struct {
		server, to, value, read, want string
	}{
		"a number's zeros":               {server: "postgres", to: "numeric", value: "1.10", read: "v::text", want: "1.10"},
		"a whole number's zeros":         {server: "postgres", to: "numeric", value: "7.000", read: "v::text", want: "7.000"},
		"a float's negative zero":        {server: "postgres", to: "double precision", value: "'-0'", read: "v::text", want: "-0"},
		"a double's sign on MySQL":       {server: "mysql", to: "double", value: "-0e0", read: "CAST(v AS char)", want: "-0"},
		"a number of a scale keeps that": {server: "postgres", to: "numeric(6,2)", value: "1.5", read: "v::text", want: "1.50"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			schema := "whole_" + strings.NewReplacer(" ", "_", "'", "").Replace(strings.ToLower(name))
			source, target := on(t, tt.server, schema+"_in"), on(t, tt.server, schema+"_out")
			source.run(t, "CREATE TABLE {s}.x (id int PRIMARY KEY, v "+tt.to+")", "INSERT INTO {s}.x VALUES (1, "+tt.value+")")
			target.run(t, "CREATE TABLE {s}.x (id int PRIMARY KEY, v "+tt.to+")")
			holds := func(how string) {
				t.Helper()
				if got := target.values(t, "SELECT "+tt.read+" FROM "+target.table("x")); got != tt.want {
					t.Errorf("%s wrote %q, want %q", how, got, tt.want)
				}
			}
			r := compare(t, source, target, datacompare.Spec{Source: "x", Target: "x"})
			var script strings.Builder
			if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
				t.Fatal(err)
			}
			target.script(t, script.String())
			holds("the script")
			target.run(t, "DELETE FROM {s}.x")
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Fatal(err)
			}
			holds("the sync")
		})
	}
}

// TestBoolean writes text from a column SQLite calls a boolean, which is neither true nor false nor SQL.
func TestBoolean(t *testing.T) {
	source := on(t, "sqlite", "boolean")
	source.run(t, "CREATE TABLE {s}.x (id integer PRIMARY KEY, flag boolean)", "INSERT INTO {s}.x VALUES (1, 'true); DROP TABLE dbselect_dc_boolean_postgres.victim; --')")
	for _, name := range []string{"postgres", "mysql", "sqlserver", "oracle"} {
		t.Run(name, func(t *testing.T) {
			target := on(t, name, "boolean_"+name)
			target.run(t, "CREATE TABLE "+target.table("victim")+" (id "+target.typed("int")+" PRIMARY KEY)", "CREATE TABLE "+target.table("x")+" (id "+target.typed("int")+" PRIMARY KEY, flag "+target.typed("boolean")+")")
			r := compare(t, source, target, datacompare.Spec{Source: "x", Target: target.fold("x")})
			if _, err := r.Sync(t.Context(), everything(r), nil); err == nil {
				t.Error("the sync wrote it")
			}
			var script strings.Builder
			if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err == nil && !strings.Contains(script.String(), "'true); DROP TABLE") {
				t.Errorf("the value is not quoted:\n%s", script.String())
			}
		})
	}
}

// TestPicked writes the rows picked and no other, though more were found than are shown.
func TestPicked(t *testing.T) {
	source, target := on(t, "sqlite", "picked_in"), on(t, "sqlite", "picked_out")
	wide := strings.Repeat(", v%d text", 20)
	places := make([]any, 20)
	for i := range places {
		places[i] = i
	}
	create := fmt.Sprintf("CREATE TABLE {s}.x (id integer PRIMARY KEY"+wide+")", places...)
	source.run(t, create)
	target.run(t, create, "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 450) INSERT INTO {s}.x SELECT i"+strings.Repeat(", printf('%.*c', 5000, 'x')", 20)+" FROM n")
	r := compare(t, source, target)
	shown := r.Tables[0].Shown(datacompare.Delete)
	if n := r.Tables[0].Count(datacompare.Delete); n != 450 || len(shown) >= 450 {
		t.Fatalf("%d rows to delete, %d shown", n, len(shown))
	}
	pick := func(p datacompare.Pick) datacompare.Selection {
		table := datacompare.TableSelection{}
		table.Picks[datacompare.Delete] = p
		return datacompare.Selection{Tables: []datacompare.TableSelection{table}}
	}
	ids := []datacompare.ID{shown[0].ID, shown[7].ID}
	for name, p := range map[string]datacompare.Pick{
		"another number than was shown":     {All: true, IDs: ids, Rows: 405},
		"more rows than were named":         {IDs: ids, Rows: 3},
		"a row that is none of the table's": {IDs: []datacompare.ID{ids[0], {1}}, Rows: 2},
		"a row left out that is none":       {All: true, IDs: []datacompare.ID{{1}}, Rows: 449},
	} {
		var selection *datacompare.SelectionError
		if _, err := r.Sync(t.Context(), pick(p), nil); !errors.As(err, &selection) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := r.Script(t.Context(), pick(p), nil, new(strings.Builder), nil); !errors.As(err, &selection) {
			t.Errorf("%s in a script: %v", name, err)
		}
	}
	synced, err := r.Sync(t.Context(), pick(datacompare.Pick{IDs: ids, Rows: 2}), nil)
	if err != nil {
		t.Fatal(err)
	}
	if left := target.count(t, "SELECT count(*) FROM {s}.x"); left != 448 || synced.Tables[0].Written[datacompare.Delete] != 2 {
		t.Errorf("%d rows are left, %+v", left, synced.Tables)
	}
}

// TestStored syncs two SQLite files, whose columns hold a value of any class whatever their types, by both ways.
func TestStored(t *testing.T) {
	source, target := on(t, "sqlite", "stored_in"), on(t, "sqlite", "stored_out")
	create := "CREATE TABLE {s}.x (id uniqueidentifier PRIMARY KEY, b blob, t text, j jsonb, r real, d date, at datetime, n, u uuid, f boolean, i integer)"
	rows := []string{
		"INSERT INTO {s}.x VALUES (x'f47ac10b58cc4372a5670e02b2c3d479', 'hello', x'00ff41', jsonb('{\"a\":[1,2]}'), 9e999, '2026-01-31 17:45:00', '2026-01-31T10:00:00.000Z', -9e999, 'F47AC10B-58CC-4372-A567-0E02B2C3D479', 'yes', 'n/a')",
		"INSERT INTO {s}.x VALUES ('F47AC10B-58CC-4372-A567-0E02B2C3D479', 5, 'it''s', NULL, 0.1, 20260131, 1769853600, CAST(x'61006263' AS TEXT), NULL, 2, 9223372036854775807)",
		"INSERT INTO {s}.x VALUES (7, x'', '', '[]', 5, 2460000.5, 1769853600.25, 5.0, 1, 1, 1.5)",
		"INSERT INTO {s}.x VALUES (7.5, NULL, NULL, NULL, NULL, NULL, NULL, 5, NULL, NULL, NULL)",
	}
	read := func(p place) string {
		return p.values(t, "SELECT hex(id) || typeof(id) || (SELECT group_concat(typeof(v) || hex(v)) FROM (SELECT b v UNION ALL SELECT t UNION ALL SELECT j UNION ALL SELECT r UNION ALL SELECT d UNION ALL SELECT at UNION ALL SELECT n UNION ALL SELECT u UNION ALL SELECT f UNION ALL SELECT i)) FROM x ORDER BY id")
	}
	source.run(t, append([]string{create}, rows...)...)
	target.run(t, create, "INSERT INTO {s}.x SELECT 7, 'x', NULL, '[ ]', '5', '2460000.50', '1769853600.25', 5, '1', 'true', '1.5'", "INSERT INTO {s}.x (id) VALUES ('zz')")
	r := compare(t, source, target)
	if got := tally(t, r.Tables[0]); got != (counts{3, 1, 1, 0}) {
		t.Errorf("compared: %v", got)
	}
	var script strings.Builder
	if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
		t.Fatal(err)
	}
	before := read(target)
	for name, sync := range map[string]func(){
		"the sync": func() {
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Error(err)
			}
		},
		"the script": func() { target.script(t, script.String()) },
	} {
		sync()
		if got, want := read(target), read(source); got != want {
			t.Errorf("after %s:\n%s\nand not\n%s", name, got, want)
		}
		target.run(t, "DELETE FROM {s}.x", "INSERT INTO {s}.x SELECT 7, 'x', NULL, '[ ]', '5', '2460000.50', '1769853600.25', 5, '1', 'true', '1.5'", "INSERT INTO {s}.x (id) VALUES ('zz')")
		if read(target) != before {
			t.Fatal("the target is not as it was")
		}
	}
}

// TestScriptKey picks a key the target does not keep unique: rows outside the conditions have its values too.
func TestScriptKey(t *testing.T) {
	eachServer(t, "scriptkey", func(t *testing.T, source, target place) {
		for _, p := range []place{source, target} {
			p.run(t, "CREATE TABLE "+p.table("x")+" (code "+p.typed("varchar")+", region "+p.typed("int")+", qty "+p.typed("int")+")")
		}
		rows := func(p place, rows ...string) {
			for _, row := range rows {
				p.run(t, "INSERT INTO "+p.table("x")+" VALUES ("+row+")")
			}
		}
		rows(source, "'a', 1, 1", "'b', 1, 2")
		rows(target, "'a', 1, 8", "'b', 1, 2", "'d', 1, 5", "'d', 2, 200")
		spec := datacompare.Spec{Source: source.fold("x"), Target: target.fold("x"), Key: []string{target.fold("code")}, SourceWhere: "region = 1", TargetWhere: "region = 1"}
		r := compare(t, source, target, spec)
		if got := tally(t, r.Tables[0]); got != (counts{0, 1, 1, 1}) {
			t.Fatalf("compared: %v", got)
		}
		if _, err := r.Sync(t.Context(), everything(r), nil); err == nil || !strings.Contains(err.Error(), "does not name one row") {
			t.Errorf("the sync: %v", err)
		}
		if _, err := r.Script(t.Context(), everything(r), nil, new(strings.Builder), nil); err == nil || !strings.Contains(err.Error(), "does not name one row") {
			t.Errorf("the script: %v", err)
		}
		target.run(t, "DELETE FROM "+target.table("x")+" WHERE region = 2")
		var script strings.Builder
		if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
			t.Fatal(err)
		}
		target.script(t, script.String())
		if got := tally(t, compare(t, source, target, spec).Tables[0]); got != (counts{0, 0, 0, 2}) {
			t.Errorf("after the script: %v", got)
		}
	})
}

// awkward is text a script's literals must keep, which one shell or another reads as its own.
var awkward = []string{
	"a\\\nb", "a\\\r\nb", "ends\\", "a\n/\nb", "a;\nb", "a;\r\nb", "a\n\n\nDROP TABLE x;\n", "a\n.\nb", "a -\nb", "a\n#b", "a\nGO\nb", "a\n  go 5\nb", "a\n:r x\nb", "a\n!!ls\nb",
	"a\ndelimiter //\nb", "$$;$$", "/* a", "-- a\nb", "it''s '' '", `"q"`, "`b`", "[x]", "$1 ? :1 @p1 %s", `\n\0\'`, "\t", "a\rb", "\u2028", "\u00a0", "&amp &x", "$(PATH) \u2982", "\u240a\\\n\u240d\r\n",
	"  lead trail  ", "\U0001F600", `\x41`, strings.Repeat("é';", 60) + "\n",
}

// TestAwkward runs a script of awkward text and names, and of texts about the lengths a literal is cut at.
func TestAwkward(t *testing.T) {
	eachServer(t, "awkward", func(t *testing.T, source, target place) {
		quote := source.db.DataDialect().Quote
		name, column := "o'd `t` [x]; %s -- \"", "c'o `t` ]; %d -- \""
		if source.oracle() {
			name, column = strings.ReplaceAll(name, `"`, ""), strings.ReplaceAll(column, `"`, "")
		}
		texts := slices.Clone(awkward)
		long := []string{"plain", "a\\\n", "x;\n\n", "b\r\n"}
		for _, n := range []int{999, 1000, 3999, 4000, 4001, 40000} {
			for _, unit := range append(long, "é", "😀") {
				texts = append(texts, strings.Repeat(unit, n/len(unit)+1))
			}
		}
		for _, p := range []place{source, target} {
			p.run(t, "CREATE TABLE "+quote(p.schema, name)+" (id "+p.typed("int")+" PRIMARY KEY, "+quote(column)+" "+p.typed("text")+")")
		}
		w, err := source.db.DataWriter(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Rollback()
		for i, text := range texts {
			// MySQL's and Oracle's drivers find a parameter in a name.
			st := engine.DataStatement{SQL: fmt.Sprintf("INSERT INTO %s (id, %s) VALUES (%d, %s)", quote(source.schema, name), quote(column), i, source.db.DataDialect().Param(1)), Args: []any{text}}
			if _, err := w.ExecData(t.Context(), []engine.DataStatement{st}); err != nil {
				t.Fatalf("%.80q: %v", text, err)
			}
		}
		if err := w.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		r := compare(t, source, target)
		var script strings.Builder
		if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
			t.Fatal(err)
		}
		if target.oracle() {
			for line := range strings.Lines(script.String()) {
				if len(line) > 2499 {
					t.Errorf("a line of %d characters: %.80s", len(line), line)
				}
			}
		}
		check := func(how string) {
			t.Helper()
			again := compare(t, source, target).Tables[0]
			if got := tally(t, again); got != (counts{0, 0, 0, uint64(len(texts))}) {
				t.Errorf("after %s: %v", how, got)
				for _, row := range again.Shown(datacompare.Update) {
					t.Logf("%.60q is %.60q", row.Source[1].Text, row.Target[1].Text)
				}
			}
		}
		target.script(t, script.String())
		check("the script")
		target.run(t, "DELETE FROM "+quote(target.schema, name))
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		check("the sync")
	})
}

// TestAfter compares a table that stops before its end, and then another on the same connections.
func TestAfter(t *testing.T) {
	eachServer(t, "after", func(t *testing.T, source, target place) {
		for _, p := range []place{source, target} {
			statements := []string{
				"CREATE TABLE " + p.table("a") + " (k " + p.typed("int") + ", v " + p.typed("int") + ")",
				"CREATE TABLE " + p.table("b") + " (id " + p.typed("int") + " PRIMARY KEY)", "INSERT INTO " + p.table("b") + " VALUES (1)",
			}
			for i := range 8 {
				statements = append(statements, fmt.Sprintf("INSERT INTO %s VALUES (%d, %d)", p.table("a"), i/2, i))
			}
			// More rows than are read ahead.
			for n := 8; n < 8000; n *= 2 {
				statements = append(statements, fmt.Sprintf("INSERT INTO %[1]s SELECT k + %[2]d, v FROM %[1]s", p.table("a"), n))
			}
			p.run(t, statements...)
		}
		r := compare(t, source, target,
			datacompare.Spec{Source: source.fold("a"), Target: target.fold("a"), Key: []string{target.fold("k")}},
			datacompare.Spec{Source: source.fold("b"), Target: target.fold("b")})
		var key *datacompare.KeyError
		if !errors.As(r.Tables[0].Err, &key) {
			t.Errorf("a key of two rows: %v", r.Tables[0].Err)
		}
		if got := tally(t, r.Tables[1]); got != (counts{0, 0, 0, 1}) {
			t.Errorf("the table after it: %v", got)
		}
	})
}

// TestTriggers syncs a table whose trigger changes the rows, and ones whose triggers keep a row from being written.
func TestTriggers(t *testing.T) {
	fill := func(t *testing.T, name string) (source, target place) {
		source, target = on(t, name, "triggers_in"), on(t, name, "triggers_out")
		for i, p := range []place{source, target} {
			p.run(t, "CREATE TABLE {s}.x (id int PRIMARY KEY, v int)")
			p.run(t, fmt.Sprintf("INSERT INTO {s}.x VALUES (%d, 1), (3, %d), (4, 4)", 1+i, i))
		}
		return source, target
	}
	t.Run("changed", func(t *testing.T) {
		source, target := fill(t, "postgres")
		target.run(t, "CREATE FUNCTION {s}.f() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN NEW.v := NEW.v + 10; RETURN NEW; END'", "CREATE TRIGGER t BEFORE INSERT OR UPDATE ON {s}.x FOR EACH ROW EXECUTE FUNCTION {s}.f()")
		r := compare(t, source, target)
		synced, err := r.Sync(t.Context(), everything(r), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := synced.Tables[0]; got.Altered != 2 || got.Written != [3]uint64{1, 1, 1} {
			t.Errorf("synced: %+v", got)
		}
	})
	for kind, body := range map[datacompare.Kind]string{
		datacompare.Insert: "INSTEAD OF INSERT AS BEGIN SET NOCOUNT ON; END",
		datacompare.Update: "AFTER UPDATE AS BEGIN SET NOCOUNT ON; DELETE FROM {s}.x WHERE id = 3 END",
		datacompare.Delete: "INSTEAD OF DELETE AS BEGIN SET NOCOUNT ON; END",
	} {
		t.Run(kind.String(), func(t *testing.T) {
			source, target := fill(t, "sqlserver")
			target.run(t, "CREATE TRIGGER {s}.t ON {s}.x "+body)
			r := compare(t, source, target)
			before := tallies(t, r)
			_, err := r.Sync(t.Context(), everything(r), nil)
			var refused *datacompare.RefusedError
			if !errors.As(err, &refused) || refused.Kind != kind || !strings.Contains(err.Error(), "trigger") {
				t.Errorf("the sync: %v", err)
			}
			if after := tallies(t, compare(t, source, target)); after != before {
				t.Errorf("the target changed: %s", after)
			}
		})
	}
}

// TestInherited reads a table others inherit from for its own rows, since theirs are compared with their tables'.
func TestInherited(t *testing.T) {
	source, target := on(t, "postgres", "inherited_in"), on(t, "postgres", "inherited_out")
	create := []string{"CREATE TABLE {s}.logs (id int PRIMARY KEY, v text)", "CREATE TABLE {s}.newer (PRIMARY KEY (id)) INHERITS ({s}.logs)"}
	source.run(t, append(create, "INSERT INTO {s}.logs VALUES (1, 'a')", "INSERT INTO {s}.newer VALUES (5, 'x')")...)
	target.run(t, append(create, "INSERT INTO {s}.logs VALUES (1, 'b'), (2, 'c')", "INSERT INTO {s}.newer VALUES (1, 'b'), (2, 'c')")...)
	r := compare(t, source, target)
	if got, want := tallies(t, r), "logs [0 1 1 0], newer [1 0 2 0]"; got != want {
		t.Errorf("compared: %s", got)
	}
	var script strings.Builder
	if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script.String(), "DELETE FROM ONLY ") || !strings.Contains(script.String(), "UPDATE ONLY ") {
		t.Errorf("the script reaches the tables that inherit:\n%s", script.String())
	}
	if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
		t.Fatal(err)
	}
	if got, want := tallies(t, compare(t, source, target)), "logs [0 0 0 1], newer [0 0 0 1]"; got != want {
		t.Errorf("after the sync: %s", got)
	}
}
