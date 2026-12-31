package schemadoc_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/schemadoc"
)

// fake is a database of one schema's relations, given whole.
type fake struct {
	engine.DB
	schemas   []*dbselectv1.Schema
	relations map[string]*dbselectv1.RelationDetails
}

var errRefused = errors.New("permission denied for user secret_login")

func (f fake) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) { return f.schemas, nil }

func (f fake) Relation(_ context.Context, _, name string) (*dbselectv1.RelationDetails, error) {
	if r := f.relations[name]; r != nil {
		return r, nil
	}
	return nil, errRefused
}

func (f fake) SchemaDiagram(_ context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	var columns []engine.DiagramColumn
	var keys []engine.DiagramKey
	for _, s := range f.schemas {
		for _, listed := range s.GetRelations() {
			r := f.relations[listed.GetName()]
			if r == nil || s.GetName() != schema || r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE {
				continue
			}
			for _, c := range r.GetColumns() {
				columns = append(columns, engine.DiagramColumn{Table: r.GetName(), Name: c.GetName(), Type: c.GetDataType(), PrimaryKey: c.GetPrimaryKey()})
			}
			for _, c := range r.GetConstraints() {
				if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
					keys = append(keys, engine.DiagramKey{Name: c.GetName(), Table: r.GetName(), Columns: c.GetColumns(), RefSchema: c.GetReferencedSchema(), RefTable: c.GetReferencedTable(), Referenced: c.GetReferencedColumns()})
				}
			}
		}
	}
	return engine.BuildDiagram(schema, columns, keys), nil
}

func (fake) DocumentsSchemas() {}
func (fake) AltersComments()   {}

func (fake) Info() engine.Info {
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_POSTGRESQL, Host: "secret-host", Username: "secret_login", Database: "secret_database"}
}

func (fake) Describe(err error) *dbselectv1.QueryError {
	if errors.Is(err, errRefused) {
		return dbselectv1.QueryError_builder{Message: new(errRefused.Error())}.Build()
	}
	return nil
}

// hostile are names and texts that a page or Markdown could take for something else.
var hostile = []string{
	"</script><script>alert(1)</script>",
	`"><img src=x onerror=alert(1)>`,
	"a|b",
	`back\slash\|pipe`,
	"`tick` and ``two``",
	"line\nbreak",
	"[link](javascript:alert(1))",
	"<!-- open",
	"{{.Title}} ${x} $$y$$",
	"# heading",
	"- item",
	"1. first",
	"*bold* _under_ ~~gone~~ &amp; &lt;",
	"```\nfence\n```",
	"'single' \"double\"",
	" padded ",
	"日本語 — naïve",
}

