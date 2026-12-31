package files_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/files"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
)

// realServer is a server whose own tools dump the fixture, run in the container its port is published from.
type realServer struct {
	name, env string
	// release is PostgreSQL's major version.
	release int
	maria   bool
}

var realServers = []realServer{
	{name: "PostgreSQL 19", env: "DBSELECT_TEST_DATABASE_URL", release: 19},
	{name: "PostgreSQL 18", env: "DBSELECT_TEST_POSTGRES18_URL", release: 18},
	{name: "PostgreSQL 17", env: "DBSELECT_TEST_POSTGRES17_URL", release: 17},
	{name: "PostgreSQL 16", env: "DBSELECT_TEST_POSTGRES16_URL", release: 16},
	{name: "PostgreSQL 15", env: "DBSELECT_TEST_POSTGRES15_URL", release: 15},
	{name: "PostgreSQL 14", env: "DBSELECT_TEST_POSTGRES14_URL", release: 14},
	{name: "MySQL 8.4", env: "DBSELECT_TEST_MYSQL_URL"},
	{name: "MySQL 8.0", env: "DBSELECT_TEST_MYSQL80_URL"},
	{name: "MariaDB 11.8", env: "DBSELECT_TEST_MARIADB_URL", maria: true},
	{name: "MariaDB 11.4", env: "DBSELECT_TEST_MARIADB114_URL", maria: true},
	{name: "MariaDB 10.11", env: "DBSELECT_TEST_MARIADB1011_URL", maria: true},
	{name: "MariaDB 10.6", env: "DBSELECT_TEST_MARIADB106_URL", maria: true},
}

// dumped and second are the databases the suite makes, and drops.
const (
	dumped = "open_dumps"
	second = "open dumps; 2"
)

// realDump is one way to run a server's tool.
type realDump struct {
	name string
	args []string
	// env are the variables the tool runs with.
	env []string
	// from and to are the first and the last PostgreSQL that has it.
	from, to int
	// seekable has the tool write a file, where it can go back to note where each table is, not a pipe.
	seekable bool
	// folder has the tool write a folder.
	folder bool
	// packed reads the file again through gzip and zstd.
	packed bool
	// all is a dump by pg_dumpall.
	all bool
	// databases are those in it, the first alone where there are none, and tables the tables in it, on PostgreSQL with
	// their schemas, every one where there are none.
	databases, tables []string
	// noRows is a dump of the structure alone, and noTables one of the rows alone, whose columns have no types.
	noRows, noTables bool
	// unmarked is a dump whose tool was told to write no last line.
	unmarked bool
	// viaRoot is a dump whose partitions' rows are its partitioned table's.
	viaRoot bool
}

