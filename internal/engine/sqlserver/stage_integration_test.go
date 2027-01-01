package sqlserver

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// stagedColumns have a text of every kind of code page, and the types whose text the server reads.
var stagedColumns = []struct{ name, declared string }{
	{"latin", "varchar(12) COLLATE Latin1_General_CI_AS"},
	{"fixed", "char(6) COLLATE Latin1_General_CI_AS"},
	{"greek", "varchar(20) COLLATE Greek_CI_AS"},
	{"ja", "varchar(20) COLLATE Japanese_CI_AS"},
	{"zh", "varchar(20) COLLATE Chinese_PRC_CI_AS"},
	{"ko", "char(20) COLLATE Korean_Wansung_CI_AS"},
	{"tw", "varchar(20) COLLATE Chinese_Taiwan_Stroke_CI_AS"},
	{"utf", "varchar(20) COLLATE Latin1_General_100_CI_AS_SC_UTF8"},
	{"utf_fixed", "char(8) COLLATE Latin1_General_100_CI_AS_SC_UTF8"},
	{"wide", "varchar(8000) COLLATE Latin1_General_CI_AS"},
	{"most", "varchar(max) COLLATE Latin1_General_CI_AS"},
	{"old", "text COLLATE Latin1_General_CI_AS"},
	{"uni", "nvarchar(6)"},
	{"uni_fixed", "nchar(6)"},
	{"uni_old", "ntext"},
	{"n", "int"},
	{"amount", "decimal(12,3)"},
	{"cost", "money"},
	{"ratio", "float"},
	{"flag", "bit"},
	{"on_day", "date"},
	{"at", "datetime"},
	{"at2", "datetime2(3)"},
	{"zoned", "datetimeoffset(3)"},
	{"clock", "time(2)"},
	{"uid", "uniqueidentifier"},
	{"doc", "xml"},
	{"raw", "varbinary(8)"},
	{"blob", "varbinary(max)"},
}

// padding is more blanks than a staged column holds.
var padding = strings.Repeat(" ", stagedText+100)

// stagedValues are what the columns hold, in the forms that an import and a load both take. Nil is NULL.
var stagedValues = map[string][]*string{
	"latin":     texts("", " ", "café €5", "ends  ", "twelve chars", "\u0081\u008d", "a\tb\r\nc", "'quoted'"),
	"fixed":     texts("", "ab", "ab  ", "sixsix", "é", "pad"+padding),
	"greek":     texts("", "Ελλάδα", "ώ "),
	"ja":        texts("", "日本 abc", "ｶﾅ", "～", "\ue000"),
	"zh":        texts("", "中文 €", "龍龙"),
	"ko":        texts("", "한국", "한국 a"),
	"tw":        texts("", "臺灣 abc", "中文"),
	"utf":       texts("", "日本👍", "naïve  ", "\ue000é"),
	"utf_fixed": texts("", "é", "👍👍"),
	"wide":      texts("", strings.Repeat("é", 8000), strings.Repeat("x ", 2100)),
	"most":      texts("", strings.Repeat("long é ", 3000)),
	"old":       texts("", "café  ", strings.Repeat("old é ", 3000)),
	"uni":       texts("", "日本👍", "ab    ", "\ufffd"),
	"uni_fixed": texts("", "👍", "日"+padding),
	"uni_old":   texts("", strings.Repeat("日本👍", 3000)),
	"n":         texts("-5", "2147483647", "5"+padding, padding+"6"),
	"amount":    texts("-1.5", "123456789.123", padding+"2.5"+padding),
	"cost":      texts("-1.5", "922337203685477.5807", "3.5"+padding),
	"ratio":     texts("1.5", "-2.2250738585072014e-308", "0.1", "4.5"+padding),
	"flag":      texts("1", "0"),
	"on_day":    texts("0001-01-01", "2026-03-04", "2026-03-05"+padding),
	"at":        texts("2026-03-04 12:00:00.123", "1753-01-01 00:00:00.000", "2026-03-05 12:00:00.123"+padding),
	"at2":       texts("2026-03-04 12:00:00.123", "2026-03-05 12:00:00.123"+padding),
	"zoned":     texts("2026-03-04 12:00:00.123 -07:00", "2026-03-05 12:00:00.123 -07:00"+padding),
	"clock":     texts("23:59:59.99", "23:59:58.99"+padding),
	"uid":       texts("6F9619FF-8B86-D011-B42D-00C04FC964FF", "7F9619FF-8B86-D011-B42D-00C04FC964FF"+padding),
	"doc":       texts("<a>é 日本</a>"),
	"raw":       texts(`\x`, `\x00ff10`),
	"blob":      texts(`\x`, `\x`+strings.Repeat("00ff", 5000)),
}

