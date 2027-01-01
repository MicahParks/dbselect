package datacompare_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// eachServer runs test on every server, a schema of its own on each side.
func eachServer(t *testing.T, name string, test func(t *testing.T, source, target place)) {
	t.Parallel()
	for _, s := range servers {
		t.Run(s.name, func(t *testing.T) {
			if !s.set() {
				t.Skipf("%s is not set", s.env)
			}
			t.Parallel()
			turn(t, s)
			test(t, s.place(t, name+"_in"), s.place(t, name+"_out"))
		})
	}
}

// linked makes teams led by people, people with a boss and a team, and what references people: two tables that
// wait for each other, and one that waits for itself.
func (p place) linked() []string {
	integer, text := p.typed("int"), p.typed("varchar")
	keys := []struct{ table, name, column, references, action string }{
		{"teams", "lead", "lead_id", "people", ""},
		{"people", "boss", "boss_id", "people", ""},
		{"people", "team", "team_id", "teams", ""},
		{"notes", "note", "person_id", "people", " ON DELETE CASCADE"},
		{"badges", "badge", "person_id", "people", " ON DELETE SET NULL"},
	}
	tables := []struct{ name, columns string }{
		{"teams", "id " + integer + " NOT NULL PRIMARY KEY, name " + text + " NOT NULL UNIQUE, lead_id " + integer},
		{"people", "id " + integer + " NOT NULL PRIMARY KEY, email " + text + " NOT NULL UNIQUE, boss_id " + integer + ", team_id " + integer},
		{"notes", "id " + integer + " NOT NULL PRIMARY KEY, person_id " + integer},
		{"badges", "id " + integer + " NOT NULL PRIMARY KEY, person_id " + integer},
		{"tags", "id " + integer + " NOT NULL PRIMARY KEY, name " + text + " NOT NULL UNIQUE"},
	}
	var out, after []string
	for _, table := range tables {
		columns := table.columns
		for _, k := range keys {
			if k.table != table.name {
				continue
			}
			if p.engine == dbselectv1.Engine_ENGINE_SQLITE {
				columns += ", CONSTRAINT " + k.name + "_fk FOREIGN KEY (" + k.column + ") REFERENCES " + k.references + " (id)" + k.action
				continue
			}
			after = append(after, "ALTER TABLE "+p.table(k.table)+" ADD CONSTRAINT "+k.name+"_fk FOREIGN KEY ("+k.column+") REFERENCES "+p.table(k.references)+" (id)"+k.action)
		}
		out = append(out, "CREATE TABLE "+p.table(table.name)+" ("+columns+")")
	}
	return append(out, after...)
}

// people fills linked's tables: teams from one to the count, and people from one number to another.
func (p place) people(random *rand.Rand, teams, from, to, email int) []string {
	var out, links []string
	for id := 1; id <= teams; id++ {
		out = append(out, fmt.Sprintf("INSERT INTO %s (id, name) VALUES (%d, 'team %d')", p.table("teams"), id, id))
		links = append(links, fmt.Sprintf("UPDATE %s SET lead_id = %d WHERE id = %d", p.table("teams"), from+random.IntN(to-from+1), id))
	}
	for id := from; id <= to; id++ {
		out = append(out, fmt.Sprintf("INSERT INTO %s (id, email, team_id) VALUES (%d, 'p%d', %d)", p.table("people"), id, id+email, 1+random.IntN(teams)))
		if random.IntN(5) > 0 {
			links = append(links, fmt.Sprintf("UPDATE %s SET boss_id = %d WHERE id = %d", p.table("people"), from+random.IntN(to-from+1), id))
		}
	}
	return append(out, links...)
}

func (p place) named(r *datacompare.Result, name string) int {
	return slices.IndexFunc(r.Tables, func(t *datacompare.TableResult) bool {
		return t.Table.Target != nil && t.Table.Target.Name == p.fold(name)
	})
}

func tallies(t *testing.T, r *datacompare.Result) string {
	t.Helper()
	var out []string
	for _, table := range r.Tables {
		out = append(out, fmt.Sprintf("%s %v", strings.ToLower(table.Table.Target.Name), tally(t, table)))
	}
	slices.Sort(out)
	return strings.Join(out, ", ")
}

// TestLinked syncs tables whose rows reference each other, in both directions and to themselves.
func TestLinked(t *testing.T) {
	eachServer(t, "links", func(t *testing.T, source, target place) {
		random := rand.New(rand.NewPCG(3, 5))
		in := append(source.linked(), source.people(random, 40, 1, 300, 0)...)
		// Each email moves to the row after its own, so an update takes what the one before it gave up.
		out := append(target.linked(), target.people(random, 55, 100, 400, 1)...)
		for i := range 30 {
			in = append(in, fmt.Sprintf("INSERT INTO %s (id, name) VALUES (%d, 'tag %d')", source.table("tags"), i, i))
			out = append(out, fmt.Sprintf("INSERT INTO %s (id, name) VALUES (%d, 'tag %d')", target.table("tags"), i+100, i))
			in = append(in, fmt.Sprintf("INSERT INTO %s (id, person_id) VALUES (%d, %d)", source.table("notes"), i, i+1))
			out = append(out, fmt.Sprintf("INSERT INTO %s (id, person_id) VALUES (%d, %d)", target.table("notes"), i+20, i+350))
		}
		source.run(t, in...)
		target.run(t, out...)
		r := compare(t, source, target)
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if got, want := tallies(t, compare(t, source, target)), "badges [0 0 0 0], notes [0 0 0 30], people [0 0 0 300], tags [0 0 0 30], teams [0 0 0 40]"; got != want {
			t.Errorf("after the sync: %s", got)
		}
	})
}