var postgresDumps = []realDump{
	{name: "copy.sql", packed: true},
	{name: "inserts.sql", args: []string{"--inserts"}, packed: true},
	{name: "column-inserts.sql", args: []string{"--column-inserts"}, packed: true},
	{name: "rows-per-insert.sql", args: []string{"--rows-per-insert=1000"}, packed: true},
	{name: "no-owner.sql", args: []string{"--no-owner", "--no-privileges", "--clean", "--if-exists", "--create"}},
	{name: "root.sql", args: []string{"--load-via-partition-root"}, viaRoot: true},
	{name: "data-only.sql", args: []string{"--data-only"}, noTables: true},
	{name: "schema-only.sql", args: []string{"--schema-only"}, noRows: true},
	{name: "own.sql.gz", args: []string{"--compress=gzip"}, from: 16, seekable: true},
	{name: "own.sql.zst", args: []string{"--compress=zstd"}, from: 16, seekable: true},
	{name: "own.sql.lz4", args: []string{"--compress=lz4"}, from: 16, seekable: true},
	{name: "custom.dump", args: []string{"-Fc"}, seekable: true},
	{name: "custom-none.dump", args: []string{"-Fc", "-Z0"}, seekable: true},
	{name: "custom-inserts.dump", args: []string{"-Fc", "--inserts"}, seekable: true},
	{name: "custom-schema.dump", args: []string{"-Fc", "--schema-only"}, seekable: true, noRows: true},
	{name: "custom-data.dump", args: []string{"-Fc", "--data-only"}, seekable: true, noTables: true},
	{name: "custom-pipe.dump", args: []string{"-Fc"}},
	{name: "custom-gzip.dump", args: []string{"-Fc", "--compress=gzip"}, from: 16, seekable: true},
	{name: "custom-lz4.dump", args: []string{"-Fc", "--compress=lz4"}, from: 16, seekable: true},
	{name: "custom-zstd.dump", args: []string{"-Fc", "--compress=zstd"}, from: 16, seekable: true},
	{name: "custom-lz4-pipe.dump", args: []string{"-Fc", "--compress=lz4"}, from: 16},
	{name: "custom-zstd-pipe.dump", args: []string{"-Fc", "--compress=zstd"}, from: 16},
	{name: "folder", args: []string{"-Fd"}, folder: true},
	{name: "folder-jobs", args: []string{"-Fd", "-j", "3", "-Z0"}, folder: true},
	{name: "folder-inserts", args: []string{"-Fd", "--inserts"}, folder: true},
	{name: "folder-root", args: []string{"-Fd", "--load-via-partition-root"}, folder: true},
	{name: "folder-schema", args: []string{"-Fd", "--schema-only"}, folder: true, noRows: true},
	{name: "folder-data", args: []string{"-Fd", "--data-only"}, folder: true, noTables: true},
	{name: "folder-gzip", args: []string{"-Fd", "--compress=gzip"}, from: 16, folder: true},
	{name: "folder-lz4", args: []string{"-Fd", "--compress=lz4"}, from: 16, folder: true},
	{name: "folder-zstd", args: []string{"-Fd", "--compress=zstd"}, from: 16, folder: true},
	{name: "folder-latin1", args: []string{"-Fd", "-E", "LATIN1", "-t", "public.accents"}, databases: []string{second}, tables: []string{"accents"}, folder: true},
	{name: "tar.tar", args: []string{"-Ft"}, seekable: true},
	{name: "tar-pipe.tar", args: []string{"-Ft"}},
	{name: "tar-inserts.tar", args: []string{"-Ft", "--inserts"}, seekable: true},
	{name: "tar-schema.tar", args: []string{"-Ft", "--schema-only"}, seekable: true, noRows: true},
	{name: "selected.sql", args: []string{"-t", "app.customers", "-t", "app.orders", "-t", "app.many"}, tables: []string{"app.customers", "app.orders", "app.many"}},
	{name: "latin1.sql", args: []string{"-E", "LATIN1", "-t", "public.accents"}, databases: []string{second}, tables: []string{"accents"}},
	{name: "latin1-custom.dump", args: []string{"-Fc", "-E", "LATIN1", "-t", "public.accents"}, databases: []string{second}, tables: []string{"accents"}, seekable: true},
	{name: "sjis.sql", args: []string{"-E", "SJIS", "-t", "public.kanji"}, databases: []string{second}, tables: []string{"kanji"}},
	{name: "sjis-inserts.sql", args: []string{"-E", "SJIS", "--inserts", "-t", "public.kanji"}, databases: []string{second}, tables: []string{"kanji"}},
	{name: "quoted.sql", args: []string{"--column-inserts", "--on-conflict-do-nothing", "--rows-per-insert=50", "--quote-all-identifiers", "--disable-dollar-quoting", "--no-comments"}},
	{name: "escaped.sql", env: []string{"PGOPTIONS=-c bytea_output=escape"}},
	{name: "escaped-inserts.sql", args: []string{"--inserts"}, env: []string{"PGOPTIONS=-c bytea_output=escape"}},
	{name: "backslashes.sql", env: []string{"PGOPTIONS=-c standard_conforming_strings=off"}, to: 18},
	{name: "backslashes-inserts.sql", args: []string{"--inserts"}, env: []string{"PGOPTIONS=-c standard_conforming_strings=off -c bytea_output=escape"}, to: 18},
	{name: "backslashes-custom.dump", args: []string{"-Fc", "--inserts"}, env: []string{"PGOPTIONS=-c standard_conforming_strings=off"}, seekable: true, to: 18},
	{name: "all.sql", all: true, packed: true, databases: []string{dumped, second}},
}

var mysqlDumps = []realDump{
	{name: "default.sql", args: []string{dumped}, packed: true},
	{name: "hex-blob.sql", args: []string{"--hex-blob", dumped}, packed: true},
	{name: "one-row.sql", args: []string{"--skip-extended-insert", dumped}, packed: true},
	{name: "complete-insert.sql", args: []string{"--complete-insert", dumped}, packed: true},
	{name: "databases.sql", args: []string{"--databases", dumped, second}, packed: true, databases: []string{dumped, second}},
	{name: "no-data.sql", args: []string{"--no-data", dumped}, noRows: true},
	{name: "compact.sql", args: []string{"--compact", dumped}, unmarked: true},
	{name: "no-create-info.sql", args: []string{"--no-create-info", dumped}, noTables: true},
	{name: "no-utc.sql", args: []string{"--skip-tz-utc", dumped}},
	{name: "replace.sql", args: []string{"--replace", "--single-transaction", dumped}},
	{name: "insert-ignore.sql", args: []string{"--insert-ignore", dumped}},
	{name: "ansi.sql", args: []string{"--compatible=ansi", dumped, "customers", "orders", "texts", "bytes", "made"}, tables: []string{"customers", "orders", "texts", "bytes", "made"}},
	{name: "skip-comments.sql", args: []string{"--skip-comments", dumped}, unmarked: true},
	{name: "skip-dump-date.sql", args: []string{"--skip-dump-date", dumped}},
	{name: "skip-opt.sql", args: []string{"--skip-opt", dumped}},
	{name: "drop-databases.sql", args: []string{"--add-drop-database", "--order-by-primary", "--databases", second, dumped}, databases: []string{dumped, second}},
	{name: "no-quote-names.sql", args: []string{"--skip-quote-names", dumped, "many"}, tables: []string{"many"}},
	{name: "latin1.sql", args: []string{"--default-character-set=latin1", dumped, "customers", "orders"}, tables: []string{"customers", "orders"}},
}

// container is what publishes the server's port.
func container(t *testing.T, raw *url.URL) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "docker", "ps", "--filter", "publish="+raw.Port(), "--format", "{{.Names}}").Output()
	name, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if err != nil || name == "" {
		t.Skipf("no container publishes port %s, whose tools the test runs: %v", raw.Port(), err)
	}
	return name
}

