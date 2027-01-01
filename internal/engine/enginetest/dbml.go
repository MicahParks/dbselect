package enginetest

import (
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
	"github.com/MicahParks/dbselect/internal/engine"
)

// dbmlDB is a database whose schemas are compared.
type dbmlDB interface {
	engine.DB
	engine.SchemaComparer
}

// writeDBML is a schema as DBML, written twice to the same text, and read as a file's.
func writeDBML(t *testing.T, db dbmlDB, schema string) (string, *dbml.File, *dbselectv1.DbmlReport) {
	t.Helper()
	listed, snapshot := listedSchema(t, db, schema)
	text, report, err := engine.DBMLText(snapshot, listed, nil, db.Comparison(), engine.WordsOf(db))
	if err != nil {
		t.Fatal(err)
	}
	listed, snapshot = listedSchema(t, db, schema)
	if again, _, err := engine.DBMLText(snapshot, listed, nil, db.Comparison(), engine.WordsOf(db)); err != nil || again != text {
		t.Fatalf("written again, %v:\n%s\nfirst:\n%s", err, again, text)
	}
	file, err := dbml.Parse(t.Context(), text)
	if err != nil {
		t.Fatalf("%v in:\n%s", err, text)
	}
	return text, file, report
}

func listedSchema(t *testing.T, db engine.DB, schema string) (*dbselectv1.Schema, *engine.SchemaSnapshot) {
	t.Helper()
	schemas, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(schemas, func(s *dbselectv1.Schema) bool { return s.GetName() == schema })
	if i < 0 {
		t.Fatalf("the catalog has no schema %s", schema)
	}
	snapshot, err := engine.ReadListed(t.Context(), db, schemas[i], func(_ string, err error) error { return err })
	if err != nil {
		t.Fatal(err)
	}
	return schemas[i], snapshot
}

func compareDBML(t *testing.T, db dbmlDB, schema string, file *dbml.File) ([]*dbselectv1.SchemaDifference, *dbselectv1.SchemaFileReport) {
	t.Helper()
	listed, snapshot := listedSchema(t, db, schema)
	_, comments := db.(engine.CommentAlterer)
	differences, report, err := engine.CompareDBML(t.Context(), file, "", engine.FileTarget{Schema: snapshot, Listed: listed, Comparison: db.Comparison(), Words: engine.WordsOf(db), Comments: comments})
	if err != nil {
		t.Fatal(err)
	}
	return differences, report
}

// DBMLRoundTrip writes a schema as DBML and compares the text with the schema it came from: nothing differs, and
// what DBML cannot hold is what leftOut lists, "2 views" a kind.
func DBMLRoundTrip(t *testing.T, db dbmlDB, schema string, leftOut []string) string {
	t.Helper()
	text, file, report := writeDBML(t, db, schema)
	var got []string
	for _, kind := range report.GetLeftOut() {
		got = append(got, kind.GetMany()+": "+strings.Join(slices.Sorted(slices.Values(kind.GetNames())), ", "))
	}
	slices.Sort(got)
	if !slices.Equal(got, slices.Sorted(slices.Values(leftOut))) {
		t.Errorf("left out %q\nwant %q", got, leftOut)
	}
	differences, read := compareDBML(t, db, schema, file)
	for _, d := range differences {
		t.Errorf("%s: %s | %s", d.GetId(), d.GetSourceText(), d.GetTargetText())
	}
	for _, a := range read.GetAbsent() {
		t.Errorf("not in the file: %s", a.GetName())
	}
	for _, c := range read.GetLeftOut() {
		t.Errorf("%s.%s, %s: %s", c.GetTable(), c.GetColumn(), c.GetText(), c.GetReason())
	}
	for _, n := range read.GetNotes() {
		t.Errorf("line %d: %s", n.GetLine(), n.GetText())
	}
	if t.Failed() {
		t.Log("\n" + text)
	}
	return text
}

// ApplyDBML applies what a file adds and changes in one ApplyDDL and compares again, expecting nothing left but
// what the app does not apply. It is the differences there were, each its id.
func ApplyDBML(t *testing.T, db dbmlDB, schema, text string) []string {
	t.Helper()
	file, err := dbml.Parse(t.Context(), text)
	if err != nil {
		t.Fatalf("%v in:\n%s", err, text)
	}
	differences, _ := compareDBML(t, db, schema, file)
	var ids, byHand []string
	var changes []*dbselectv1.SchemaChange
	for _, d := range differences {
		ids = append(ids, d.GetId())
		if d.GetAction() == dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP {
			t.Errorf("a file drops nothing, and this drops %s", d.GetId())
		}
		if d.HasChange() {
			changes = append(changes, d.GetChange())
		} else {
			byHand = append(byHand, d.GetId())
		}
	}
	if len(changes) == 0 {
		t.Fatalf("nothing to apply of:\n%s", text)
	}
	stmts, err := engine.PlanSchema(t.Context(), db, schema, changes)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := db.ApplyDDL(t.Context(), stmts); err != nil {
		t.Fatalf("%d of these applied:\n%s\n%v", applied, strings.Join(engine.Displays(stmts), "\n"), err)
	}
	after, _ := compareDBML(t, db, schema, file)
	var left []string
	for _, d := range after {
		left = append(left, d.GetId())
	}
	if !slices.Equal(left, byHand) {
		t.Fatalf("after these:\n%s\nleft %q, want %q", strings.Join(engine.Displays(stmts), "\n"), left, byHand)
	}
	return ids
}