func hostileDatabase() fake {
	f := fake{relations: map[string]*dbselectv1.RelationDetails{}}
	schema := dbselectv1.Schema_builder{Name: new("shop")}.Build()
	list := func(name string, kind dbselectv1.RelationKind) {
		schema.SetRelations(append(schema.GetRelations(), dbselectv1.Relation_builder{Name: new(name), Kind: kind.Enum()}.Build()))
	}
	table := func(name, comment, references string) {
		id := dbselectv1.ColumnDetails_builder{Name: new("id"), DataType: new("integer"), PrimaryKey: new(true), Identity: new("always")}.Build()
		said := dbselectv1.ColumnDetails_builder{Name: new(name), DataType: new(name), DefaultValue: new(comment), Comment: new(comment), Nullable: new(true), EnumLabels: []string{name, ""}}.Build()
		r := dbselectv1.RelationDetails_builder{
			Schema: new("shop"), Name: new(name), Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), Comment: new(comment), Owner: new("secret_login"),
			EstimatedRows: new(float64(1234567)), SizeBytes: new(uint64(7654321)),
			Columns: []*dbselectv1.ColumnDetails{id, said},
			Constraints: []*dbselectv1.Constraint{
				dbselectv1.Constraint_builder{Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: new(comment), Columns: []string{name}}.Build(),
				dbselectv1.Constraint_builder{Name: new(name), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(), Columns: []string{name}, ReferencedSchema: new("shop"), ReferencedTable: new(references), ReferencedColumns: []string{"id"}, OnDelete: new("CASCADE")}.Build(),
			},
			Indexes:  []*dbselectv1.Index{dbselectv1.Index_builder{Name: new(name), Columns: []string{name}, Definition: new("CREATE INDEX " + comment)}.Build()},
			Triggers: []*dbselectv1.Trigger{dbselectv1.Trigger_builder{Name: new(name), Definition: new(comment), Enabled: new(true)}.Build()},
		}.Build()
		f.relations[name] = r
		list(name, dbselectv1.RelationKind_RELATION_KIND_TABLE)
	}
	for i, name := range hostile {
		table(name, hostile[(i+1)%len(hostile)], hostile[(i+2)%len(hostile)])
	}
	table("Orders", "the upper", "orders")
	table("orders", "the lower", "Orders")
	table("ORDERS", "the upper case", "orders")
	f.relations["seen"] = dbselectv1.RelationDetails_builder{Schema: new("shop"), Name: new("seen"), Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), ViewQuery: new("SELECT '</pre></script>```'")}.Build()
	list("seen", dbselectv1.RelationKind_RELATION_KIND_VIEW)
	schema.SetEnumTypes([]*dbselectv1.EnumType{dbselectv1.EnumType_builder{Name: new("mood"), Labels: hostile}.Build()})
	schema.SetRoutines([]*dbselectv1.Routine{dbselectv1.Routine_builder{Name: new(hostile[0]), Arguments: new("a|b"), Kind: dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION.Enum(), Comment: new(hostile[4])}.Build()})
	f.schemas = []*dbselectv1.Schema{schema}
	return f
}