// within runs a program in the server's container, whose tools are of the server's own version.
func within(t *testing.T, container string, stdin []byte, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(context.WithoutCancel(t.Context()), "docker", append([]string{"exec", "-i", "-e", "MYSQL_PWD=dbselect", container}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var said bytes.Buffer
	cmd.Stderr = &said
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, said.String())
	}
	return out
}

func fixture(t *testing.T, names ...string) []byte {
	t.Helper()
	var out []byte
	for _, name := range names {
		text, err := os.ReadFile(filepath.Join("testdata", "dumps", name))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, text...)
	}
	return out
}

// row is a row's cells as one text each, a NULL and a value told apart.
type row string

const (
	cellEnd  = "\x00end\x00"
	nullCell = "\x00NULL"
	noCell   = "\x00absent"
)

func rowOf(r *dbselectv1.Row, keep []int) row {
	var b strings.Builder
	for _, i := range keep {
		switch c := r.GetCells()[i]; {
		case c.GetAbsent():
			b.WriteString(noCell)
		case c.GetIsNull():
			b.WriteString(nullCell)
		default:
			b.WriteString(c.GetText())
		}
		b.WriteString(cellEnd)
	}
	return row(b.String())
}

// serverTable is a table as its server returns it by the app's own engine.
type serverTable struct {
	database, schema, name string
	kind                   dbselectv1.RelationKind
	columns                []string
	// generated are the columns a dump holds no values of.
	generated map[string]bool
	rows      []*dbselectv1.Row
	// partition is one of a partitioned table's, whose rows are its parent's too.
	partition bool
}

// sorted are the table's rows, the columns in keep alone, in an order of their own.
func (s serverTable) sorted(keep []string) []row {
	at := make([]int, len(keep))
	for i, name := range keep {
		at[i] = slices.Index(s.columns, name)
	}
	out := make([]row, len(s.rows))
	for i, r := range s.rows {
		out[i] = rowOf(r, at)
	}
	slices.Sort(out)
	return out
}

// readServer reads every table of the schemas in only, or of all of them where there are none.
func readServer(t *testing.T, driver engine.Driver, raw, database string, only ...string) []serverTable {
	t.Helper()
	db := enginetest.OpenURL(t, driver, raw)
	catalog, err := db.Catalog(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	var out []serverTable
	for _, schema := range catalog {
		if len(only) > 0 && !slices.Contains(only, schema.GetName()) {
			continue
		}
		for _, r := range schema.GetRelations() {
			switch r.GetKind() {
			case dbselectv1.RelationKind_RELATION_KIND_TABLE, dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE:
			case dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
				// Its rows are on another server, and no dump has them.
				out = append(out, serverTable{database: database, schema: schema.GetName(), name: r.GetName(), kind: r.GetKind()})
				continue
			default:
				continue
			}
			details, err := db.Relation(t.Context(), schema.GetName(), r.GetName())
			if err != nil {
				t.Fatal(err)
			}
			s := serverTable{database: database, schema: schema.GetName(), name: r.GetName(), kind: r.GetKind(), generated: map[string]bool{}}
			s.partition = strings.HasPrefix(s.name, "measures_")
			where := ""
			if s.name == "ancestor" {
				// A dump holds an inherited table's own rows as its own, and its heirs' as theirs.
				where = "tableoid = 'app.ancestor'::regclass"
			}
			for _, c := range details.GetColumns() {
				if c.GetGenerated() != "" {
					s.generated[c.GetName()] = true
				}
			}
			result, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: s.schema, Name: s.name, Limit: 100_000, Where: where})
			if err != nil {
				t.Fatalf("%s.%s: %v", s.schema, s.name, err)
			}
			for _, c := range result.GetColumns() {
				s.columns = append(s.columns, c.GetName())
			}
			s.rows = result.GetRows()
			out = append(out, s)
		}
	}
	return out
}

func openDump(t *testing.T, path string) engine.DumpFile {
	t.Helper()
	db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		t.Fatalf("%s: %v", filepath.Base(path), err)
	}
	t.Cleanup(db.Close)
	dump, ok := db.(engine.DumpFile)
	if !ok {
		t.Fatalf("%s opened as a %T", filepath.Base(path), db)
	}
	return dump
}

// readDump waits for the read through a dump to end.
func readDump(t *testing.T, dump engine.DumpFile) *dbselectv1.Dump {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); ; time.Sleep(5 * time.Millisecond) {
		d := dump.Dump()
		if d.GetState() != dbselectv1.DumpState_DUMP_STATE_READING {
			return d
		}
		if time.Now().After(deadline) {
			t.Fatalf("still reading at %d of %d bytes, in %q", d.GetReadBytes(), d.GetSize(), d.GetReading())
		}
	}
}

func writtenName(t *dbselectv1.DumpTable) string {
	if t.GetWrittenName() != "" {
		return t.GetWrittenName()
	}
	return t.GetName()
}

