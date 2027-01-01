package enginetest

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// Migrating is a database whose schema is taken from one structure to another and back by the files the app writes.
type Migrating struct {
	DB     engine.DB
	Driver engine.OfflineDriver
	Schema string
	// Drop drops the schema where it is, each statement run and let refuse, and Setup makes what every pair starts with.
	Drop, Setup []string
	Pairs       map[string]Pair
	// Alike is a line of a snapshot, or a view's definition, as it is compared with what the down brings back: the
	// names a server makes up differ each time.
	Alike func(line string) string
	// Client runs a file in the database's own client, in place of the app's editor.
	Client Client
}

// Pair is a schema's structure before and after, each migrated to the other. {schema} in a statement is the schema.
type Pair struct {
	Old, New []string
	// ByHand are the differences the files leave to be made by hand, each after the file it is in: "up", "down", and of
	// the way from new to old, "back up" and "back down".
	ByHand []string
	// Says are what a file says of itself, each after the file it is in as in ByHand.
	Says []string
	// Loses is what a line of the schema's snapshot has that the files do not bring back, and say so.
	Loses []string
}

// place makes the schema again with what the statements make, and reads it.
func (m Migrating) place(t *testing.T, statements []string) *snapshot.File {
	t.Helper()
	Try(t, m.DB, schemaIn(m.Drop, m.Schema)...)
	ExecCommitted(t, m.DB, schemaIn(append(slices.Clone(m.Setup), statements...), m.Schema)...)
	_, file := TakeSnapshot(t, m.DB, m.Schema)
	return file
}

func migrationSide(t *testing.T, name string, file *snapshot.File) engine.MigrationSide {
	t.Helper()
	return engine.MigrationSide{Snapshot: file, Name: name}
}

// written plans a migration of every difference the app makes, and is its files as they are written.
func written(t *testing.T, driver engine.OfflineDriver, db engine.DB, source, target *snapshot.File) (m *engine.Migration, up, down string) {
	t.Helper()
	s := db.(engine.Snapshotter)
	var chosen []string
	for _, d := range engine.CompareSnapshots(source, target, s.Comparison(), s.SnapshotWords(), engine.WordsOf(db)).Differences {
		if d.HasChange() {
			chosen = append(chosen, d.GetId())
		}
	}
	m, err := engine.PlanMigration(t.Context(), driver, source, target, chosen)
	if err != nil {
		t.Fatal(err)
	}
	up, down = m.Texts(engine.MigrationTitle{
		Source: migrationSide(t, "the source", source), Target: migrationSide(t, "the target", target), Engine: engine.Name(db.Info().Engine),
		Version: "test", Written: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC), UpName: "up.sql", DownName: "down.sql",
	})
	return m, up, down
}

