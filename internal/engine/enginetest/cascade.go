package enginetest

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Cascades is a database for the cascade suite, which makes its own tables in its default schema.
type Cascades struct {
	DB engine.DB
	// RowByRow is an engine that checks a foreign key at each row, not at the statement's end: MySQL and MariaDB,
	// whose cascade deletes rows that reference each other deepest first and refuses rows in a cycle.
	RowByRow bool
	// Fold names a table its unquoted name makes: Oracle's upper case. Nil keeps the name as written.
	Fold func(string) string
	// Drop drops a table that may not exist: DROP TABLE IF EXISTS where nil.
	Drop func(table string) string
	// OneRow is an engine whose VALUES takes one row, as Firebird's: the suite inserts a row a statement.
	OneRow bool
	// RoundTrips, where set, is how many round trips DB has made to its server (RoundTrips), on an engine whose
	// closure is one round trip whatever its depth: the chain's preview from its head takes as many as from its
	// last two people.
	RoundTrips func() int
}

// statements are the suite's tables and rows, an insert a row a statement where the engine takes one row.
func (c Cascades) statements() []string {
	if !c.OneRow {
		return cascadeTables
	}
	var out []string
	for _, statement := range cascadeTables {
		into, values, ok := strings.Cut(statement, " VALUES (")
		if !ok {
			out = append(out, statement)
			continue
		}
		for _, row := range strings.Split(strings.TrimSuffix(values, ")"), "), (") {
			out = append(out, into+" VALUES ("+row+")")
		}
	}
	return out
}

var cascadeTables = []string{
	"CREATE TABLE cascade_people (id INT PRIMARY KEY, mentor_id INT, FOREIGN KEY (mentor_id) REFERENCES cascade_people (id))",
	"CREATE TABLE cascade_pets (id INT PRIMARY KEY, owner_id INT NOT NULL, FOREIGN KEY (owner_id) REFERENCES cascade_people (id) ON DELETE CASCADE)",
	"CREATE TABLE cascade_visits (id INT PRIMARY KEY, pet_id INT, FOREIGN KEY (pet_id) REFERENCES cascade_pets (id))",
	// No key: two of its rows are alike.
	"CREATE TABLE cascade_tags (pet_id INT, FOREIGN KEY (pet_id) REFERENCES cascade_pets (id))",
	// A key that sets NULL: its rows outlive their pets, so the walk neither deletes nor counts them.
	"CREATE TABLE cascade_notes (id INT PRIMARY KEY, pet_id INT, FOREIGN KEY (pet_id) REFERENCES cascade_pets (id) ON DELETE SET NULL)",
	// People 3 and 4 name 1 as their mentor, and 5 names 3.
	"INSERT INTO cascade_people VALUES (1, NULL), (2, NULL), (3, 1), (4, 1), (5, 3)",
	"INSERT INTO cascade_pets VALUES (1, 1), (2, 1), (3, 2), (4, 5)",
	"INSERT INTO cascade_visits VALUES (1, 1), (2, 1), (3, 3), (4, 4)",
	"INSERT INTO cascade_tags VALUES (1), (1), (4), (3)",
	"INSERT INTO cascade_notes VALUES (1, 1), (2, 3)",
}