// find is a server's table in a dump: a dump of several databases names each schema with its database, and one that
// mysqldump writes no comments in names none.
func (r realDump) find(d *dbselectv1.Dump, s serverTable) *dbselectv1.DumpTable {
	for _, t := range d.GetTables() {
		schema := t.GetSchema()
		if writtenName(t) == s.name && (schema == s.schema || schema == s.database || schema == s.database+"."+s.schema || r.unmarked && schema == "main") {
			return t
		}
	}
	return nil
}

// dumpRows are a table's rows by its pages or by an export, with its columns' names.
func dumpRows(t *testing.T, dump engine.DumpFile, table *dbselectv1.DumpTable, export bool) ([]string, []*dbselectv1.Row) {
	t.Helper()
	var columns []string
	var rows []*dbselectv1.Row
	name := func(all []*dbselectv1.ResultColumn) {
		columns = columns[:0]
		for _, c := range all {
			columns = append(columns, c.GetName())
		}
	}
	p := engine.RowsParams{Schema: table.GetSchema(), Name: table.GetName(), Limit: 7001}
	if export {
		err := dump.(engine.RowExporter).ExportRows(t.Context(), "export", p, func(c []*dbselectv1.ResultColumn, batch []*dbselectv1.Row) error {
			name(c)
			rows = append(rows, batch...)
			return nil
		})
		if err != nil {
			t.Fatalf("%s.%s: %v", p.Schema, p.Name, err)
		}
		return columns, rows
	}
	for {
		result, count, err := dump.Rows(t.Context(), p)
		if err != nil {
			t.Fatalf("%s.%s from %d: %v", p.Schema, p.Name, p.Offset, err)
		}
		name(result.GetColumns())
		rows = append(rows, result.GetRows()...)
		p.Offset += uint64(len(result.GetRows()))
		if len(result.GetRows()) == 0 || count.GetExact() && p.Offset >= count.GetValue() {
			if !count.GetExact() || count.GetValue() != uint64(len(rows)) {
				t.Errorf("%s.%s: %d rows read, the count is %v", p.Schema, p.Name, len(rows), count)
			}
			return columns, rows
		}
	}
}

// difference is a column of the fixture's whose text in a dump is not the app's own of the server's, and why.
type difference struct {
	table, column, why string
	// dumps are those it is in, every one where there are none.
	dumps []string
	same  func(dump, server string) bool
}

var differences = []difference{
	{table: "everything", column: "single", why: "MySQL's text of a float has no sign in its exponent, 1e38, and its driver's has, 1e+38", same: sameNumber},
	{table: "everything", column: "twice", why: "a double, as a float", same: sameNumber},
	{table: "everything", column: "padded", why: "a dump holds the zeros of a ZEROFILL column, 00000042, which the driver leaves out", same: sameNumber},
	{table: "everything", column: "in_year", why: "a dump holds the year 0 as 0000", same: sameNumber},
	{
		table: "everything", column: "blobs", why: "a bytea in an array is in the server's bytea_output, and the text of an array is not decoded",
		dumps: []string{"escaped.sql", "escaped-inserts.sql", "backslashes-inserts.sql"},
		same:  func(dump, server string) bool { return dump == `{"\\000\\377",NULL}` && server == `{"\\x00ff",NULL}` },
	},
	{
		table: "everything", column: "class", why: "the server quotes a regclass too as it quotes every name",
		dumps: []string{"quoted.sql"},
		same:  func(dump, server string) bool { return dump == `"`+server+`"` },
	},
	{
		table: "texts", column: "value", why: "MariaDB before 11.8 writes --compatible=ansi in latin1, and a ? for what that lacks",
		dumps: []string{"ansi.sql"},
		same:  func(dump, server string) bool { return server == "Zürich 東京 🚲 é" && dump == "Zürich ?? ? é" },
	},
}

func (r realDump) differs(s serverTable, column, dump, server string) bool {
	if dump != server {
		for _, d := range differences {
			if d.table == s.name && d.column == column && (len(d.dumps) == 0 || slices.Contains(d.dumps, r.name)) && d.same(dump, server) {
				return false
			}
		}
	}
	return dump != server
}

// hiddenColumns are invisible to a SELECT *, which the app's own grid is, and are in a dump.
var hiddenColumns = []string{"only_here.hidden"}

func sameNumber(a, b string) bool {
	x, err := strconv.ParseFloat(a, 64)
	y, err2 := strconv.ParseFloat(b, 64)
	return err == nil && err2 == nil && x == y
}

const shownDifferences = 4