// runFile runs a file whole, as the SQL editor's Run all does.
func runFile(t *testing.T, db engine.DB, text string) {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	run, err := Script(t, console, engine.ExecParams{SQL: text})
	if err != nil {
		t.Fatalf("%v in:\n%s", err, text)
	}
	for i, s := range run.Statements {
		if s.Failed != nil {
			t.Fatalf("statement %d: %v in:\n%s", i+1, s.Failed.GetMessage(), text)
		}
	}
	if tx, ok := console.(engine.Transactor); ok && tx.Transaction() != dbselectv1.TransactionState_TRANSACTION_STATE_NONE {
		if err := tx.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// differs are the ids of what a schema lacks to be the file's, by a compare.
func differs(t *testing.T, db engine.DB, want, got *snapshot.File) []string {
	t.Helper()
	s := db.(engine.Snapshotter)
	var out []string
	for _, d := range engine.CompareSnapshots(want, got, s.Comparison(), s.SnapshotWords(), engine.WordsOf(db)).Differences {
		out = append(out, d.GetId())
	}
	slices.Sort(out)
	return out
}

// handed are the ids a file leaves to be made by hand.
func handed(f engine.MigrationFile) []string {
	var out []string
	for _, g := range f.Gaps {
		if g.Kind == dbselectv1.MigrationGapKind_MIGRATION_GAP_KIND_BY_HAND {
			out = append(out, g.Difference)
		}
	}
	slices.Sort(out)
	return out
}

// lines are a snapshot's, its columns, keys, and indexes in one order, which a compare passes over.
func snapshotLines(t *testing.T, f *snapshot.File, alike func(string) string) []string {
	t.Helper()
	ordered := *f
	ordered.Taken = time.Unix(0, 0)
	sorted := func(rs []snapshot.Relation) []snapshot.Relation {
		rs = slices.Clone(rs)
		for i, r := range rs {
			if f.Engine == "sqlite" {
				// SQLite keeps a statement as it was written, and what is made again is written anew.
				rs[i].Definition, rs[i].Indexes = "", slices.Clone(r.Indexes)
				for j := range r.Indexes {
					rs[i].Indexes[j].Definition = ""
				}
			}
			if r.Kind == "view" && f.Engine != "sqlite" {
				rs[i].Definition = snapshot.Text(alike(strings.Join(strings.Fields(string(r.Definition)), " ")))
			}
			rs[i].Columns = slices.SortedFunc(slices.Values(r.Columns), func(a, b snapshot.Column) int { return strings.Compare(a.Name, b.Name) })
		}
		return rs
	}
	ordered.Tables, ordered.Views = sorted(f.Tables), sorted(f.Views)
	text, err := snapshot.Encode(&ordered)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(string(text), "\n")
}

// unlike are the lines that one of two snapshots has and the other lacks.
func unlike(t *testing.T, want, got *snapshot.File, alike func(string) string) []string {
	if alike == nil {
		alike = func(line string) string { return line }
	}
	t.Helper()
	count := map[string]int{}
	// A comma after a line, or after the last text in it, says only what comes next.
	clean := func(line string) string {
		line = strings.TrimRight(strings.TrimSpace(line), ",")
		if text, ok := strings.CutSuffix(line, `,"`); ok {
			line = text + `"`
		}
		return alike(line)
	}
	for _, line := range snapshotLines(t, want, alike) {
		count[clean(line)]--
	}
	for _, line := range snapshotLines(t, got, alike) {
		count[clean(line)]++
	}
	var out []string
	for line, n := range count {
		if n != 0 && strings.Trim(line, "[]{}") != "" {
			out = append(out, fmt.Sprintf("%+d %s", n, line))
		}
	}
	slices.Sort(out)
	return out
}

// thereAndBack runs a migration's up on a schema that has target's structure and its down after, and says where it is
// not as each file says. It is what the files leave to be made by hand, each after the file it is in.
func thereAndBack(t *testing.T, mig Migrating, source, target *snapshot.File, loses []string) (hand []string, up, down string) {
	t.Helper()
	db, schema, alike := mig.DB, mig.Schema, mig.Alike
	run := func(text string) {
		t.Helper()
		if mig.Client == nil {
			runFile(t, db, text)
		} else if said, err := mig.Client(t, text); err != nil {
			t.Fatalf("%v: %s in:\n%s", err, said, text)
		}
	}
	m, up, down := written(t, mig.Driver, db, source, target)
	if testing.Verbose() {
		t.Logf("%s\n%s", up, down)
	}
	run(up)
	_, after := TakeSnapshot(t, db, schema)
	byHand := handed(m.Up)
	if got := differs(t, db, source, after); !slices.Equal(got, byHand) {
		t.Errorf("the up leaves %q, and says %q: %s\n%s", got, byHand, strings.Join(unlike(t, source, after, alike), "\n"), up)
	}
	run(down)
	_, back := TakeSnapshot(t, db, schema)
	unrestored := slices.DeleteFunc(handed(m.Down), func(id string) bool { return slices.Contains(byHand, id) })
	if got := differs(t, db, target, back); !slices.Equal(got, unrestored) {
		t.Errorf("the down leaves %q, and says %q:\n%s\nafter:\n%s", got, unrestored, down, up)
	}
	if len(unrestored) == 0 {
		var missed []string
		for _, line := range unlike(t, target, back, alike) {
			if !slices.ContainsFunc(loses, func(l string) bool { return strings.Contains(line, l) }) {
				missed = append(missed, line)
			}
		}
		if len(missed) > 0 {
			t.Errorf("the down does not bring back, nor say so: %s\n%s\nafter:\n%s", strings.Join(missed, "\n"), down, up)
		}
	}
	for _, id := range byHand {
		hand = append(hand, "up "+id)
	}
	for _, id := range unrestored {
		hand = append(hand, "down "+id)
	}
	return hand, up, down
}

// unwrapped joins a comment's sentence, which a file breaks between words.
var unwrapped = regexp.MustCompile(`\n-- +`)

// circled are pairs for every database but SQLite, whose tables take no key once they are made.
var circled = map[string]Pair{
	"tables that reference each other": {
		Old: []string{
			"CREATE TABLE {schema}.a (id integer NOT NULL PRIMARY KEY, z_id integer)",
			"CREATE TABLE {schema}.m (id integer NOT NULL PRIMARY KEY, a_id integer, own_id integer, CONSTRAINT m_a FOREIGN KEY (a_id) REFERENCES {schema}.a (id), CONSTRAINT m_own FOREIGN KEY (own_id) REFERENCES {schema}.m (id))",
			"CREATE TABLE {schema}.z (id integer NOT NULL PRIMARY KEY, m_id integer, CONSTRAINT z_m FOREIGN KEY (m_id) REFERENCES {schema}.m (id))",
			"ALTER TABLE {schema}.a ADD CONSTRAINT a_z FOREIGN KEY (z_id) REFERENCES {schema}.z (id)",
		},
		New: []string{"CREATE TABLE {schema}.other (id integer NOT NULL PRIMARY KEY)"},
	},
	"tables dropped before those they reference": {
		Old: []string{
			"CREATE TABLE {schema}.a (id integer NOT NULL PRIMARY KEY)",
			"CREATE TABLE {schema}.b (id integer NOT NULL PRIMARY KEY, a_id integer, CONSTRAINT b_a FOREIGN KEY (a_id) REFERENCES {schema}.a (id))",
			"CREATE TABLE {schema}.c (id integer NOT NULL PRIMARY KEY, b_id integer, CONSTRAINT c_b FOREIGN KEY (b_id) REFERENCES {schema}.b (id))",
		},
		New: []string{"CREATE TABLE {schema}.other (id integer NOT NULL PRIMARY KEY)"},
	},
}

// MigrationSuite takes each pair's schema from old to new and back, then from new to old and back, by the files alone.
func MigrationSuite(t *testing.T, m Migrating) {
	t.Cleanup(func() { Try(t, m.DB, schemaIn(m.Drop, m.Schema)...) })
	pairs := maps.Clone(m.Pairs)
	if m.DB.Info().Engine != dbselectv1.Engine_ENGINE_SQLITE && m.Client == nil {
		maps.Copy(pairs, circled)
	}
	for name, p := range pairs {
		t.Run(name, func(t *testing.T) {
			becomes, was := m.place(t, p.New), m.place(t, p.Old)
			var hand []string
			files := map[string]string{}
			left, up, down := thereAndBack(t, m, becomes, was, p.Loses)
			hand = append(hand, left...)
			files["up"], files["down"] = up, down
			m.place(t, p.New)
			left, up, down = thereAndBack(t, m, was, becomes, p.Loses)
			for _, l := range left {
				hand = append(hand, "back "+l)
			}
			files["back up"], files["back down"] = up, down
			if !slices.Equal(slices.Sorted(slices.Values(hand)), slices.Sorted(slices.Values(p.ByHand))) {
				t.Errorf("by hand %q, want %q", hand, p.ByHand)
			}
			for _, says := range p.Says {
				file, text, _ := strings.Cut(says, ": ")
				if !strings.Contains(unwrapped.ReplaceAllString(files[file], " "), text) && !strings.Contains(files[file], text) {
					t.Errorf("the file %s does not say %q:\n%s", file, text, files[file])
				}
			}
		})
	}
}

// MigrateCompared takes the target of a compare to its source's structure, in a schema of another name, and back.
func MigrateCompared(t *testing.T, c Comparing, driver engine.OfflineDriver, alike func(string) string) {
	drop := func() {
		Try(t, c.Source, schemaIn(c.Drop, c.SourceSchema)...)
		Try(t, c.Target, schemaIn(c.Drop, c.TargetSchema)...)
	}
	drop()
	t.Cleanup(drop)
	ExecCommitted(t, c.Source, schemaIn(append(slices.Clone(c.Setup), c.SourceOnly...), c.SourceSchema)...)
	ExecCommitted(t, c.Target, schemaIn(append(slices.Clone(c.Setup), c.TargetOnly...), c.TargetSchema)...)
	_, source := TakeSnapshot(t, c.Source, c.SourceSchema)
	_, target := TakeSnapshot(t, c.Target, c.TargetSchema)
	thereAndBack(t, Migrating{DB: c.Target, Driver: driver, Schema: c.TargetSchema, Alike: alike}, source, target, nil)
}