// TestRefused checks that a sync which cannot be whole keeps nothing, and says why.
func TestRefused(t *testing.T) {
	eachServer(t, "refused", func(t *testing.T, source, target place) {
		random := rand.New(rand.NewPCG(3, 5))
		in := append(source.linked(), source.people(random, 5, 1, 40, 0)...)
		out := append(target.linked(), target.people(random, 5, 1, 40, 0)...)
		in = append(in, fmt.Sprintf("UPDATE %s SET email = 'new' WHERE id = 7", source.table("people")))
		out = append(out, "UPDATE "+target.table("people")+" SET boss_id = NULL, team_id = NULL", "UPDATE "+target.table("teams")+" SET lead_id = NULL")
		in = append(in, "UPDATE "+source.table("people")+" SET boss_id = NULL, team_id = NULL", "UPDATE "+source.table("teams")+" SET lead_id = NULL")
		in = append(in, "DELETE FROM "+source.table("people")+" WHERE id > 35")
		for i := 41; i <= 60; i++ {
			in = append(in, fmt.Sprintf("INSERT INTO %s (id, email) VALUES (%d, 'n%d')", source.table("people"), i, i))
		}
		for i := range 12 {
			// Rows that reference the people to delete, which both sides have.
			for _, table := range []string{"notes", "badges"} {
				in = append(in, fmt.Sprintf("INSERT INTO %s (id, person_id) VALUES (%d, NULL)", source.table(table), i))
				out = append(out, fmt.Sprintf("INSERT INTO %s (id, person_id) VALUES (%d, %d)", target.table(table), i, 36+i%4))
			}
		}
		source.run(t, in...)
		target.run(t, out...)
		first := compare(t, source, target)
		before := tallies(t, first)
		if want := "badges [0 12 0 0], notes [0 12 0 0], people [20 1 5 34], tags [0 0 0 0], teams [0 0 0 5]"; before != want {
			t.Fatalf("compared: %s", before)
		}
		people := target.named(first, "people")
		alone := datacompare.Selection{Tables: []datacompare.TableSelection{every(first, people, datacompare.Insert, datacompare.Update, datacompare.Delete)}}
		unchanged := func(why string) {
			t.Helper()
			if got := tallies(t, compare(t, source, target)); got != before {
				t.Errorf("%s: the target changed: %s", why, got)
			}
		}

		// The rows a delete takes with it are counted and named, and nothing is kept until they are agreed to.
		_, err := first.Sync(t.Context(), alone, nil)
		var cascades *datacompare.CascadeError
		if !errors.As(err, &cascades) || len(cascades.Cascades) != 2 || cascades.Cascades[0].Rows != 12 || cascades.Cascades[1].Rows != 12 {
			t.Fatalf("deleting rows others reference: %v", err)
		}
		unchanged("a cascade")

		// A sync stopped halfway.
		ctx, stop := context.WithCancel(t.Context())
		_, err = first.Sync(ctx, everything(first), func(int, uint64) { stop() })
		if !errors.Is(err, context.Canceled) {
			t.Errorf("a sync stopped: %v", err)
		}
		stop()
		unchanged("a sync stopped")

		// A row the database refuses, in the middle of a batch.
		source.run(t, fmt.Sprintf("INSERT INTO %s (id, email) VALUES (70, 'p5x')", source.table("people")))
		target.run(t, fmt.Sprintf("UPDATE %s SET email = 'p5x' WHERE id = 5", target.table("people")))
		clash := compare(t, source, target)
		_, err = clash.Sync(t.Context(), datacompare.Selection{Tables: []datacompare.TableSelection{every(clash, people, datacompare.Insert)}}, nil)
		var refused *datacompare.RefusedError
		if !errors.As(err, &refused) || refused.Kind != datacompare.Insert || !slices.Equal(refused.Key, []string{target.fold("id") + " = 70"}) {
			t.Errorf("a row refused: %v", err)
		}
		source.run(t, fmt.Sprintf("DELETE FROM %s WHERE id = 70", source.table("people")))
		target.run(t, fmt.Sprintf("UPDATE %s SET email = 'p5' WHERE id = 5", target.table("people")))
		unchanged("a row refused")

		// A row changed since, on either side.
		for _, side := range []place{source, target} {
			side.run(t, fmt.Sprintf("UPDATE %s SET email = 'later' WHERE id = 7", side.table("people")))
			_, err = first.Sync(t.Context(), everything(first), nil)
			var changed *datacompare.ChangedError
			if !errors.As(err, &changed) || changed.Kind != datacompare.Update || changed.Rows != 1 {
				t.Errorf("a row changed since: %v", err)
			}
			side.run(t, fmt.Sprintf("UPDATE %s SET email = '%s' WHERE id = 7", side.table("people"), map[bool]string{true: "new", false: "p7"}[side.schema == source.schema && side.db == source.db]))
		}
		unchanged("a row changed since")

		// A row that came since is left alone, and an excepted one too.
		target.run(t, fmt.Sprintf("INSERT INTO %s (id, email) VALUES (90, 'came')", target.table("people")))
		sel := everything(first)
		excepted := first.Tables[people].Shown(datacompare.Insert)[3].ID
		for i := range sel.Tables {
			if sel.Tables[i].Table == people {
				sel.Tables[i].Picks[datacompare.Insert] = datacompare.Pick{All: true, IDs: []datacompare.ID{excepted}, Rows: 19}
			}
		}
		synced, err := first.Sync(t.Context(), sel, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range synced.Tables {
			if table.Table == people && (table.Written != [3]uint64{19, 1, 5} || table.New != 1) {
				t.Errorf("wrote %+v", table)
			}
		}
		if got, want := tallies(t, compare(t, source, target)), "badges [0 0 0 12], notes [0 0 0 12], people [1 0 1 54], tags [0 0 0 0], teams [0 0 0 5]"; got != want {
			t.Errorf("after the sync: %s", got)
		}
	})
}

// TestCascades deletes rows with those that reference them, once that is agreed to.
func TestCascades(t *testing.T) {
	eachServer(t, "cascades", func(t *testing.T, source, target place) {
		source.run(t, source.linked()...)
		out := target.linked()
		out = append(out, fmt.Sprintf("INSERT INTO %s (id, email) VALUES (1, 'a')", target.table("people")))
		for i := range 3 {
			out = append(out, fmt.Sprintf("INSERT INTO %s (id, person_id) VALUES (%d, 1)", target.table("notes"), i))
			out = append(out, fmt.Sprintf("INSERT INTO %s (id, person_id) VALUES (%d, 1)", target.table("badges"), i))
		}
		target.run(t, out...)
		r := compare(t, source, target)
		sel := datacompare.Selection{Tables: []datacompare.TableSelection{every(r, target.named(r, "people"), datacompare.Insert, datacompare.Update, datacompare.Delete)}}
		_, err := r.Sync(t.Context(), sel, nil)
		var cascades *datacompare.CascadeError
		if !errors.As(err, &cascades) {
			t.Fatal(err)
		}
		sel.Cascades = cascades.Cascades
		if _, err := r.Sync(t.Context(), sel, nil); err != nil {
			t.Fatal(err)
		}
		if got, want := tallies(t, compare(t, source, target)), "badges [0 0 3 0], notes [0 0 0 0], people [0 0 0 0], tags [0 0 0 0], teams [0 0 0 0]"; got != want {
			t.Errorf("after the sync: %s", got)
		}
	})
}

// TestIdentities inserts rows with the numbers they have, and checks that the next number is past them.
func TestIdentities(t *testing.T) {
	eachServer(t, "numbers", func(t *testing.T, source, target place) {
		create := func(p place) string {
			column := map[dbselectv1.Engine]string{
				dbselectv1.Engine_ENGINE_POSTGRESQL: "integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY",
				dbselectv1.Engine_ENGINE_MYSQL:      "int AUTO_INCREMENT PRIMARY KEY",
				dbselectv1.Engine_ENGINE_MARIADB:    "int AUTO_INCREMENT PRIMARY KEY",
				dbselectv1.Engine_ENGINE_SQLITE:     "integer PRIMARY KEY AUTOINCREMENT",
				dbselectv1.Engine_ENGINE_SQLSERVER:  "int IDENTITY(1,1) PRIMARY KEY",
				dbselectv1.Engine_ENGINE_ORACLE:     "NUMBER(10) GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY",
			}[p.engine]
			return "CREATE TABLE " + p.table("numbered") + " (id " + column + ", v " + p.typed("int") + ")"
		}
		in := []string{create(source)}
		insert := "INSERT INTO " + source.table("numbered") + " (id, v)" + source.db.DataDialect().Overriding + " VALUES (%d, %d)"
		if on := source.db.DataDialect().IdentityInsert; on != nil {
			in = append(in, on(source.table("numbered"), true))
		}
		// MySQL numbers a row given zero, unless it is told not to.
		for i := range 120 {
			in = append(in, fmt.Sprintf(insert, i*5, i))
		}
		source.run(t, in...)
		target.run(t, create(target), "INSERT INTO "+target.table("numbered")+" (v) VALUES (1)")
		r := compare(t, source, target)
		var script strings.Builder
		if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
			t.Fatal(err)
		}
		synced, err := r.Sync(t.Context(), everything(r), nil)
		if err != nil {
			t.Fatal(err)
		}
		if synced.MoveErr != nil {
			t.Error(synced.MoveErr)
		}
		if got := tally(t, compare(t, source, target).Tables[0]); got != (counts{3: 120}) {
			t.Errorf("after the sync: %v", got)
		}
		target.run(t, "INSERT INTO "+target.table("numbered")+" (v) VALUES (1000)")
		if n := target.count(t, "SELECT id FROM "+target.table("numbered")+" WHERE v = 1000"); n != 596 {
			t.Errorf("the next number is %d", n)
		}

		target.run(t, "DROP TABLE "+target.table("numbered"), create(target), "INSERT INTO "+target.table("numbered")+" (v) VALUES (1)")
		target.script(t, script.String())
		target.run(t, "INSERT INTO "+target.table("numbered")+" (v) VALUES (1000)")
		// Oracle gives a read-only transaction no table changed seconds ago.
		w, err := target.db.DataWriter(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Rollback()
		if n := target.countOn(t, w, "SELECT id FROM "+target.table("numbered")+" WHERE v = 1000"); n != 596 {
			t.Errorf("after the script, the next number is %d", n)
		}
	})
}

// script runs a script as a query tab does, one statement at a time.
func (p place) script(t *testing.T, text string) {
	t.Helper()
	syntaxes := map[dbselectv1.Engine]sqlsplit.Syntax{
		dbselectv1.Engine_ENGINE_POSTGRESQL: sqlsplit.PostgreSQL, dbselectv1.Engine_ENGINE_MYSQL: sqlsplit.MySQL, dbselectv1.Engine_ENGINE_MARIADB: sqlsplit.MySQL,
		dbselectv1.Engine_ENGINE_SQLITE: sqlsplit.SQLite, dbselectv1.Engine_ENGINE_SQLSERVER: sqlsplit.TSQL, dbselectv1.Engine_ENGINE_ORACLE: sqlsplit.Oracle,
	}
	stmts, err := sqlsplit.Split(text, syntaxes[p.engine])
	if err != nil {
		t.Fatal(err)
	}
	run := make([]string, len(stmts))
	for i, st := range stmts {
		run[i] = st.SQL
	}
	enginetest.Exec(t, p.db, run...)
}

// TestScript runs a sync's script as the SQL editor would, and compares again.
func TestScript(t *testing.T) {
	eachServer(t, "script", func(t *testing.T, source, target place) {
		random := rand.New(rand.NewPCG(3, 5))
		has := slices.DeleteFunc(slices.Clone(fields), func(f field) bool { return source.typed(f.kind) == "" })
		in := append(append(source.linked(), source.people(random, 10, 1, 60, 0)...), source.create("every", has))
		out := append(append(target.linked(), target.people(random, 14, 30, 90, 1)...), target.create("every", has))
		for id := range 60 {
			for i, p := range []place{source, target} {
				r := record{}
				for _, f := range has {
					if r[f.name] = null; random.IntN(8) > 0 {
						r[f.name] = f.values[random.IntN(len(f.values))]
					}
				}
				if id%3 == i {
					continue
				}
				if i == 0 {
					in = append(in, p.insert("every", has, id, r))
				} else {
					out = append(out, p.insert("every", has, id, r))
				}
			}
		}
		source.run(t, in...)
		target.run(t, out...)
		r := compare(t, source, target)
		var script strings.Builder
		if _, err := r.Script(t.Context(), everything(r), []string{"A script\nof two lines"}, &script, nil); err != nil {
			t.Fatal(err)
		}
		target.script(t, script.String())
		if got, want := tallies(t, compare(t, source, target)), "badges [0 0 0 0], every [0 0 0 40], notes [0 0 0 0], people [0 0 0 60], tags [0 0 0 0], teams [0 0 0 10]"; got != want {
			t.Errorf("after the script: %s", got)
		}
	})
}

// TestLarge syncs a table that references itself and whose changes are more than a sync keeps in memory.
func TestLarge(t *testing.T) {
	eachServer(t, "large", func(t *testing.T, source, target place) {
		create := func(p place) []string {
			key := "FOREIGN KEY (parent_id) REFERENCES " + p.table("large") + " (id)"
			if p.engine == dbselectv1.Engine_ENGINE_SQLITE {
				key = "FOREIGN KEY (parent_id) REFERENCES large (id)"
			}
			return []string{"CREATE TABLE " + p.table("large") + " (id " + p.typed("int") + " NOT NULL PRIMARY KEY, parent_id " + p.typed("int") + ", pad " + p.typed("text") + ", bytes_ " + p.typed("blob") + ", " + key + ")"}
		}
		source.run(t, create(source)...)
		target.run(t, create(target)...)
		pad := strings.Repeat("0123456789abcdefghijklmnopqrstuvwxyz é", 1<<14)
		fill := func(p place, from, to int) {
			w, err := p.db.DataWriter(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer w.Rollback()
			d := p.db.DataDialect()
			var stmts []engine.DataStatement
			for id := from; id < to; id++ {
				stmts = append(stmts, engine.DataStatement{
					SQL:  fmt.Sprintf("INSERT INTO %s (id, parent_id, pad, bytes_) VALUES (%d, NULL, %s, %s)", p.table("large"), id, d.Param(1), d.Param(2)),
					Args: []any{pad, []byte(pad[:1<<18])},
				})
			}
			// Each row references the one after it, which comes later.
			for id := from; id < to-1; id++ {
				stmts = append(stmts, engine.DataStatement{SQL: fmt.Sprintf("UPDATE %s SET parent_id = %d WHERE id = %d", p.table("large"), id+1, id)})
			}
			if _, err := w.ExecData(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			if err := w.Commit(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		fill(source, 0, 16)
		fill(target, 100, 116)
		r := compare(t, source, target)
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if got := tally(t, compare(t, source, target).Tables[0]); got != (counts{3: 16}) {
			t.Errorf("after the sync: %v", got)
		}
	})
}

// TestNarrowed compares by columns the tables do not key, without a column, and by a condition.
func TestNarrowed(t *testing.T) {
	eachServer(t, "narrowed", func(t *testing.T, source, target place) {
		create := func(p place) string {
			return "CREATE TABLE " + p.table("loose") + " (code " + p.typed("varchar") + ", region " + p.typed("int") + ", qty " + p.typed("int") + ", seen " + p.typed("int") + ")"
		}
		row := func(p place, code string, region, qty, seen int) string {
			return fmt.Sprintf("INSERT INTO %s (code, region, qty, seen) VALUES ('%s', %d, %d, %d)", p.table("loose"), code, region, qty, seen)
		}
		source.run(t, create(source), row(source, "a", 1, 1, 1), row(source, "b", 1, 2, 1), row(source, "a", 2, 3, 1), row(source, "c", 1, 4, 1))
		target.run(t, create(target), row(target, "a", 1, 8, 2), row(target, "b", 1, 9, 2), row(target, "a", 2, 9, 2), row(target, "d", 1, 5, 2))
		name := target.fold("loose")
		if r := compare(t, source, target); !r.Tables[0].Table.NoKey {
			t.Fatalf("a table with no key: %+v", r.Tables[0].Table.Why)
		}
		spec := datacompare.Spec{Source: name, Target: name, Key: []string{target.fold("code")}, Leave: []string{target.fold("seen")}}
		var key *datacompare.KeyError
		if err := compare(t, source, target, spec).Tables[0].Err; !errors.As(err, &key) || !slices.Equal(key.Columns, spec.Key) {
			t.Errorf("a key that repeats: %v", err)
		}
		spec.SourceWhere, spec.TargetWhere = "region = 1 -- the first", "region = 1"
		r := compare(t, source, target, spec)
		if got := tally(t, r.Tables[0]); got != (counts{1, 2, 1, 0}) {
			t.Fatalf("found %v", got)
		}
		// The key names two rows of the target's outside the condition, so the row it names is not one.
		if _, err := r.Sync(t.Context(), everything(r), nil); err == nil || !strings.Contains(err.Error(), "does not name one row") {
			t.Errorf("a key that names two of the target's rows: %v", err)
		}
		spec.Key, spec.SourceWhere, spec.TargetWhere = []string{target.fold("code"), target.fold("region")}, "", ""
		r = compare(t, source, target, spec)
		if got := tally(t, r.Tables[0]); got != (counts{1, 3, 1, 0}) {
			t.Fatalf("found %v", got)
		}
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if n := target.count(t, "SELECT COUNT(*) FROM "+target.table("loose")+" WHERE seen = 2"); n != 3 {
			t.Errorf("the column left out was written: %d rows keep theirs", n)
		}
	})
}

// TestReadOnly checks that neither a sync nor the engine beneath it writes on a connection opened read-only.
// TestRules has values near each other the same, and a sync leave them as they are.
func TestRules(t *testing.T) {
	eachServer(t, "rules", func(t *testing.T, source, target place) {
		fill := func(p place, rows ...string) {
			p.run(t, "CREATE TABLE "+p.table("near")+" (id "+p.typed("int")+" NOT NULL, qty "+p.typed("int")+", code "+p.typed("varchar")+", PRIMARY KEY (id))")
			for _, row := range rows {
				p.run(t, "INSERT INTO "+p.table("near")+" (id, qty, code) VALUES ("+row+")")
			}
		}
		fill(source, "1, 10, 'a'", "2, 10, 'b'", "3, 10, 'c'")
		fill(target, "1, 11, 'a'", "2, 12, 'b'", "3, 11, 'x'")
		name := target.fold("near")
		spec := datacompare.Spec{Source: name, Target: name, Rules: []datacompare.Rule{{Target: target.fold("qty"), Numbers: new(1.0)}, {Target: target.fold("id"), Numbers: new(9.0)}}}
		r := compare(t, source, target, spec)
		if got := tally(t, r.Tables[0]); got != (counts{0, 2, 0, 1}) {
			t.Fatalf("found %v", got)
		}
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if n := target.count(t, "SELECT COUNT(*) FROM "+target.table("near")+" WHERE qty = 11"); n != 2 {
			t.Errorf("a value that is the same by its rule was written: %d are as they were", n)
		}
		if got := tally(t, compare(t, source, target, spec).Tables[0]); got != (counts{0, 0, 0, 3}) {
			t.Errorf("after the sync there are %v", got)
		}
	})
}

// TestWholeRows compares tables that no key names the rows of, each row as often as it is there.
func TestWholeRows(t *testing.T) {
	eachServer(t, "whole", func(t *testing.T, source, target place) {
		fill := func(p place, rows ...string) {
			p.run(t, "CREATE TABLE "+p.table("loose")+" (code "+p.typed("varchar")+", qty "+p.typed("int")+")")
			for _, row := range rows {
				p.run(t, "INSERT INTO "+p.table("loose")+" (code, qty) VALUES ("+row+")")
			}
		}
		fill(source, "'a', 1", "'a', 1", "'a', 1", "'b', 2", "NULL, 3", "'E', 5")
		fill(target, "'a', 1", "NULL, 3", "'c', 4", "'c', 4", "'a', 1", "'e', 5")
		name := target.fold("loose")
		spec := datacompare.Spec{Source: name, Target: name, Whole: true}
		r := compare(t, source, target, spec)
		if got := tally(t, r.Tables[0]); got != (counts{3, 0, 3, 3}) {
			t.Fatalf("found %v", got)
		}
		inserts, deletes := r.Tables[0].Shown(datacompare.Insert), r.Tables[0].Shown(datacompare.Delete)
		if len(inserts) != 3 || len(deletes) != 2 {
			t.Fatalf("%d and %d rows are shown", len(inserts), len(deletes))
		}
		for _, row := range deletes {
			if want := map[string]uint64{"c|4": 2, "e|5": 1}[shownRow(row.Target)]; row.Times != want {
				t.Errorf("%s is there %d times more, want %d", shownRow(row.Target), row.Times, want)
			}
		}
		if _, err := r.Sync(t.Context(), everything(r), nil); err == nil || !strings.Contains(err.Error(), "needs a key") {
			t.Errorf("a sync of whole rows: %v", err)
		}
		spec.Rules = []datacompare.Rule{{Target: target.fold("code"), IgnoreCase: true}}
		if got := tally(t, compare(t, source, target, spec).Tables[0]); got != (counts{2, 0, 2, 4}) {
			t.Errorf("with no regard to case, found %v", got)
		}
	})
}

// TestWholeRowsOfAFile compares a file's whole rows with a table's, in one read of them and in several.
func TestWholeRowsOfAFile(t *testing.T) {
	var text strings.Builder
	text.WriteString("id,qty\n")
	for i := range 3000 {
		fmt.Fprintf(&text, "%d,%d.0\n", i%1000, i%7)
	}
	text.WriteString("x,1\n")
	source := opened(t, "a", text.String())
	s := servers[slices.IndexFunc(servers, func(s server) bool { return s.name == "sqlite" })]
	target := s.place(t, "whole_file")
	target.run(t, "CREATE TABLE "+target.table("a")+" (id INTEGER, qty INTEGER)",
		"INSERT INTO "+target.table("a")+" WITH RECURSIVE n(i) AS (SELECT 5 UNION ALL SELECT i + 1 FROM n WHERE i < 3009) SELECT i % 1000, i % 7 FROM n")
	for _, held := range []int{8 << 20, 1000} {
		undo := datacompare.SetHeldRows(held)
		r := compareSides(t, source, datacompare.Side{DB: target.db, Schema: "main"}, datacompare.Spec{Source: "a", Target: "a", Whole: true}).Tables[0]
		undo()
		if got := tally(t, r); got != (counts{5, 0, 10, 2995}) || r.Skipped != 1 {
			t.Errorf("holding %d rows, found %v, and %d not compared", held, got, r.Skipped)
		}
	}
}

func TestReadOnly(t *testing.T) {
	eachServer(t, "readonly", func(t *testing.T, source, target place) {
		if target.engine == dbselectv1.Engine_ENGINE_SQLSERVER {
			t.Skip("SQL Server opens no session read-only")
		}
		if slices.Contains(target.lacks, "read-only") {
			t.Skip("Oracle opens a session read-only from 21c on")
		}
		create := func(p place) string {
			return "CREATE TABLE " + p.table("held") + " (id " + p.typed("int") + " NOT NULL PRIMARY KEY)"
		}
		insert := "INSERT INTO %s (id) VALUES (1)"
		source.run(t, create(source), fmt.Sprintf(insert, source.table("held")))
		target.run(t, create(target))
		held := target
		held.db = target.open(t, "", true)
		r := compare(t, source, held)
		if _, err := r.Sync(t.Context(), everything(r), nil); !errors.Is(err, datacompare.ErrReadOnly) {
			t.Errorf("a sync: %v", err)
		}
		w, err := held.db.DataWriter(t.Context())
		if err == nil {
			_, err = w.ExecData(t.Context(), []engine.DataStatement{{SQL: fmt.Sprintf(insert, target.table("held"))}})
			if err == nil {
				err = w.Commit(t.Context())
			}
			w.Rollback()
		}
		if err == nil {
			t.Error("the engine wrote on a read-only connection")
		}
		if n := target.count(t, "SELECT COUNT(*) FROM "+target.table("held")); n != 0 {
			t.Errorf("the target has %d rows", n)
		}
	})
}

// TestSettings compares columns of two collations, from sessions in two time zones.
func TestSettings(t *testing.T) {
	collations := map[dbselectv1.Engine][2]string{
		dbselectv1.Engine_ENGINE_POSTGRESQL: {` COLLATE "C"`, ` COLLATE "en-x-icu"`},
		dbselectv1.Engine_ENGINE_MYSQL:      {" COLLATE utf8mb4_bin", " COLLATE utf8mb4_0900_ai_ci"},
		dbselectv1.Engine_ENGINE_MARIADB:    {" COLLATE utf8mb4_bin", " COLLATE utf8mb4_unicode_ci"},
		dbselectv1.Engine_ENGINE_SQLITE:     {" COLLATE BINARY", " COLLATE NOCASE"},
		dbselectv1.Engine_ENGINE_SQLSERVER:  {" COLLATE Latin1_General_BIN2", " COLLATE Latin1_General_CI_AS"},
	}
	zones := map[dbselectv1.Engine]string{
		dbselectv1.Engine_ENGINE_POSTGRESQL: "timezone=Asia/Tokyo",
		dbselectv1.Engine_ENGINE_MYSQL:      "time_zone=%27%2B09%3A00%27",
		dbselectv1.Engine_ENGINE_MARIADB:    "time_zone=%27%2B09%3A00%27",
	}
	eachServer(t, "settings", func(t *testing.T, source, target place) {
		words := []string{"a", "B", "c", "Ab", "aC", "_x", "Z", "z1", "é", "f", "10", "9", "-1", "a b", "a-b", "É2"}
		fill := func(p place, side int) []string {
			out := []string{"CREATE TABLE " + p.table("worded") + " (k " + p.typed("varchar") + collations[p.engine][side] + " NOT NULL PRIMARY KEY, at_ " + p.typed("instant") + ", v " + p.typed("int") + ")"}
			for i, w := range words {
				if i%4 == side {
					continue
				}
				out = append(out, fmt.Sprintf("INSERT INTO %s (k, at_, v) VALUES (%s, %s, %d)", p.table("worded"), p.literal("varchar", w), p.literal("instant", fmt.Sprintf("2026-07-01 12:00:%02d", i)), i%4/2*side))
			}
			return out
		}
		source.run(t, fill(source, 0)...)
		target.run(t, fill(target, 1)...)
		if zone := zones[source.engine]; zone != "" {
			source.db = source.open(t, zone, false)
		}
		r := compare(t, source, target)
		if got := tally(t, r.Tables[0]); got != (counts{4, 8, 4, 0}) {
			t.Fatalf("found %v", got)
		}
		for _, row := range r.Tables[0].Shown(datacompare.Update) {
			if len(row.Changed) != 1 {
				logChanged(t, r.Tables[0], row)
				t.Error("two time zones read one moment as two")
			}
		}
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if got := tally(t, compare(t, source, target).Tables[0]); got != (counts{3: 12}) {
			t.Errorf("after the sync: %v", got)
		}
	})
}

// TestStamped checks that an update leaves a column MySQL sets by itself as the source has it, the key's included.
func TestStamped(t *testing.T) {
	eachServer(t, "stamped", func(t *testing.T, source, target place) {
		if e := target.engine; e != dbselectv1.Engine_ENGINE_MYSQL && e != dbselectv1.Engine_ENGINE_MARIADB {
			t.Skip("only MySQL and MariaDB set a column at every update")
		}
		stamp := "timestamp(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)"
		fill := func(p place, v int) []string {
			out := []string{
				"CREATE TABLE " + p.table("stamped") + " (id int PRIMARY KEY, touched " + stamp + ", v int)",
				"CREATE TABLE " + p.table("keyed") + " (k " + stamp + " PRIMARY KEY, up " + strings.Replace(stamp, " NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)", " NULL", 1) + ", FOREIGN KEY (up) REFERENCES " + p.table("keyed") + " (k), v int)",
			}
			for i := range 6 {
				at := func(i int) string { return fmt.Sprintf("'2026-01-01 00:00:%02d'", i) }
				out = append(out, fmt.Sprintf("INSERT INTO %s (id, touched, v) VALUES (%d, %s, %d)", p.table("stamped"), i, at(i), i*v))
				out = append(out, fmt.Sprintf("INSERT INTO %s (k, up, v) VALUES (%s, NULL, %d)", p.table("keyed"), at(i+v*3), i*v))
			}
			for i := range 5 {
				at := func(i int) string { return fmt.Sprintf("'2026-01-01 00:00:%02d'", i+v*3) }
				out = append(out, fmt.Sprintf("UPDATE %s SET up = %s, k = k WHERE k = %s", p.table("keyed"), at(i+1), at(i)))
			}
			return out
		}
		source.run(t, fill(source, 1)...)
		target.run(t, fill(target, 2)...)
		r := compare(t, source, target)
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if got, want := tallies(t, compare(t, source, target)), "keyed [0 0 0 6], stamped [0 0 0 6]"; got != want {
			t.Errorf("after the sync: %s", got)
		}

		// Left out, it stays as it was.
		target.run(t, "UPDATE "+target.table("stamped")+" SET v = -1, touched = '2020-01-01'")
		r = compare(t, source, target, datacompare.Spec{Source: "stamped", Target: "stamped", Leave: []string{"touched"}})
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		if n := target.count(t, "SELECT count(*) FROM "+target.table("stamped")+" WHERE v >= 0 AND touched = '2020-01-01'"); n != 6 {
			t.Errorf("a column left out was changed: %d of 6 rows are as they were", n)
		}
	})
}

// TestMemory compares two tables of a hundred thousand rows a side and then two far larger, and checks that the
// second takes no more memory than the first. It takes minutes, so it runs only when asked for.
func TestMemory(t *testing.T) {
	large, err := strconv.Atoi(os.Getenv("DBSELECT_TEST_MEMORY"))
	if err != nil {
		t.Skip("set DBSELECT_TEST_MEMORY to the larger tables' rows, as 1000000, to run")
	}
	// Each engine's numbers from 1. MySQL has no short way to say them, and shares MariaDB's driver.
	numbers := map[dbselectv1.Engine]string{
		dbselectv1.Engine_ENGINE_POSTGRESQL: "SELECT i FROM generate_series(1, %d) i",
		dbselectv1.Engine_ENGINE_MARIADB:    "SELECT seq AS i FROM seq_1_to_%d",
		dbselectv1.Engine_ENGINE_SQLITE:     "SELECT value AS i FROM (WITH RECURSIVE n(value) AS (SELECT 1 UNION ALL SELECT value + 1 FROM n WHERE value < %d) SELECT value FROM n)",
		dbselectv1.Engine_ENGINE_SQLSERVER:  "SELECT value AS i FROM GENERATE_SERIES(1, %d)",
		dbselectv1.Engine_ENGINE_ORACLE:     "SELECT a.i * 10000 + b.i AS i FROM (SELECT LEVEL - 1 AS i FROM dual CONNECT BY LEVEL <= 1000) a, (SELECT LEVEL AS i FROM dual CONNECT BY LEVEL <= 10000) b WHERE a.i * 10000 + b.i <= %d",
	}
	for _, s := range servers {
		if s.older || !s.set() || s.engine == dbselectv1.Engine_ENGINE_MYSQL {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			source, target := s.place(t, "memory_in"), s.place(t, "memory_out")
			peaks := map[int]int{}
			for _, rows := range []int{100_000, large} {
				name := fmt.Sprintf("rows_%d", rows)
				for side, p := range []place{source, target} {
					p.run(t, "CREATE TABLE "+p.table(name)+" (id "+p.typed("bigint")+" NOT NULL PRIMARY KEY, v "+p.typed("bigint")+", note "+p.typed("varchar")+")",
						fmt.Sprintf("INSERT INTO "+p.table(name)+" (id, v, note) SELECT i, CASE WHEN i <= 1000 THEN i + %d ELSE i END, 'a note of some forty bytes, as rows have' FROM (%s) made", side, fmt.Sprintf(numbers[p.engine], rows)))
				}
				plan, err := datacompare.NewPlan(t.Context(), datacompare.Side{DB: source.db, Schema: source.schema}, datacompare.Side{DB: target.db, Schema: target.schema},
					[]datacompare.Spec{{Source: source.fold(name), Target: target.fold(name)}}, true)
				if err != nil {
					t.Fatal(err)
				}
				debug.FreeOSMemory()
				if err := os.WriteFile("/proc/self/clear_refs", []byte("5"), 0o600); err != nil {
					t.Skip(err)
				}
				// What making the tables left behind is not the compare's.
				before := resident(t, "VmRSS:")
				start := time.Now()
				r, err := plan.Compare(t.Context(), nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				took := time.Since(start)
				if got := tally(t, r.Tables[0]); got != (counts{0, 1000, 0, uint64(rows - 1000)}) {
					t.Errorf("%d rows: found %v", rows, got)
				}
				peaks[rows] = resident(t, "VmHWM:") - before
				t.Logf("%d rows a side: %s, at most %d MB over the %d MB before it", rows, took.Round(time.Millisecond), peaks[rows]>>10, before>>10)
			}
			if grew := peaks[large] - peaks[100_000]; grew > 16<<10 {
				t.Errorf("%d rows a side took %d MB more", large, grew>>10)
			}
		})
	}
}

// resident reads this process's memory in KB, by its name in /proc/self/status.
func resident(t *testing.T, name string) int {
	t.Helper()
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	var kb int
	_, after, _ := strings.Cut(string(status), name)
	if _, err := fmt.Sscan(after, &kb); err != nil {
		t.Fatal(err)
	}
	return kb
}

// TestRegionsOfOtherDigits: a zone's region is kept between columns that hold other digits of a second too, and one that
// holds fewer has the source's value as it rounds it.
func TestRegionsOfOtherDigits(t *testing.T) {
	for _, s := range servers {
		if !s.oracle() {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			if !s.set() {
				t.Skipf("%s is not set", s.name)
			}
			turn(t, s)
			source, target := s.place(t, "digits_in"), s.place(t, "digits_out")
			source.run(t, "CREATE TABLE "+source.table("meets")+" (id NUMBER(9) PRIMARY KEY, more TIMESTAMP(0) WITH TIME ZONE, less TIMESTAMP(9) WITH TIME ZONE)",
				"INSERT INTO "+source.table("meets")+" VALUES (1, TIMESTAMP '2026-01-15 09:00:00 America/New_York', TIMESTAMP '2026-12-31 23:59:59.9996 America/New_York')",
				"INSERT INTO "+source.table("meets")+" VALUES (2, TIMESTAMP '2026-01-15 09:00:00 -05:00', TIMESTAMP '2026-01-15 09:00:00.1234 -05:00')")
			target.run(t, "CREATE TABLE "+target.table("meets")+" (id NUMBER(9) PRIMARY KEY, more TIMESTAMP(6) WITH TIME ZONE, less TIMESTAMP(3) WITH TIME ZONE)",
				"INSERT INTO "+target.table("meets")+" VALUES (1, TIMESTAMP '2026-01-15 09:00:00 -05:00', NULL)")
			r := compare(t, source, target)
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Fatal(err)
			}
			got := fmt.Sprint(target.values(t, "SELECT id || ' ' || UPPER(TO_CHAR(more, 'YYYY-MM-DD HH24:MI:SS TZR') || ' ' || TO_CHAR(less, 'YYYY-MM-DD HH24:MI:SS.FF3 TZR')) FROM "+target.table("meets")+" ORDER BY id"))
			if want := "1 2026-01-15 09:00:00 AMERICA/NEW_YORK 2027-01-01 00:00:00.000 AMERICA/NEW_YORK, 2 2026-01-15 09:00:00 -05:00 2026-01-15 09:00:00.123 -05:00"; got != want {
				t.Errorf("after the sync the target holds\n%s\nwant\n%s", got, want)
			}
			if again := tally(t, compare(t, source, target).Tables[0]); again != (counts{0, 0, 0, 2}) {
				t.Errorf("after the sync the compare found %v", again)
			}
		})
	}
}

// TestRegions: a zone named by its region is written as that region, and differs from the offset it has that day.
func TestRegions(t *testing.T) {
	for _, s := range servers {
		if !s.oracle() {
			continue
		}
		t.Run(s.name, func(t *testing.T) {
			if !s.set() {
				t.Skipf("%s is not set", s.name)
			}
			turn(t, s)
			source, target := s.place(t, "regions_in"), s.place(t, "regions_out")
			for _, p := range []place{source, target} {
				p.run(t, "CREATE TABLE "+p.table("meets")+" (id NUMBER(9) PRIMARY KEY, starts TIMESTAMP(0) WITH TIME ZONE, exact TIMESTAMP(9) WITH TIME ZONE)")
			}
			twice := "TO_TIMESTAMP_TZ('2026-11-01 01:30:00.000000001 America/New_York %s', 'YYYY-MM-DD HH24:MI:SS.FF9 TZR TZD')"
			source.run(t,
				"INSERT INTO "+source.table("meets")+" VALUES (1, TIMESTAMP '2026-01-15 09:00:00 America/New_York', "+fmt.Sprintf(twice, "EDT")+")",
				"INSERT INTO "+source.table("meets")+" VALUES (2, TIMESTAMP '2026-01-15 09:00:00 America/New_York', "+fmt.Sprintf(twice, "EST")+")",
				"INSERT INTO "+source.table("meets")+" VALUES (3, TIMESTAMP '2026-01-15 09:00:00 -05:00', NULL)")
			target.run(t,
				"INSERT INTO "+target.table("meets")+" VALUES (2, TIMESTAMP '2026-01-15 09:00:00 -05:00', "+fmt.Sprintf(twice, "EST")+")",
				"INSERT INTO "+target.table("meets")+" VALUES (3, TIMESTAMP '2026-01-15 09:00:00 -05:00', NULL)")
			r := compare(t, source, target)
			if got := tally(t, r.Tables[0]); got != (counts{1, 1, 0, 1}) {
				t.Errorf("the compare found %v", got)
			}
			if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
				t.Fatal(err)
			}
			content := func(p place) string {
				return fmt.Sprint(p.values(t, "SELECT id || ' ' || TO_CHAR(starts, 'YYYY-MM-DD HH24:MI:SS TZR TZD') || ' ' || TO_CHAR(exact, 'YYYY-MM-DD HH24:MI:SS.FF9 TZR TZD') FROM "+p.table("meets")+" ORDER BY id"))
			}
			if got, want := content(target), content(source); got != want {
				t.Errorf("after the sync the target holds\n%s\nwant\n%s", got, want)
			}
		})
	}
}