// sameRows compares a dump's rows with the server's, both sorted, and says the first that differ by column.
func (r realDump) sameRows(t *testing.T, s serverTable, columns []string, rows []*dbselectv1.Row) {
	t.Helper()
	where := s.schema + "." + s.name
	if len(rows) != len(s.rows) {
		t.Errorf("%s: %d rows, the server has %d", where, len(rows), len(s.rows))
	}
	var keep []string
	var at []int
	for _, name := range s.columns {
		i := slices.Index(columns, name)
		switch {
		case i < 0:
			t.Errorf("%s: no column %q among %q", where, name, columns)
		case s.generated[name]:
			for _, row := range rows {
				if !row.GetCells()[i].GetAbsent() {
					t.Errorf("%s.%s is generated, and a row has %v for it", where, name, row.GetCells()[i])
					break
				}
			}
		default:
			keep, at = append(keep, name), append(at, i)
		}
	}
	if extra := slices.DeleteFunc(slices.Clone(columns), func(c string) bool {
		return slices.Contains(s.columns, c) || slices.Contains(hiddenColumns, s.name+"."+c)
	}); len(extra) > 0 {
		t.Errorf("%s: columns the server does not show: %q", where, extra)
	}
	want, got := s.sorted(keep), make([]row, len(rows))
	for i, row := range rows {
		got[i] = rowOf(row, at)
	}
	slices.Sort(got)
	shown := 0
	for i := range min(len(want), len(got)) {
		if want[i] == got[i] {
			continue
		}
		w, g := strings.Split(string(want[i]), cellEnd), strings.Split(string(got[i]), cellEnd)
		if len(w) != len(keep)+1 || len(g) != len(w) {
			t.Fatalf("%s: a value holds what ends a cell in this test", where)
		}
		for j, name := range keep {
			if r.differs(s, name, g[j], w[j]) {
				t.Errorf("%s row %.40q, column %s: %.200q, the server has %.200q", where, w[0], name, g[j], w[j])
				if shown++; shown == shownDifferences {
					return
				}
			}
		}
	}
}

// texts are all that a dump shows of itself but its rows.
func texts(t *testing.T, dump engine.DumpFile) []string {
	t.Helper()
	out := []string{dump.Dump().String()}
	for kind := range dbselectv1.DumpItemKind_name {
		for _, item := range dump.DumpItems(dbselectv1.DumpItemKind(kind)) {
			out = append(out, item.GetTitle()+"\n"+item.GetText())
		}
	}
	catalog, err := dump.Catalog(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	define := func(schema string, kind engine.DumpObject, name string) {
		text, _, err := dump.DumpDefinition(schema, kind, name)
		if err != nil {
			t.Errorf("the definition of %s.%s: %v", schema, name, err)
		}
		out = append(out, text)
	}
	for _, schema := range catalog {
		for _, r := range schema.GetRelations() {
			define(schema.GetName(), engine.DumpRelation, r.GetName())
			details, err := dump.Relation(t.Context(), schema.GetName(), r.GetName())
			if err != nil {
				t.Errorf("%s.%s: %v", schema.GetName(), r.GetName(), err)
			}
			out = append(out, details.String())
		}
		for _, s := range schema.GetSequences() {
			define(schema.GetName(), engine.DumpSequence, s.GetName())
		}
		for _, r := range schema.GetRoutines() {
			define(schema.GetName(), engine.DumpRoutine, r.GetId())
		}
	}
	return out
}

// secrets are parts of every secret in the fixtures, and of a role's password as PostgreSQL keeps it.
var secrets = []string{"Secret-of", "SCRAM-SHA-256$"}

func noSecret(t *testing.T, dump engine.DumpFile, more ...string) {
	t.Helper()
	for _, text := range texts(t, dump) {
		for _, secret := range append(more, secrets...) {
			if i := strings.Index(text, secret); i >= 0 {
				t.Errorf("a secret shows: %.300q", text[max(0, i-150):])
			}
		}
	}
}

// ask runs a statement on a console of the dump, and returns its rows.
func ask(t *testing.T, db engine.DB, sql string) []row {
	t.Helper()
	console, err := db.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	var out []row
	err = console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 100}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() {
			t.Errorf("%s: %v", sql, e.GetFailed())
		}
		for _, r := range e.GetRows().GetRows() {
			keep := make([]int, len(r.GetCells()))
			for i := range keep {
				keep[i] = i
			}
			out = append(out, rowOf(r, keep))
		}
		return nil
	})
	if err != nil {
		t.Errorf("%s: %v", sql, err)
	}
	return out
}

func cells(values ...string) row { return row(strings.Join(values, cellEnd) + cellEnd) }

