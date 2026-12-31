package enginetest

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/snapshot"
)

// TakeSnapshot is a schema's snapshot, written twice to the same bytes and read back.
func TakeSnapshot(t *testing.T, db engine.DB, schema string) ([]byte, *snapshot.File) {
	t.Helper()
	taken := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	write := func() []byte {
		file, err := engine.TakeSnapshot(t.Context(), db.(engine.Snapshotter), schema, taken, "test")
		if err != nil {
			t.Fatal(err)
		}
		text, err := snapshot.Encode(file)
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	text := write()
	if again := write(); !bytes.Equal(text, again) {
		t.Fatalf("written again:\n%s\nfirst:\n%s", again, text)
	}
	file, err := snapshot.Decode(text)
	if err != nil {
		t.Fatalf("%v in:\n%s", err, text)
	}
	if again, err := snapshot.Encode(file); err != nil || !bytes.Equal(text, again) {
		t.Fatalf("read and written, %v:\n%s\nfirst:\n%s", err, again, text)
	}
	if info := db.Info(); info.Username != "" && info.Username != schema && bytes.Contains(text, []byte("DEFINER=")) {
		t.Errorf("the file names a login:\n%s", text)
	}
	for _, g := range file.Unread {
		t.Errorf("not read: %s %s %s", g.Kind, g.Name, g.Part)
	}
	return text, file
}

// fromSnapshot are the differences between a file and a schema of db, as a compare from the file makes them.
func fromSnapshot(t *testing.T, db engine.DB, source *snapshot.File, schema string) []*dbselectv1.SchemaDifference {
	t.Helper()
	_, target, err := engine.ReadCompared(t.Context(), db, schema)
	if err != nil {
		t.Fatal(err)
	}
	s := db.(engine.Snapshotter)
	differences, absent, _ := engine.CompareSnapshot(source, target, s.Comparison(), s.SnapshotWords(), engine.WordsOf(db))
	for _, a := range absent {
		t.Errorf("not in the file: %s", a.GetName())
	}
	return differences
}

// inOrder is a difference whose new table's keys and checks are in one order: a file's is its own.
func inOrder(d *dbselectv1.SchemaDifference) *dbselectv1.SchemaDifference {
	d = proto.CloneOf(d)
	slices.SortFunc(d.GetChange().GetCreateTable().GetThen(), func(a, b *dbselectv1.TableChange) int {
		return cmp.Compare(prototext.Format(a), prototext.Format(b))
	})
	return d
}

// Snapshots saves both schemas of a compare. Neither differs from its own file, and the source's file in place of
// the source makes the differences live makes, their changes too.
func Snapshots(t *testing.T, c Comparing, live []*dbselectv1.SchemaDifference) {
	_, source := TakeSnapshot(t, c.Source, c.SourceSchema)
	_, target := TakeSnapshot(t, c.Target, c.TargetSchema)
	for _, d := range fromSnapshot(t, c.Source, source, c.SourceSchema) {
		t.Errorf("the source and its own file: %s: %s | %s", d.GetId(), d.GetSourceText(), d.GetTargetText())
	}
	for _, d := range fromSnapshot(t, c.Target, target, c.TargetSchema) {
		t.Errorf("the target and its own file: %s: %s | %s", d.GetId(), d.GetSourceText(), d.GetTargetText())
	}
	got := fromSnapshot(t, c.Target, source, c.TargetSchema)
	if len(got) != len(live) {
		t.Fatalf("%d differences from a file, live %d", len(got), len(live))
	}
	for i := range got {
		if a, b := inOrder(got[i]), inOrder(live[i]); !proto.Equal(a, b) {
			t.Errorf("from a file:\n%v\nlive:\n%v", a, b)
		}
	}
}

// KeptSnapshot makes the schema that the format's kept file of this engine was taken of, and compares the two: where
// a release of the app reads the catalog in other words, each file saved before it would show differences that are
// not there. On another major version than the file's the server's own words may differ, so there each is only
// logged. A format with no file of the engine is given one, to be kept: run the newest version alone for it.
func KeptSnapshot(t *testing.T, db engine.DB, schema string, drop []string) {
	name := engine.Name(db.Info().Engine)
	statements, err := os.ReadFile("../../snapshot/testdata/format-1/" + name + ".sql")
	if err != nil {
		t.Fatal(err)
	}
	Try(t, db, schemaIn(drop, schema)...)
	t.Cleanup(func() { Try(t, db, schemaIn(drop, schema)...) })
	Exec(t, db, schemaIn(strings.Split(strings.TrimSpace(string(statements)), "\n\n"), schema)...)
	text, _ := TakeSnapshot(t, db, schema)
	path := fmt.Sprintf("../../snapshot/testdata/format-%d/%s%s", snapshot.Format, name, snapshot.Extension)
	kept, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(path, text, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Fatalf("%s was not there, and is written: read it, and keep it", path)
	}
	if err != nil {
		t.Fatal(err)
	}
	file, err := snapshot.Decode(kept)
	if err != nil {
		t.Fatal(err)
	}
	numbers := max(db.(engine.Snapshotter).SnapshotWords().Major, 1)
	said := t.Errorf
	if engine.VersionNumbers(file.ServerVersion, numbers) != engine.VersionNumbers(db.Info().ServerVersion, numbers) {
		said = t.Logf
	}
	for _, d := range fromSnapshot(t, db, file, schema) {
		said("%s: %s | %s", d.GetId(), d.GetSourceText(), d.GetTargetText())
	}
}