func TestTextStaysText(t *testing.T) {
	page, markdown := enginetest.Document(t, hostileDatabase(), "shop")
	for _, secret := range []string{"secret", "1234567", "1,234,567", "7654321"} {
		if strings.Contains(page, secret) || strings.Contains(markdown, secret) {
			t.Errorf("the document says %s", secret)
		}
	}
	if got := regexp.MustCompile(`<a id="(t\.shop\.orders[^"]*)">`).FindAllStringSubmatch(markdown, -1); len(got) != 3 || got[0][1] == got[1][1] || got[0][1] == got[2][1] || got[1][1] == got[2][1] {
		t.Errorf("orders, Orders, and ORDERS have the places %q", got)
	}
	// Outside a fence the Markdown's only markup is its own, and each row of a table has its head's cells.
	fence, cells := "", 0
	for _, line := range strings.Split(markdown, "\n") {
		if mark := regexp.MustCompile("^`{3,}").FindString(line); mark != "" && (fence == "" || line == fence) {
			if fence == "" {
				fence = mark
			} else {
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		bare := regexp.MustCompile("(`+)[^`].*?[^`]?(`+)").ReplaceAllString(line, "")
		bare = regexp.MustCompile(`<br>|<a id="[^"<>]+"></a>`).ReplaceAllString(bare, "")
		if strings.ContainsAny(bare, "<>") {
			t.Errorf("a line holds markup of someone else's: %s", line)
		}
		if !strings.HasPrefix(line, "| ") {
			cells = 0
			continue
		}
		n := strings.Count(strings.ReplaceAll(line, `\|`, ""), "|")
		if cells == 0 {
			cells = n
		}
		if n != cells {
			t.Errorf("a row has %d cells and its head %d: %s", n-1, cells-1, line)
		}
	}
	if fence != "" {
		t.Error("a fence is left open")
	}
}

func TestLeftOut(t *testing.T) {
	f := hostileDatabase()
	f.schemas[0].SetRelations(append(f.schemas[0].GetRelations(), dbselectv1.Relation_builder{Name: new("payroll")}.Build()))
	doc, err := schemadoc.Read(t.Context(), f, "PostgreSQL", part("shop"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	if doc.Refused != 1 || len(doc.LeftOut) == 0 || !slices.Equal(doc.LeftOut[0].Names, []string{"shop.payroll"}) {
		t.Errorf("%d refused, left out %v", doc.Refused, doc.LeftOut)
	}
}

func TestParts(t *testing.T) {
	tests := map[string]struct {
		parts []*dbselectv1.SchemaDocumentPart
		want  error
	}{
		"none":              {want: schemadoc.ErrPart},
		"a schema twice":    {parts: append(part("shop"), part("shop")...), want: schemadoc.ErrPart},
		"an unknown schema": {parts: part("elsewhere"), want: engine.ErrSchemaNotFound},
		"an unknown table":  {parts: part("shop", "orders", "nowhere"), want: schemadoc.ErrPart},
		"some tables":       {parts: part("shop", "orders", "seen")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			doc, err := schemadoc.Read(t.Context(), hostileDatabase(), "PostgreSQL", tt.parts, quiet)
			if !errors.Is(err, tt.want) {
				t.Fatalf("err = %v, want %v", err, tt.want)
			}
			if err == nil && (len(doc.Schemas[0].Tables) != 1 || len(doc.Schemas[0].Views) != 1 || len(doc.Schemas[0].Enums) != 0) {
				t.Errorf("the document holds %s", doc.Summary())
			}
		})
	}
}

func part(schema string, relations ...string) []*dbselectv1.SchemaDocumentPart {
	return []*dbselectv1.SchemaDocumentPart{dbselectv1.SchemaDocumentPart_builder{Schema: new(schema), Relations: relations}.Build()}
}

func quiet(int, int) error { return nil }

// TestLarge documents as many tables as its variable says, and prints what it took: 2000 take about eight seconds.
func TestLarge(t *testing.T) {
	tables, err := strconv.Atoi(os.Getenv("DBSELECT_TEST_DOCUMENT_TABLES"))
	if err != nil {
		t.Skip("set DBSELECT_TEST_DOCUMENT_TABLES to a number of tables to run")
	}
	file := filepath.Join(t.TempDir(), "large.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Driver{}.Open(t.Context(), engine.Params{File: file, PoolSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	statements := []string{"BEGIN"}
	for i := range tables {
		statements = append(statements,
			fmt.Sprintf("CREATE TABLE table_%d (id INTEGER PRIMARY KEY, parent_id INTEGER REFERENCES table_%d (id) ON DELETE CASCADE, name TEXT NOT NULL DEFAULT 'n', note TEXT, price NUMERIC CHECK (price >= 0), made TEXT, changed TEXT, state TEXT)", i, i/3),
			fmt.Sprintf("CREATE INDEX table_%d_name ON table_%d (name)", i, i))
	}
	enginetest.Exec(t, db, append(statements, "COMMIT")...)
	start := time.Now()
	doc, err := schemadoc.Read(t.Context(), db.(schemadoc.Database), "SQLite", part("main"), quiet)
	if err != nil {
		t.Fatal(err)
	}
	read := time.Since(start)
	for name, write := range map[string]func(*bytes.Buffer) error{
		"HTML":     func(b *bytes.Buffer) error { return doc.HTML(b) },
		"Markdown": func(b *bytes.Buffer) error { return doc.Markdown(b) },
	} {
		var b bytes.Buffer
		start := time.Now()
		if err := write(&b); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s: read in %v, written in %v, %d bytes", name, read.Round(time.Millisecond), time.Since(start).Round(time.Millisecond), b.Len())
		if n := strings.Count(b.String(), fmt.Sprintf("table_%d", tables-1)); n == 0 {
			t.Errorf("the %s does not hold the last table", name)
		}
	}
}