func quoted(schema, name string) string {
	return `"` + strings.ReplaceAll(schema, `"`, `""`) + `"."` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

// holds checks one dump against what the server returned.
func (r realDump) holds(t *testing.T, path string, server []serverTable) {
	t.Helper()
	dump := openDump(t, path)
	d := readDump(t, dump)
	want := dbselectv1.DumpState_DUMP_STATE_WHOLE
	if r.unmarked {
		want = dbselectv1.DumpState_DUMP_STATE_UNMARKED
	}
	if d.GetState() != want {
		t.Errorf("the state is %s, want %s: %s", d.GetState(), want, d.GetError())
	}
	if d.GetStructureOnly() != r.noRows || d.GetDataOnly() != r.noTables {
		t.Errorf("structure only is %v and data only %v", d.GetStructureOnly(), d.GetDataOnly())
	}
	databases := r.databases
	if len(databases) == 0 {
		databases = []string{dumped}
	}
	found := map[*dbselectv1.DumpTable]bool{}
	for _, s := range server {
		if !slices.Contains(databases, s.database) || len(r.tables) > 0 && !slices.Contains(r.tables, s.name) && !slices.Contains(r.tables, s.schema+"."+s.name) {
			continue
		}
		table := r.find(d, s)
		if table == nil {
			// Rows alone name no table that has none, and none of a parent, whose rows are its partitions'.
			if !r.noTables || len(s.rows) > 0 && s.kind == dbselectv1.RelationKind_RELATION_KIND_TABLE {
				t.Errorf("%s has no %s.%s", r.name, s.schema, s.name)
			}
			continue
		}
		found[table] = true
		if s.kind == dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE {
			details, err := dump.Relation(t.Context(), table.GetSchema(), table.GetName())
			if err != nil || details.GetKind() != s.kind || table.GetState() != dbselectv1.DumpTableState_DUMP_TABLE_STATE_NO_ROWS {
				t.Errorf("the foreign table %s is a %s in state %s: %v", s.name, details.GetKind(), table.GetState(), err)
			}
			continue
		}
		if r.noRows {
			if table.GetRows() != 0 {
				t.Errorf("%s.%s has %d rows in a dump of the structure alone", s.schema, s.name, table.GetRows())
			}
			continue
		}
		if r.viaRoot && s.partition {
			if table.GetRows() != 0 || s.kind == dbselectv1.RelationKind_RELATION_KIND_TABLE && table.GetState() != dbselectv1.DumpTableState_DUMP_TABLE_STATE_NO_ROWS {
				t.Errorf("%s.%s is %s, with %d rows, where they are its parent's", s.schema, s.name, table.GetState(), table.GetRows())
			}
			continue
		}
		for _, export := range []bool{false, true} {
			columns, rows := dumpRows(t, dump, table, export)
			if r.noTables {
				if len(rows) != len(s.rows) {
					t.Errorf("%s.%s: %d rows, the server has %d", s.schema, s.name, len(rows), len(s.rows))
				}
				continue
			}
			r.sameRows(t, s, columns, rows)
		}
	}
	for _, table := range d.GetTables() {
		if !found[table] {
			t.Errorf("%s has a table the server does not: %s.%s", r.name, table.GetSchema(), table.GetName())
		}
	}
	for _, count := range d.GetNotUnderstood() {
		for _, item := range dump.DumpItems(count.GetKind()) {
			t.Logf("not understood, %s: line %d: %s %.300q", count.GetKind(), item.GetLine(), item.GetTitle(), item.GetText())
			if count.GetKind() == dbselectv1.DumpItemKind_DUMP_ITEM_KIND_STATEMENT || count.GetKind() == dbselectv1.DumpItemKind_DUMP_ITEM_KIND_BLOCK || count.GetKind() == dbselectv1.DumpItemKind_DUMP_ITEM_KIND_ROW {
				t.Errorf("not understood, %s: line %d: %s %.300q", count.GetKind(), item.GetLine(), item.GetTitle(), item.GetText())
			}
		}
	}
	noSecret(t, dump)
	if r.noRows || r.noTables {
		return
	}
	r.queries(t, dump, d)
}

// queries runs SQL over the dump: a count of every row of its longest table, and two tables joined.
func (r realDump) queries(t *testing.T, dump engine.DumpFile, d *dbselectv1.Dump) {
	t.Helper()
	places := map[string]string{}
	for _, table := range d.GetTables() {
		if !strings.Contains(table.GetSchema(), "Odd") && !strings.Contains(table.GetSchema(), second) && (writtenName(table) != "orders" || !strings.HasSuffix(table.GetSchema(), "public")) {
			places[writtenName(table)] = quoted(table.GetSchema(), table.GetName())
		}
	}
	if many, ok := places["many"]; ok {
		if got, want := ask(t, dump, "SELECT count(*), max(id), count(note) FROM "+many), cells("40000", "40000", "32000"); !slices.Equal(got, []row{want}) {
			t.Errorf("the count of many is %q", got)
		}
	}
	if places["customers"] == "" {
		return
	}
	got := ask(t, dump, "SELECT c.name, count(*), max(o.id) FROM "+places["orders"]+" o JOIN "+places["customers"]+" c ON c.id = o.customer_id GROUP BY c.name ORDER BY c.name")
	if want := []row{cells("Ann", "2", "2"), cells("O'Brien", "1", "3")}; !slices.Equal(got, want) {
		t.Errorf("the join returned %q, want %q", got, want)
	}
}

// keepDumps names a folder the test leaves its dumps in, one for each server.
const keepDumps = "DBSELECT_KEEP_DUMPS"

// TestRealDumps makes a schema of every type on each server, dumps it by the server's own tool in every format, and
// holds each file's tables to what the server returns: every value, but those a dump leaves out.
func TestRealDumps(t *testing.T) {
	for _, s := range realServers {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			raw := os.Getenv(s.env)
			if raw == "" {
				t.Skipf("%s is not set", s.env)
			}
			f := s.fill(t, raw)
			if s.release > 0 {
				f.postgres(t)
			} else {
				f.mysql(t)
			}
		})
	}
}

func dumpFolder(t *testing.T, name string) string {
	kept := os.Getenv(keepDumps)
	if kept == "" {
		return t.TempDir()
	}
	folder := filepath.Join(kept, strings.ReplaceAll(name, " ", "-"))
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return folder
}

// filled is a server that has the fixture until the test ends.
type filled struct {
	realServer
	base *url.URL
	// at is the container its tools run in.
	at string
	// sql runs statements, or a script, in a database.
	sql func(database string, script []byte, statements ...string) []byte
	// tool is what dumps it, as its superuser.
	tool []string
}