func texts(of ...string) []*string {
	out := []*string{nil}
	for i := range of {
		out = append(out, &of[i])
	}
	return out
}

func nullable(text *string) *dbselectv1.Cell {
	if text == nil {
		return dbselectv1.Cell_builder{IsNull: proto.Bool(true)}.Build()
	}
	return cell(*text)
}

// TestStage: rows that are staged are kept as the same rows inserted by parameters are, by an import and by a load.
func TestStage(t *testing.T) { eachServer(t, testStage) }

func testStage(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	const schema = "dbselect_stage"
	tables := []string{"by_parameters", "imported", "loaded", "log", "many", "few"}
	drop := "DROP TABLE IF EXISTS " + schema + "." + strings.Join(tables, ", "+schema+".")
	drops := []string{drop, "DROP SCHEMA IF EXISTS " + schema}
	enginetest.Exec(t, db, append(drops, "CREATE SCHEMA "+schema, "CREATE TABLE "+schema+".log (name nvarchar(128), rows int)")...)
	t.Cleanup(func() { enginetest.Exec(t, db, drops...) })
	names := make([]string, len(stagedColumns))
	declared := make([]string, len(stagedColumns))
	for i, c := range stagedColumns {
		names[i], declared[i] = c.name, c.name+" "+c.declared
	}
	for _, name := range tables[:3] {
		enginetest.Exec(t, db,
			"CREATE TABLE "+schema+"."+name+" (id int IDENTITY(10, 5) PRIMARY KEY, given varchar(10) DEFAULT 'given', "+strings.Join(declared, ", ")+
				", CONSTRAINT "+name+"_n CHECK (n <> 13))",
			"CREATE TRIGGER "+schema+"."+name+"_made ON "+schema+"."+name+" AFTER INSERT AS INSERT INTO "+schema+".log SELECT '"+name+"', COUNT(*) FROM inserted",
		)
	}

	const rows = 260
	values := func(row, column int) *string {
		of := stagedValues[names[column]]
		return of[(row+row/len(of))%len(of)]
	}
	send := func(name string, size int) {
		t.Helper()
		imp, err := db.BeginImport(t.Context(), schema, name, names)
		if err != nil {
			t.Fatal(err)
		}
		defer imp.Rollback()
		for from := 0; from < rows; from += size {
			var sent []*dbselectv1.Row
			for row := from; row < min(from+size, rows); row++ {
				cells := make([]*dbselectv1.Cell, len(names))
				for c := range names {
					cells[c] = nullable(values(row, c))
				}
				sent = append(sent, dbselectv1.Row_builder{Cells: cells}.Build())
			}
			if err := imp.Insert(t.Context(), sent); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		if err := imp.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	send("by_parameters", stageSmall)
	send("imported", 130)

	table, err := db.DataTable(t.Context(), schema, "loaded")
	if err != nil {
		t.Fatal(err)
	}
	columns := make([]engine.DataColumn, len(names))
	for i, name := range names {
		for _, c := range table.Columns {
			if c.Name == name {
				columns[i] = c
			}
		}
	}
	load, err := db.BulkLoad(t.Context(), schema, "loaded", columns)
	if err != nil {
		t.Fatal(err)
	}
	defer load.Rollback()
	if _, ok := load.(*stagedLoad); !ok {
		t.Fatalf("the load is a %T", load)
	}
	for from := 0; from < rows; from += 100 {
		var batch [][][]byte
		for row := from; row < min(from+100, rows); row++ {
			out := make([][]byte, len(names))
			for c := range names {
				if v := values(row, c); v != nil {
					out[c] = loadedAs(t, columns[c], *v)
				}
			}
			batch = append(batch, out)
		}
		if err := load.Load(t.Context(), batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := load.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"imported", "loaded"} {
		if n := one(t, db, "SELECT COUNT(*) FROM "+schema+"."+name); n != fmt.Sprint(rows) {
			t.Errorf("%s holds %s rows", name, n)
		}
		for _, column := range append([]string{"given"}, names...) {
			as := func(alias string) string {
				switch column {
				case "old", "uni_old", "doc":
					return "CONVERT(VARBINARY(MAX), CONVERT(NVARCHAR(MAX), " + alias + "." + column + "))"
				}
				return "CONVERT(VARBINARY(MAX), " + alias + "." + column + ")"
			}
			differ := one(t, db, "SELECT CONCAT(COUNT(*), ', the first ', MIN(a.id)) FROM "+schema+".by_parameters a FULL JOIN "+schema+"."+name+
				" b ON a.id = b.id WHERE a.id IS NULL OR b.id IS NULL OR ISNULL("+as("a")+", 0x01) <> ISNULL("+as("b")+", 0x01) OR DATALENGTH(a."+column+") <> DATALENGTH(b."+column+")")
			if !strings.HasPrefix(differ, "0,") {
				t.Errorf("%s.%s is not as parameters write it: %s", name, column, differ)
			}
		}
		if got := one(t, db, "SELECT SUM(rows) FROM "+schema+".log WHERE name = '"+name+"'"); got != fmt.Sprint(rows) {
			t.Errorf("the trigger of %s saw %s rows", name, got)
		}
		if got := one(t, db, "SELECT CONVERT(varchar(5), is_not_trusted) FROM sys.check_constraints WHERE name = '"+name+"_n'"); got != "0" {
			t.Errorf("the check of %s is no longer trusted", name)
		}
	}
	if got := one(t, db, "SELECT COUNT(*) FROM "+schema+".log WHERE name = 'imported'"); got != "2" {
		t.Errorf("the import took %s statements for two requests", got)
	}
	t.Run("as the table allows", func(t *testing.T) { testStageAllowed(t, db, url, schema) })

	enginetest.Exec(t, db, "DELETE FROM "+schema+".imported", "DELETE FROM "+schema+".loaded")
	const at = 117
	for column, refused := range map[string][]string{
		"latin": {"Łódź", "日本", "👍", "thirteen chars", "twelve chars "}, "fixed": {"seven77", "日"}, "greek": {"é"}, "ja": {"é", "한국"}, "zh": {"한국"}, "ko": {"é"},
		"tw": {"한국", "é", "👍", strings.Repeat("中", 10) + " "}, "utf": {strings.Repeat("é", 10) + " ", "日本日本日本日"},
		"old": {"日本"}, "most": {"日本"}, "uni": {"seven 7", "six678 "}, "n": {"13", "99999999999"},
	} {
		for _, text := range refused {
			row := func(n int) *dbselectv1.Row {
				if n == at {
					return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
				}
				return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{nullable(nil)}}.Build()
			}
			imp, err := db.BeginImport(t.Context(), schema, "imported", []string{column})
			if err != nil {
				t.Fatal(err)
			}
			var whole, part []*dbselectv1.Row
			for n := range 150 {
				whole, part = append(whole, row(-1)), append(part, row(n+1))
			}
			if err := imp.Insert(t.Context(), whole); err != nil {
				t.Fatal(err)
			}
			err = imp.Insert(t.Context(), part)
			imp.Rollback()
			var found *engine.RowError
			if !errors.As(err, &found) || found.Row != 150+at {
				t.Errorf("an import of %q in %s says %v", text, column, err)
			}
			if column == "n" {
				// The load is of a table without text, which is not staged.
				continue
			}
			var c engine.DataColumn
			for i, name := range names {
				if name == column {
					c = columns[i]
				}
			}
			load, err := db.BulkLoad(t.Context(), schema, "loaded", []engine.DataColumn{c})
			if err != nil {
				t.Fatal(err)
			}
			batch := make([][][]byte, 150)
			for n := range batch {
				batch[n] = [][]byte{nil}
			}
			batch[at-1][0] = []byte(text)
			if err = load.Load(t.Context(), batch); err == nil {
				err = load.Commit(t.Context())
			}
			load.Rollback()
			if err == nil {
				t.Errorf("a load of %q in %s was kept as %q", text, column, one(t, db, "SELECT MAX(CONVERT(NVARCHAR(50), "+column+")) FROM "+schema+".loaded"))
			}
			if _, staged := load.(*stagedLoad); staged && !strings.Contains(err.Error(), "row 117: "+column+": ") && db.Describe(err).GetCode() != "2628" {
				t.Errorf("a load of %q in %s says %v", text, column, err)
			}
		}
	}
	for _, name := range []string{"imported", "loaded"} {
		if n := one(t, db, "SELECT COUNT(*) FROM "+schema+"."+name); n != "0" {
			t.Errorf("%s holds %s rows after the refusals", name, n)
		}
	}
}

// testStageAllowed imports by a login that may only insert: into as many wide columns as are staged, and text that only
// the server can hold against its code page, which is staged however few its rows.
func testStageAllowed(t *testing.T, db *DB, url, schema string) {
	names, declared, whole := make([]string, stageColumns), make([]string, stageColumns), make([]*dbselectv1.Cell, stageColumns)
	for i := range names {
		names[i] = fmt.Sprintf("v%d", i)
		declared[i], whole[i] = names[i]+" varchar(20) COLLATE Latin1_General_CI_AS", cell(strings.Repeat("é", 20))
	}
	enginetest.Exec(t, db, "CREATE TABLE "+schema+".many ("+strings.Join(declared, ", ")+")",
		"CREATE TABLE "+schema+".few (tw varchar(20) COLLATE Chinese_Taiwan_Stroke_CI_AS)",
		"GRANT INSERT ON "+schema+".many TO dbselect_plain", "GRANT INSERT ON "+schema+".few TO dbselect_plain")
	plain := openAs(t, url, "dbselect_plain")
	begin := func(name string, columns []string) engine.Import {
		t.Helper()
		imp, err := plain.BeginImport(t.Context(), schema, name, columns)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(imp.Rollback)
		return imp
	}

	many, rows := begin("many", names), make([]*dbselectv1.Row, stageFrom)
	for i := range rows {
		rows[i] = dbselectv1.Row_builder{Cells: whole}.Build()
	}
	for range 2 {
		if err := many.Insert(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
	}
	// An open import holds up nobody who lists the tables of tempdb, or the space they take.
	if n := one(t, db, "SET LOCK_TIMEOUT 2000; SELECT COUNT(*) FROM tempdb.sys.tables t JOIN tempdb.sys.partitions p ON p.object_id = t.object_id WHERE t.name LIKE '"+stageTable+"[_]%'"); n == "0" {
		t.Error("the rows were not staged")
	}
	if err := many.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := one(t, db, "SELECT COUNT(*) FROM "+schema+".many WHERE v249 = REPLICATE(NCHAR(233), 20)"); n != fmt.Sprint(2*stageFrom) {
		t.Errorf("%s rows are kept", n)
	}

	few := begin("few", []string{"tw"})
	row := func(text string) *dbselectv1.Row {
		return dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build()
	}
	if err := few.Insert(t.Context(), []*dbselectv1.Row{row("臺灣"), row("中文")}); err != nil {
		t.Fatal(err)
	}
	var refused *engine.RowError
	if err := few.Insert(t.Context(), []*dbselectv1.Row{row("臺灣"), row("한국")}); !errors.As(err, &refused) || refused.Row != 4 {
		t.Errorf("text that the code page lacks says %v", err)
	}
}

// stageSmall is a request of too few rows to be staged.
const stageSmall = 65

// loadedAs is a value as a load is given it.
func loadedAs(t *testing.T, c engine.DataColumn, text string) []byte {
	t.Helper()
	switch c.Type.Kind {
	case engine.KindBytes:
		raw, err := hex.DecodeString(strings.TrimPrefix(text, `\x`))
		if err != nil {
			t.Fatal(err)
		}
		return raw
	case engine.KindBool:
		return []byte(map[string]string{"1": "true", "0": "false"}[text])
	}
	return []byte(text)
}
