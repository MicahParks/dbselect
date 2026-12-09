package enginetest

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Bytes is a database for the suite of a table keyed by bytes, which makes its own tables in Schema.
type Bytes struct {
	DB     engine.DB
	Schema string
	// Fold names a table or a column its unquoted name makes: Oracle's and Firebird's upper case. Nil keeps the
	// name as written.
	Fold func(string) string
	// Drop drops uuid_kids, then uuids, where they are.
	Drop []string
	// Setup makes uuids, keyed by id, 16 bytes the database makes, with label, text; photo, bytes of up to 8; and
	// big, bytes of any length; its rows labelled a, b, and c; and uuid_kids, keyed by id, a number, two of whose
	// rows reference c by uuid_id.
	Setup []string
	// Literal is the engine's literal of the bytes of hex.
	Literal func(hex string) string
}

// BytesKeys edits, deletes, inserts, and imports rows keyed by bytes, each bound as the text a browse shows, \x
// and its hex; finds them by a contains filter on that text; and deletes one in cascade with the rows that
// reference it.
func BytesKeys(t *testing.T, b Bytes) {
	ctx := t.Context()
	name := func(s string) string {
		if b.Fold == nil {
			return s
		}
		return b.Fold(s)
	}
	uuids := name("uuids")
	Try(t, b.DB, b.Drop...)
	ExecCommitted(t, b.DB, b.Setup...)
	editor, ok := b.DB.(engine.Editor)
	if !ok {
		t.Fatal("the engine does not edit rows")
	}
	cell := func(text string) *dbselectv1.Cell { return dbselectv1.Cell_builder{Text: proto.String(text)}.Build() }
	key := func(text string) *dbselectv1.RowKey {
		return dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
	}
	change := func(column, text string) *dbselectv1.CellChange {
		return dbselectv1.CellChange_builder{Column: proto.String(name(column)), Value: cell(text)}.Build()
	}
	commit := func(c engine.Changes) error {
		stmts, err := editor.Plan(ctx, b.Schema, uuids, c)
		if err != nil {
			return err
		}
		return editor.Apply(ctx, stmts)
	}
	count := func(table, where string) uint64 {
		t.Helper()
		n, err := b.DB.Count(ctx, b.Schema, name(table), nil, where)
		if err != nil {
			t.Fatalf("%s: %v", where, err)
		}
		return n
	}
	labels := func(filters ...*dbselectv1.ColumnFilter) []string {
		t.Helper()
		result, _, err := b.DB.Rows(ctx, engine.RowsParams{Schema: b.Schema, Name: uuids, Limit: 10, Filters: filters})
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, row := range result.GetRows() {
			out = append(out, row.GetCells()[1].GetText())
		}
		slices.Sort(out)
		return out
	}

	result, _, err := b.DB.Rows(ctx, engine.RowsParams{Schema: b.Schema, Name: uuids, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]string{}
	for _, row := range result.GetRows() {
		shown[row.GetCells()[1].GetText()] = row.GetCells()[0].GetText()
	}
	if len(shown["a"]) != 34 || !strings.HasPrefix(shown["a"], `\x`) {
		t.Fatalf("a's key is shown as %q", shown["a"])
	}

	const added, moved = `\x00112233445566778899aabbccddeeff`, "ffeeddccbbaa99887766554433221100"
	err = commit(engine.Changes{
		Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(shown["a"]), Changes: []*dbselectv1.CellChange{
			change("label", "a-edited"), change("photo", `\xcafe`), change("big", `\xdeadbeef`),
		}}.Build()},
		Deletes: []*dbselectv1.RowKey{key(shown["b"])},
		Inserts: []*dbselectv1.NewRow{dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("id", added), change("label", "d")}}.Build()},
	})
	if err != nil {
		t.Fatal(err)
	}
	contains := func(column, text string) *dbselectv1.ColumnFilter {
		return dbselectv1.ColumnFilter_builder{Column: proto.String(name(column)), Contains: proto.String(text)}.Build()
	}
	// Oracle compares no BLOB, so big is found by its hex.
	if count("uuids", "label = 'a-edited' AND photo = "+b.Literal("cafe")) != 1 || !slices.Equal(labels(contains("big", `\xdeadbeef`)), []string{"a-edited"}) ||
		count("uuids", "label = 'b'") != 0 || count("uuids", "id = "+b.Literal(added[2:])+" AND label = 'd'") != 1 {
		t.Error("the commit did not land")
	}
	// A key's new value, and another column's, their hex without the \x.
	d := "id = " + b.Literal(moved) + " AND photo = " + b.Literal("0d0d") + " AND label = 'd'"
	err = commit(engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(added), Changes: []*dbselectv1.CellChange{change("id", moved), change("photo", "0d0d")}}.Build()}})
	if err != nil || count("uuids", d) != 1 {
		t.Errorf("a key changed: %v", err)
	}
	// Text that is not hex is refused, not kept as its bytes or as NULL.
	for _, text := range []string{"hello", `\xcafe!`, "abc", `\\x0d`} {
		err = commit(engine.Changes{Updates: []*dbselectv1.RowUpdate{dbselectv1.RowUpdate_builder{Key: key(`\x` + moved), Changes: []*dbselectv1.CellChange{change("photo", text)}}.Build()}})
		if err == nil || count("uuids", d) != 1 {
			t.Errorf("%q, which is not hex: %v", text, err)
		}
	}

	importer, ok := b.DB.(engine.Importer)
	if !ok {
		t.Fatal("the engine does not import")
	}
	imp, err := importer.BeginImport(ctx, b.Schema, uuids, []string{name("id"), name("label"), name("photo")})
	if err != nil {
		t.Fatal(err)
	}
	err = imp.Insert(ctx, []*dbselectv1.Row{
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(`\x01112233445566778899aabbccddeeff`), cell("e"), cell(`\x0102`)}}.Build(),
		dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("02112233445566778899aabbccddeeff"), cell("f"), cell("0a0b")}}.Build(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := imp.Commit(ctx); err != nil || count("uuids", "id = "+b.Literal("01112233445566778899aabbccddeeff")+" AND photo = "+b.Literal("0102")) != 1 ||
		count("uuids", "id = "+b.Literal("02112233445566778899aabbccddeeff")+" AND photo = "+b.Literal("0a0b")) != 1 {
		t.Errorf("an import: %v", err)
	}

	// A contains filter matches the hex a browse shows, with its \x or without, in either case.
	// A piece of c's hex that a's lacks: Oracle's SYS_GUID() makes keys alike but for a few digits.
	c := strings.TrimPrefix(shown["c"], `\x`)
	piece := c
	for i := 0; i+8 <= len(c); i++ {
		if !strings.Contains(shown["a"], c[i:i+8]) {
			piece = c[i : i+8]
			break
		}
	}
	for text, want := range map[string][]string{
		piece:                     {"c"},
		strings.ToUpper(piece):    {"c"},
		shown["c"]:                {"c"},
		`\X` + strings.ToUpper(c): {"c"},
		`\x`:                      {"a-edited", "c", "d", "e", "f"},
		"ffeeddcc":                {"d"},
		"99AABBCC":                {"e", "f"},
		"zz":                      nil,
	} {
		if got := labels(contains("id", text)); !slices.Equal(got, want) {
			t.Errorf("id contains %q: %v, want %v", text, got, want)
		}
	}
	if got := labels(contains("photo", "afe")); !slices.Equal(got, []string{"a-edited"}) {
		t.Errorf("photo contains afe: %v", got)
	}
	if got := labels(contains("label", "EDIT")); !slices.Equal(got, []string{"a-edited"}) {
		t.Errorf("label contains EDIT: %v", got)
	}

	deleter, ok := b.DB.(engine.CascadeDeleter)
	if !ok {
		t.Fatal("the engine does not delete in cascade")
	}
	seed := []*dbselectv1.RowKey{key(shown["c"])}
	got, err := deleter.PreviewDelete(ctx, b.Schema, uuids, seed)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]uint64{}
	for _, d := range got {
		rows[d.GetName()] = d.GetRowCount()
	}
	if want := map[string]uint64{uuids: 1, name("uuid_kids"): 2}; !maps.Equal(rows, want) {
		t.Errorf("reached %v, want %v", rows, want)
	}
	total, _, _, err := deleter.ApplyCascade(ctx, b.Schema, uuids, engine.Changes{Deletes: seed})
	if err != nil || total != 3 || count("uuids", "label = 'c'") != 0 || count("uuid_kids", "") != 0 || count("uuids", "") != 4 {
		t.Errorf("deleted %d rows: %v", total, err)
	}
}