func (s realServer) fill(t *testing.T, raw string) filled {
	t.Helper()
	base, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	f := filled{realServer: s, base: base, at: container(t, base)}
	if s.release > 0 {
		f.tool = []string{"pg_dump", "-U", "dbselect"}
		// Another suite's test may set the login's own search_path meanwhile.
		query := base.Query()
		query.Set("search_path", "public")
		base.RawQuery = query.Encode()
		f.fillPostgres(t)
		return f
	}
	base.User = url.UserPassword("root", "dbselect")
	client, only := "mysql", "mysql-only.sql"
	f.tool = []string{"mysqldump", "-uroot"}
	if s.maria {
		client, only = "mariadb", "mariadb-only.sql"
		f.tool[0] = "mariadb-dump"
	}
	f.sql = func(database string, script []byte, statements ...string) []byte {
		args := []string{client, "-uroot", "--default-character-set=utf8mb4", "--comments", "-N", "-B"}
		if len(statements) > 0 {
			args = append(args, "-e", strings.Join(statements, "; "))
		}
		if database != "" {
			args = append(args, database)
		}
		return within(t, f.at, script, args...)
	}
	drop := func() {
		f.sql("", nil, "DROP DATABASE IF EXISTS "+dumped, "DROP DATABASE IF EXISTS `"+second+"`")
	}
	drop()
	t.Cleanup(drop)
	f.sql("", nil, "CREATE DATABASE "+dumped, "CREATE DATABASE `"+second+"`")
	f.sql(dumped, fixture(t, "mysql.sql", only))
	f.sql(second, nil, "CREATE TABLE orders (id INT PRIMARY KEY, note TEXT)", "INSERT INTO orders VALUES (1, 'the second database''s')")
	return f
}

func (f *filled) fillPostgres(t *testing.T) {
	t.Helper()
	sql := func(database string, script []byte, statements ...string) []byte {
		args := []string{"psql", "-X", "-q", "-A", "-t", "-U", "dbselect", "-d", database, "-v", "ON_ERROR_STOP=1"}
		for _, statement := range statements {
			args = append(args, "-c", statement)
		}
		return within(t, f.at, script, args...)
	}
	f.sql = sql
	// What a run before this one left: a subscription keeps its database, and a database its role.
	drop := func() {
		quiet := "SET client_min_messages = error"
		if len(sql("dbselect", nil, "SELECT 1 FROM pg_subscription WHERE subname = 'open_dumps_subscription'")) > 0 {
			sql(dumped, nil, quiet, "DROP SUBSCRIPTION open_dumps_subscription")
		}
		sql("dbselect", nil, quiet, "DROP DATABASE IF EXISTS "+dumped+" WITH (FORCE)", `DROP DATABASE IF EXISTS "`+second+`" WITH (FORCE)`, "DROP ROLE IF EXISTS open_dumps_role")
	}
	drop()
	t.Cleanup(drop)
	sql("dbselect", nil, "CREATE DATABASE "+dumped, `CREATE DATABASE "`+second+`"`)
	sql(dumped, fixture(t, "postgres.sql"))
	sql(second, nil, "CREATE TABLE public.orders (id int PRIMARY KEY, note text)", "INSERT INTO public.orders VALUES (1, 'the second database''s'), (2, 'no letter but these: \\ ~ |')")
	sql(second, nil, "CREATE TABLE public.accents (id int PRIMARY KEY, note text)", `INSERT INTO public.accents VALUES (1, 'café'), (2, E'naïve\t\\')`)
	// A byte of these characters is a backslash in Shift JIS.
	sql(second, nil, "CREATE TABLE public.kanji (id int PRIMARY KEY, note text)", `INSERT INTO public.kanji VALUES (1, '表示'), (2, E'ソ\n\\能')`)
}

// read are the tables of the fixture's databases as the server returns them.
func (f filled) read(t *testing.T) []serverTable {
	t.Helper()
	var out []serverTable
	at := *f.base
	if f.release > 0 {
		for _, database := range []string{dumped, second} {
			at.Path = "/" + database
			out = append(out, readServer(t, postgres.Driver{}, at.String(), database)...)
		}
		return out
	}
	at.Path = "/" + dumped
	for _, table := range readServer(t, mysql.Driver{}, at.String(), "", dumped, second) {
		table.database = table.schema
		if f.maria {
			// mariadb-dump writes a generated column's values as any other's.
			table.generated = nil
		}
		out = append(out, table)
	}
	return out
}

func (f filled) postgres(t *testing.T) {
	server := f.read(t)
	others := strings.Split(strings.TrimSpace(string(f.sql("dbselect", nil, "SELECT datname FROM pg_database WHERE datname NOT IN ('"+dumped+"', '"+second+"')"))), "\n")
	folder := dumpFolder(t, f.name)
	for _, r := range postgresDumps {
		if r.from > f.release || r.to > 0 && r.to < f.release {
			continue
		}
		database := dumped
		if len(r.databases) == 1 {
			database = r.databases[0]
		}
		args := append(append(slices.Clone(f.tool), "-d", database), r.args...)
		if r.all {
			args = append([]string{"pg_dumpall", "-U", "dbselect"}, r.args...)
			for _, name := range others {
				args = append(args, `--exclude-database="`+name+`"`)
			}
		}
		r.check(t, folder, f.at, args, server)
	}
}