// Cascade walks a delete through a self-referencing table, a cascading key, keys of no action, and a table with
// no key, and deletes what it reached, leaving a key that sets NULL to the database. A row is inserted into the table with no key, which needs none.
func Cascade(t *testing.T, c Cascades) {
	ctx := t.Context()
	name := func(table string) string {
		if c.Fold == nil {
			return table
		}
		return c.Fold(table)
	}
	deleter, ok := c.DB.(engine.CascadeDeleter)
	if !ok {
		t.Fatal("the engine does not delete in cascade")
	}
	console, err := c.DB.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	drop := func(table string) string {
		if c.Drop != nil {
			return c.Drop(table)
		}
		return "DROP TABLE IF EXISTS " + table
	}
	for _, table := range []string{"cascade_notes", "cascade_tags", "cascade_visits", "cascade_pets", "cascade_people"} {
		Run(t, console, drop(table))
	}
	for _, statement := range c.statements() {
		Run(t, console, statement)
	}
	// A console may hold what it writes until Commit, as Oracle's does.
	if tx, ok := console.(engine.Transactor); ok {
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	cascadeDiagram(t, c.DB, name)
	person := func(id string) []*dbselectv1.RowKey {
		return []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{dbselectv1.Cell_builder{Text: proto.String(id)}.Build()}}.Build()}
	}
	type reach struct {
		rows     uint64
		depth    uint32
		onDelete string
		via      string
	}
	check := func(t *testing.T, got []*dbselectv1.DependentRows, want map[string]reach) {
		t.Helper()
		folded := make(map[string]reach, len(want))
		for table, w := range want {
			w.via = name(w.via)
			folded[name(table)] = w
		}
		if len(got) != len(want) || got[0].GetName() != name("cascade_people") {
			t.Fatalf("reached %v, want %v", got, want)
		}
		for _, d := range got {
			w := folded[d.GetName()]
			// MariaDB names a key's unstated action restrict, the others no action.
			action := d.GetOnDelete() == w.onDelete || w.onDelete == "no action" && d.GetOnDelete() == "restrict"
			if d.GetRowCount() != w.rows || d.GetDepth() != w.depth || !action || d.GetViaName() != w.via {
				t.Errorf("%s = %v, want %+v", d.GetName(), d, w)
			}
		}
	}
	counts := func(t *testing.T, want map[string]uint64) {
		t.Helper()
		for table, n := range want {
			if got, err := c.DB.Count(ctx, c.DB.Info().DefaultSchema, name(table), nil, ""); err != nil || got != n {
				t.Errorf("%s has %d rows, want %d: %v", table, got, n, err)
			}
		}
	}
	orphaned := func(t *testing.T, want uint64) {
		t.Helper()
		if got, err := c.DB.Count(ctx, c.DB.Info().DefaultSchema, name("cascade_notes"), nil, name("pet_id")+" IS NULL"); err != nil || got != want {
			t.Errorf("cascade_notes has %d rows of no pet, want %d: %v", got, want, err)
		}
	}
	everyone := map[string]reach{
		"cascade_people": {rows: 4},
		"cascade_pets":   {rows: 3, depth: 1, onDelete: "cascade", via: "cascade_people"},
		"cascade_visits": {rows: 3, depth: 2, onDelete: "no action", via: "cascade_pets"},
		"cascade_tags":   {rows: 3, depth: 2, onDelete: "no action", via: "cascade_pets"},
	}

	t.Run("a delete without the cascade is refused as referenced", func(t *testing.T) {
		editor := c.DB.(engine.Editor)
		statements, err := editor.Plan(ctx, c.DB.Info().DefaultSchema, name("cascade_people"), engine.Changes{Deletes: person("2")})
		if err != nil {
			t.Fatal(err)
		}
		if err := editor.Apply(ctx, statements); !c.DB.Describe(err).GetReferenced() {
			t.Errorf("err = %v, described as %v", err, c.DB.Describe(err))
		}
	})

	t.Run("a preview counts and changes nothing", func(t *testing.T) {
		got, err := deleter.PreviewDelete(ctx, c.DB.Info().DefaultSchema, name("cascade_people"), person("1"))
		if err != nil {
			t.Fatal(err)
		}
		check(t, got, everyone)
		counts(t, map[string]uint64{"cascade_people": 5, "cascade_pets": 4, "cascade_visits": 4, "cascade_tags": 4, "cascade_notes": 2})
	})

	t.Run("a delete takes what references its rows", func(t *testing.T) {
		total, statements, got, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_people"), engine.Changes{Deletes: person("2")})
		if err != nil {
			t.Fatal(err)
		}
		one := map[string]reach{
			"cascade_people": {rows: 1},
			"cascade_pets":   {rows: 1, depth: 1, onDelete: "cascade", via: "cascade_people"},
			"cascade_visits": {rows: 1, depth: 2, onDelete: "no action", via: "cascade_pets"},
			"cascade_tags":   {rows: 1, depth: 2, onDelete: "no action", via: "cascade_pets"},
		}
		check(t, got, one)
		if total != 4 || len(statements) != 4 {
			t.Errorf("deleted %d rows: %q", total, statements)
		}
		counts(t, map[string]uint64{"cascade_people": 4, "cascade_pets": 3, "cascade_visits": 3, "cascade_tags": 3, "cascade_notes": 2})
		orphaned(t, 1)
	})

	t.Run("a new row needs no row key", func(t *testing.T) {
		editor := c.DB.(engine.Editor)
		before, err := c.DB.Count(ctx, c.DB.Info().DefaultSchema, name("cascade_tags"), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		row := dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{dbselectv1.CellChange_builder{
			Column: proto.String(name("pet_id")),
			Value:  dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build(),
		}.Build()}}.Build()
		statements, err := editor.Plan(ctx, c.DB.Info().DefaultSchema, name("cascade_tags"), engine.Changes{Inserts: []*dbselectv1.NewRow{row}})
		if err != nil {
			t.Fatal(err)
		}
		if err := editor.Apply(ctx, statements); err != nil {
			t.Fatal(err)
		}
		counts(t, map[string]uint64{"cascade_tags": before + 1})
	})

	t.Run("rows that reference each other", func(t *testing.T) {
		total, log, got, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_people"), engine.Changes{Deletes: person("1")})
		if err != nil {
			t.Fatal(err)
		}
		check(t, got, everyone)
		if total != 13 {
			t.Errorf("deleted %d rows", total)
		}
		// Person 5 names 3, who names 1: three depths, one statement each where each row is checked.
		if deepest := slices.ContainsFunc(log, func(l string) bool { return strings.Contains(l, "deepest first in 3 statements") }); deepest != c.RowByRow {
			t.Errorf("log = %q", log)
		}
		counts(t, map[string]uint64{"cascade_people": 0, "cascade_pets": 0, "cascade_visits": 0, "cascade_tags": 1, "cascade_notes": 2})
		orphaned(t, 2)
	})

	t.Run("rows that reference each other in a cycle", func(t *testing.T) {
		for _, statement := range []string{
			"INSERT INTO cascade_people VALUES (10, NULL)",
			"INSERT INTO cascade_people VALUES (11, 10)",
			"INSERT INTO cascade_people VALUES (12, 11)",
			"UPDATE cascade_people SET mentor_id = 12 WHERE id = 10",
		} {
			Run(t, console, statement)
		}
		if tx, ok := console.(engine.Transactor); ok {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		total, _, _, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_people"), engine.Changes{Deletes: person("10")})
		if !c.RowByRow {
			if err != nil || total != 3 {
				t.Fatalf("deleted %d rows: %v", total, err)
			}
			counts(t, map[string]uint64{"cascade_people": 0})
			return
		}
		if !errors.Is(err, engine.ErrCycle) || !strings.Contains(err.Error(), "(10), (11), (12)") {
			t.Fatalf("err = %v", err)
		}
		counts(t, map[string]uint64{"cascade_people": 3})
	})

	// A chain of people, each the mentor of the next, deleted from its head: deeper than MySQL's and MariaDB's
	// default limit of 1,000 on a recursive CTE. A walk that made a table's temporary table again for each depth
	// previewed it in 12 s on SQL Server, 72 s on MySQL, and more than 500 s on CockroachDB (2026-11-23); a walk
	// that follows a key to its own table in one statement, or in one a depth copying its new rows alone, in
	// under 1 s. MariaDB 10.6 and 10.11 deleted it in 79 s and 69 s, a statement a depth each scanning the table,
	// until 2026-11-26.
	t.Run("a chain deleted from its head", func(t *testing.T) {
		Run(t, console, drop("cascade_chain"))
		Run(t, console, "CREATE TABLE cascade_chain (id INT PRIMARY KEY, mentor_id INT, FOREIGN KEY (mentor_id) REFERENCES cascade_chain (id))")
		batch := 100
		if c.OneRow {
			batch = 1
		}
		for first := 1; first <= chain; first += batch {
			var rows []string
			for id := first; id < first+batch && id <= chain; id++ {
				mentor := "NULL"
				if id > 1 {
					mentor = strconv.Itoa(id - 1)
				}
				rows = append(rows, fmt.Sprintf("(%d, %s)", id, mentor))
			}
			Run(t, console, "INSERT INTO cascade_chain VALUES "+strings.Join(rows, ", "))
		}
		if tx, ok := console.(engine.Transactor); ok {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if c.RoundTrips != nil {
			previewed := func(id int) int {
				before := c.RoundTrips()
				if _, err := deleter.PreviewDelete(ctx, c.DB.Info().DefaultSchema, name("cascade_chain"), person(strconv.Itoa(id))); err != nil {
					t.Fatal(err)
				}
				return c.RoundTrips() - before
			}
			// The first opens what connections the preview needs.
			previewed(chain - 1)
			if last, head := previewed(chain-1), previewed(1); head != last {
				t.Errorf("previewed in %d round trips from the head and %d from the last two people", head, last)
			}
		}
		begin := time.Now()
		got, err := deleter.PreviewDelete(ctx, c.DB.Info().DefaultSchema, name("cascade_chain"), person("1"))
		if err != nil || len(got) != 1 || got[0].GetRowCount() != chain {
			t.Fatalf("reached %v: %v", got, err)
		}
		previewed := time.Since(begin)
		if previewed > 10*time.Second {
			t.Errorf("previewed in %v", previewed)
		}
		begin = time.Now()
		total, log, _, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_chain"), engine.Changes{Deletes: person("1")})
		if err != nil || total != chain {
			t.Fatalf("deleted %d rows: %v", total, err)
		}
		if applied := time.Since(begin); applied > 10*time.Second {
			t.Errorf("deleted in %v", applied)
		}
		if deepest := strings.Contains(strings.Join(log, "\n"), fmt.Sprintf("deepest first in %d statements", chain)); deepest != c.RowByRow {
			t.Errorf("log = %q", log)
		}
		Run(t, console, drop("cascade_chain"))
	})

	// Two keys to the table itself, each of two columns: a person's mother and father, of the same household,
	// reached from the person and from the household.
	t.Run("a table of two keys to itself, of two columns each", func(t *testing.T) {
		Run(t, console, drop("cascade_family"))
		Run(t, console, drop("cascade_households"))
		Run(t, console, "CREATE TABLE cascade_households (id INT PRIMARY KEY)")
		Run(t, console, "CREATE TABLE cascade_family (household INT NOT NULL, id INT NOT NULL, mother INT, father INT, PRIMARY KEY (household, id), "+
			"FOREIGN KEY (household) REFERENCES cascade_households (id), "+
			"FOREIGN KEY (household, mother) REFERENCES cascade_family (household, id), FOREIGN KEY (household, father) REFERENCES cascade_family (household, id))")
		// In household 1, 3 is the child of 1 and 2, 4 of 3, and 5 of 4. In household 2, 2 is the child of 1.
		for _, statement := range []string{
			"INSERT INTO cascade_households VALUES (1)", "INSERT INTO cascade_households VALUES (2)",
			"INSERT INTO cascade_family VALUES (1, 1, NULL, NULL)", "INSERT INTO cascade_family VALUES (1, 2, NULL, NULL)",
			"INSERT INTO cascade_family VALUES (1, 3, 1, 2)", "INSERT INTO cascade_family VALUES (1, 4, 3, NULL)",
			"INSERT INTO cascade_family VALUES (1, 5, NULL, 4)", "INSERT INTO cascade_family VALUES (2, 1, NULL, NULL)",
			"INSERT INTO cascade_family VALUES (2, 2, 1, NULL)",
		} {
			Run(t, console, statement)
		}
		if tx, ok := console.(engine.Transactor); ok {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
		first := []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("1"), cell("1")}}.Build()}
		total, log, _, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_family"), engine.Changes{Deletes: first})
		if err != nil || total != 4 {
			t.Fatalf("deleted %d rows: %v", total, err)
		}
		if deepest := strings.Contains(strings.Join(log, "\n"), "deepest first in 4 statements"); deepest != c.RowByRow {
			t.Errorf("log = %q", log)
		}
		second := []*dbselectv1.RowKey{dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell("2")}}.Build()}
		total, log, _, err = deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_households"), engine.Changes{Deletes: second})
		if err != nil || total != 3 {
			t.Fatalf("deleted %d rows: %v", total, err)
		}
		if deepest := strings.Contains(strings.Join(log, "\n"), "deepest first in 2 statements"); deepest != c.RowByRow {
			t.Errorf("log = %q", log)
		}
		counts(t, map[string]uint64{"cascade_family": 1, "cascade_households": 1})
		Run(t, console, drop("cascade_family"))
		Run(t, console, drop("cascade_households"))
	})

	// A walk through more tables that other keys reference than Oracle allows private temporary tables a session
	// (16, ORA-32460): each table references the one before it, keyed by a number or by text in turn.
	t.Run("a walk through 20 tables", func(t *testing.T) {
		table := func(i int) string { return fmt.Sprintf("cascade_wide_%d", i) }
		key := func(i, row int) string {
			if i%2 == 1 {
				return fmt.Sprintf("'r%d'", row)
			}
			return strconv.Itoa(row)
		}
		kind := func(i int) string {
			if i%2 == 1 {
				return "VARCHAR(10)"
			}
			return "INT"
		}
		for i := wide - 1; i >= 0; i-- {
			Run(t, console, drop(table(i)))
		}
		for i := range wide {
			create := "CREATE TABLE " + table(i) + " (id " + kind(i) + " PRIMARY KEY"
			if i > 0 {
				create += ", up " + kind(i-1) + " NOT NULL, FOREIGN KEY (up) REFERENCES " + table(i-1) + " (id)"
			}
			Run(t, console, create+")")
			for row := 1; row <= 2; row++ {
				values := key(i, row)
				if i > 0 {
					values += ", " + key(i-1, row)
				}
				Run(t, console, "INSERT INTO "+table(i)+" VALUES ("+values+")")
			}
		}
		if tx, ok := console.(engine.Transactor); ok {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		total, _, got, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name(table(0)), engine.Changes{Deletes: person("1")})
		if err != nil || total != wide || len(got) != wide {
			t.Fatalf("deleted %d rows of %d tables: %v", total, len(got), err)
		}
		for i := range wide {
			if got[i].GetName() != name(table(i)) || got[i].GetRowCount() != 1 || got[i].GetDepth() != uint32(i) {
				t.Errorf("reached %v, want %s at depth %d", got[i], table(i), i)
			}
			counts(t, map[string]uint64{table(i): 1})
		}
		for i := wide - 1; i >= 0; i-- {
			Run(t, console, drop(table(i)))
		}
	})

	// A table the walk finds at once and again at the end of a chain: its rows reference the chain's last table, so
	// they go first, though the walk found it shallower.
	t.Run("a table reached by paths of two lengths", func(t *testing.T) {
		tables := []string{"cascade_leaf", "cascade_far", "cascade_mid", "cascade_root"}
		for _, table := range tables {
			Run(t, console, drop(table))
		}
		for _, statement := range []string{
			"CREATE TABLE cascade_root (id INT PRIMARY KEY)",
			"CREATE TABLE cascade_mid (id INT PRIMARY KEY, root_id INT NOT NULL, FOREIGN KEY (root_id) REFERENCES cascade_root (id))",
			"CREATE TABLE cascade_far (id INT PRIMARY KEY, mid_id INT NOT NULL, FOREIGN KEY (mid_id) REFERENCES cascade_mid (id))",
			"CREATE TABLE cascade_leaf (id INT PRIMARY KEY, root_id INT, far_id INT, FOREIGN KEY (root_id) REFERENCES cascade_root (id), " +
				"FOREIGN KEY (far_id) REFERENCES cascade_far (id))",
			"INSERT INTO cascade_root VALUES (1)",
			"INSERT INTO cascade_mid VALUES (1, 1)",
			"INSERT INTO cascade_far VALUES (1, 1)",
			"INSERT INTO cascade_leaf VALUES (1, 1, NULL)",
			"INSERT INTO cascade_leaf VALUES (2, NULL, 1)",
		} {
			Run(t, console, statement)
		}
		if tx, ok := console.(engine.Transactor); ok {
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
		}
		total, log, _, err := deleter.ApplyCascade(ctx, c.DB.Info().DefaultSchema, name("cascade_root"), engine.Changes{Deletes: person("1")})
		if err != nil || total != 5 {
			t.Fatalf("deleted %d rows: %v %q", total, err, log)
		}
		counts(t, map[string]uint64{"cascade_root": 0, "cascade_mid": 0, "cascade_far": 0, "cascade_leaf": 0})
		for _, table := range tables {
			Run(t, console, drop(table))
		}
	})
}

// chain is how many people the deep chain has.
const chain = 1200

// wide is how many tables the wide walk reaches.
const wide = 20
