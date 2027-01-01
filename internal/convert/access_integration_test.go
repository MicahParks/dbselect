package convert_test

import (
	"bytes"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/access"
)

// accessDatabase is an Access file as a conversion reads it.
type accessDatabase struct{ convert.Source }

func (a accessDatabase) source() convert.Source { return a.Source }

func openAccess(t *testing.T, path, password string) accessDatabase {
	t.Helper()
	db, err := (access.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_ACCESS, File: path, Password: password})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	source, err := db.(engine.AccessFile).ConvertSource(t.Context(), "main")
	if err != nil {
		t.Fatal(err)
	}
	return accessDatabase{convert.Source{DB: source, Schema: "main"}}
}

func (a accessDatabase) tables(t *testing.T) []*dbselectv1.Relation {
	t.Helper()
	schemas, err := a.DB.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(schemas[0].GetRelations(), func(r *dbselectv1.Relation) bool {
		return r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_TABLE
	})
}

func targets(t *testing.T, name string, run func(t *testing.T, target place)) {
	for _, to := range servers {
		if !to.set() || to.older {
			continue
		}
		t.Run(to.name, func(t *testing.T) {
			t.Parallel()
			turn(t, to)
			run(t, to.place(t, name+"_"+to.name))
		})
	}
}

// TestAccess converts a file of each version to every engine, and proves each table.
func TestAccess(t *testing.T) {
	t.Parallel()
	for name, version := range map[string]accessfile.Version{"97": accessfile.Access97, "2000": accessfile.Access2000, "2007": accessfile.Access2007, "2019": accessfile.Access2019} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "shop.accdb")
			if err := accesstest.Write(path, accesstest.Shop(version)); err != nil {
				t.Fatal(err)
			}
			targets(t, "access"+name, func(t *testing.T, target place) {
				source := openAccess(t, path, "")
				plan := converted(t, source, target)
				if version >= accessfile.Access2007 {
					attached(t, target, plan)
				}
			})
		})
	}
}

// attached holds the files of the product with two to those that were attached.
func attached(t *testing.T, target place, plan *convert.Plan) {
	t.Helper()
	made := plan.Tables[slices.IndexFunc(plan.Tables, func(t *convert.Table) bool { return t.Source == "Products_Files" })]
	called := map[string]string{}
	for _, c := range made.Columns {
		called[c.Target] = c.Source
	}
	table, err := target.db.DataTable(t.Context(), target.schema, made.Target)
	if err != nil {
		t.Fatal(err)
	}
	r, err := target.db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	d := target.db.DataDialect()
	var columns []engine.DataColumn
	var selected []string
	for _, c := range table.Columns {
		if called[c.Name] != "FileName" && called[c.Name] != "FileData" {
			continue
		}
		expr := d.Quote(c.Name)
		if c.Read != nil {
			expr = c.Read(expr)
		}
		columns, selected = append(columns, c), append(selected, expr)
	}
	want := map[string][]byte{"fern.png": accesstest.Photo, "care.txt": accesstest.Note, "empty.txt": {}}
	err = r.ReadData(t.Context(), engine.DataStatement{SQL: "SELECT " + strings.Join(selected, ", ") + " FROM " + d.Quote(target.schema, made.Target)}, columns, func(row [][]byte) error {
		data, name := row[0], string(row[1])
		if called[columns[0].Name] == "FileName" {
			data, name = row[1], string(row[0])
		}
		if !bytes.Equal(data, want[name]) {
			t.Errorf("%s is %d bytes, not the %d attached: %.40s", name, len(data), len(want[name]), hex.EncodeToString(data))
		}
		delete(want, name)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(want) > 0 {
		t.Errorf("%d files are not there", len(want))
	}
}

// TestAccessSamples converts each Access file of a folder to every engine. Its samples/passwords.txt has the name of each
// that has a password, a tab, and the password.
func TestAccessSamples(t *testing.T) {
	root := os.Getenv("DBSELECT_ACCESS_SAMPLES")
	if root == "" {
		t.Skip("DBSELECT_ACCESS_SAMPLES names no folder of Access files")
	}
	var paths []string
	err := filepath.WalkDir(filepath.Join(root, "samples"), func(path string, d os.DirEntry, err error) error {
		if ext := strings.ToLower(filepath.Ext(path)); err == nil && !d.IsDir() && (ext == ".mdb" || ext == ".accdb") {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	passwords := map[string]string{}
	if list, err := os.ReadFile(filepath.Join(root, "samples", "passwords.txt")); err == nil {
		for line := range strings.Lines(string(list)) {
			name, password, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "\t")
			passwords[name] = password
		}
	}
	for _, to := range servers {
		if !to.set() || to.older {
			continue
		}
		t.Run(to.name, func(t *testing.T) {
			t.Parallel()
			for _, path := range paths {
				name := strings.NewReplacer("/", "_", ".", "_", "-", "_").Replace(strings.TrimPrefix(path, filepath.Join(root, "samples")+"/"))
				t.Run(name, func(t *testing.T) {
					source := openAccess(t, path, passwords[filepath.Base(path)])
					if len(source.tables(t)) == 0 {
						t.Skip("it has no table")
					}
					converted(t, source, to.place(t, "access_sample"))
				})
			}
		})
	}
}

// TestAccessWide converts tables of many columns of text, and of a day Oracle's calendar leaves out.
func TestAccessWide(t *testing.T) {
	t.Parallel()
	table := func(name string, columns int) accesstest.Table {
		out := accesstest.Table{Name: name, Columns: []accesstest.Column{{Name: "ID", Type: accessfile.Long}, {Name: "Day", Type: accessfile.DateTime}}, Indexes: []accessfile.Index{
			{Name: "PrimaryKey", Primary: true, Unique: true, Required: true, Columns: []accessfile.IndexColumn{{}}},
			{Name: "ID", Columns: []accessfile.IndexColumn{{}}},
		}, Rows: [][]any{{1, "1582-10-14"}, {2, "1582-10-15"}}}
		for i := range columns {
			out.Columns = append(out.Columns, accesstest.Column{Name: "Answer" + strconv.Itoa(i), Type: accessfile.ShortText, Size: 50})
			out.Rows[0], out.Rows[1] = append(out.Rows[0], "café "+strconv.Itoa(i)), append(out.Rows[1], nil)
		}
		return out
	}
	open := func(t *testing.T, tables ...accesstest.Table) accessDatabase {
		path := filepath.Join(t.TempDir(), "wide.accdb")
		if err := accesstest.Write(path, accesstest.DB{Version: accessfile.Access2007, Tables: tables}); err != nil {
			t.Fatal(err)
		}
		return openAccess(t, path, "")
	}
	targets(t, "wide", func(t *testing.T, target place) {
		if target.engine != dbselectv1.Engine_ENGINE_MYSQL {
			converted(t, open(t, table("Survey", 120), table("Census", 253)), target)
			return
		}
		converted(t, open(t, table("Survey", 120)), target)
		plan, err := convert.NewPlan(t.Context(), open(t, table("Census", 253)).Source, target.side(), convert.Spec{})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(plan.Tables[0].Problems, func(why string) bool { return strings.Contains(why, "8,126 bytes") }) {
			t.Errorf("a table MySQL does not make is planned with %v", plan.Tables[0].Problems)
		}
	})
}