func (f filled) mysql(t *testing.T) {
	server := f.read(t)
	folder := dumpFolder(t, f.name)
	for _, r := range mysqlDumps {
		r.check(t, folder, f.at, append(append(slices.Clone(f.tool), "--routines", "--events"), r.args...), server)
	}

	const user = "open_dumps_user@localhost"
	f.sql("", nil, "DROP USER IF EXISTS "+user, "CREATE USER "+user+" IDENTIFIED BY 'Secret-of-the-user'")
	t.Cleanup(func() { f.sql("", nil, "DROP USER IF EXISTS "+user) })
	hash := strings.TrimSpace(string(f.sql("", nil, "SELECT authentication_string FROM mysql.user WHERE user = 'open_dumps_user'")))
	if len(hash) < 40 {
		t.Fatalf("the user's hash is %d bytes long", len(hash))
	}
	// Its start is the same of every password, and its salt is of any byte.
	hash = hash[len(hash)-20:]
	system := map[string][]string{"system.sql": {"--databases", "mysql"}, "system-hex.sql": {"--hex-blob", "--complete-insert", "--databases", "mysql"}}
	if f.maria {
		system["users.sql"] = []string{"--system=users"}
	}
	for name, args := range system {
		content := within(t, f.at, nil, append(slices.Clone(f.tool), args...)...)
		if !bytes.Contains(content, []byte(hash)) {
			t.Fatalf("%s does not hold the hash", name)
		}
		path := filepath.Join(folder, name)
		writeFile(t, path, content)
		t.Run(name, func(t *testing.T) { hidden(t, path, hash) })
	}
}

// hidden checks that no row and no text of a dump of the server's own tables shows a password's hash.
func hidden(t *testing.T, path, hash string) {
	t.Helper()
	db, err := files.Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbselectv1.DataFile_builder{Path: &path}.Build()}})
	if err != nil {
		// Users alone make no table.
		if strings.Contains(err.Error(), hash) {
			t.Errorf("the refusal shows a password's hash: %v", err)
		}
		return
	}
	db.Close()
	dump := openDump(t, path)
	d := readDump(t, dump)
	noSecret(t, dump, hash)
	users := 0
	for _, table := range d.GetTables() {
		_, rows := dumpRows(t, dump, table, false)
		for _, r := range rows {
			text := string(allCells(r))
			if strings.Contains(text, hash) {
				t.Errorf("a row of %s.%s shows a password's hash: %q", table.GetSchema(), table.GetName(), text)
			}
			if strings.Contains(text, "open_dumps_user") {
				users++
			}
		}
		if name := table.GetName(); name == "user" || name == "global_priv" {
			for _, r := range ask(t, dump, "SELECT * FROM "+quoted(table.GetSchema(), name)) {
				if strings.Contains(string(r), hash) {
					t.Errorf("SQL shows a password's hash: %q", r)
				}
			}
		}
	}
	if users == 0 && len(d.GetTables()) > 0 {
		t.Error("no row names the user, whose password alone is hidden")
	}
}

func writeFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
}

// make has the tool write the dump, and returns where it is and what it holds.
func (r realDump) make(t *testing.T, folder, at string, args []string) (string, []byte) {
	t.Helper()
	path := filepath.Join(folder, r.name)
	if len(r.env) > 0 {
		args = append(append([]string{"env"}, r.env...), args...)
	}
	var content []byte
	if r.folder {
		const inside = "/tmp/open_dumps_folder"
		within(t, at, nil, "rm", "-rf", inside)
		within(t, at, nil, append(args, "-f", inside)...)
		files := tar.NewReader(bytes.NewReader(within(t, at, nil, "tar", "-cf", "-", "-C", inside, ".")))
		within(t, at, nil, "rm", "-rf", inside)
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		for {
			h, err := files.Next()
			if errors.Is(err, io.EOF) {
				return path, nil
			}
			if err != nil {
				t.Fatal(err)
			}
			if h.Typeflag != tar.TypeReg {
				continue
			}
			content, err := io.ReadAll(files)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(path, filepath.Base(h.Name)), content)
		}
	}
	if r.seekable {
		const inside = "/tmp/open_dumps"
		within(t, at, nil, append(args, "-f", inside)...)
		content = within(t, at, nil, "cat", inside)
		within(t, at, nil, "rm", inside)
	} else {
		content = within(t, at, nil, args...)
	}
	writeFile(t, path, content)
	return path, content
}

// check makes the dump and reads it, then, where it says so, packed in gzip and in zstd too.
func (r realDump) check(t *testing.T, folder, at string, args []string, server []serverTable) {
	t.Helper()
	path, content := r.make(t, folder, at, args)
	t.Run(r.name, func(t *testing.T) { r.holds(t, path, server) })
	if !r.packed {
		return
	}
	var gz bytes.Buffer
	w := gzip.NewWriter(&gz)
	if _, err := w.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path+".gz", gz.Bytes())
	t.Run(r.name+".gz", func(t *testing.T) { r.holds(t, path+".gz", server) })
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path+".zst", z.EncodeAll(content, nil))
	t.Run(r.name+".zst", func(t *testing.T) { r.holds(t, path+".zst", server) })
}
