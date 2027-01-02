package across

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/files"
)

// opened opens files that another program wrote.
func opened(t testing.TB, paths ...string) engine.DB {
	t.Helper()
	var of []*dbselectv1.DataFile
	for _, path := range paths {
		of = append(of, dbselectv1.DataFile_builder{Path: &path}.Build())
	}
	db, err := (files.Driver{}).Open(t.Context(), engine.Params{Engine: dbselectv1.Engine_ENGINE_FILES, Files: of})
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func mysqlDump(t testing.TB, statements string) engine.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "dump.sql")
	if err := os.WriteFile(path, []byte("-- MySQL dump 10.13  Distrib 8.4.13, for Linux (x86_64)\n--\n-- Host: localhost    Database: shop\n-- ------------------------------------------------------\n-- Server version\t8.4.13\n\nUSE `shop`;\n\n"+statements), 0o600); err != nil {
		t.Fatal(err)
	}
	return opened(t, path)
}

// A value of a dump is equal to the one its server gives, whichever of the two is on the left.
func TestWrittenValues(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "pg", dump(t, "CREATE TABLE public.t (id integer, c character(5), r real, at timestamp with time zone, tm time without time zone);\n\nCOPY public.t (id, c, r, at, tm) FROM stdin;\n"+
		"1\ta    \t0.1\t2026-02-01 11:00:00+02\t10:00:00.5\n\\.\n"))
	c.add(t, "odd", dump(t, "CREATE TABLE public.t (id integer, f double precision, i interval, z time(3) with time zone);\n\nCOPY public.t (id, f, i, z) FROM stdin;\n"+
		"1\tInfinity\t1 day\t10:00:00+02\n2\tNaN\t2 days\t11:00:00+02\n\\.\n"))
	c.add(t, "my", mysqlDump(t, "CREATE TABLE `t` (\n  `id` int NOT NULL,\n  `b` bit(10) DEFAULT NULL,\n  `b64` bit(64) DEFAULT NULL,\n  `f` float DEFAULT NULL,\n  `tm` time(1) DEFAULT NULL\n) ENGINE=InnoDB;\n\nINSERT INTO `t` VALUES (1,0x0201,0xFFFFFFFFFFFFFFFF,0.1,'10:00:00.5');\n\n-- Dump completed on 2026-02-01 10:00:00\n"))
	// A server's values, as they come from one.
	c.add(t, "live", lite(t, "CREATE TABLE t (c TEXT, r REAL, at TEXT, tm TEXT, b INTEGER)", "INSERT INTO t VALUES ('a', 0.10000000149011612, '2026-02-01 09:00:00Z', '10:00:00.500', 513)", "CREATE TABLE odd (f REAL)", "INSERT INTO odd VALUES (9e999)"))
	for sql, row := range map[string]string{
		"SELECT p.c = l.c, l.c = p.c, length(p.c) FROM pg.t p, live.t l":      "1|1|1",
		"SELECT p.r = l.r, l.r = p.r FROM pg.t p, live.t l":                   "1|1",
		"SELECT p.at = l.at, l.at = p.at, p.at FROM pg.t p, live.t l":         "1|1|2026-02-01 09:00:00Z",
		"SELECT p.tm = m.tm, m.tm = p.tm FROM pg.t p, my.t m":                 "1|1",
		"SELECT p.tm = l.tm, m.tm = l.tm FROM pg.t p, my.t m, live.t l":       "1|1",
		"SELECT m.b, m.b = l.b, l.b = m.b, typeof(m.b) FROM my.t m, live.t l": "513|1|1|integer",
		"SELECT m.f = l.r FROM my.t m, live.t l":                              "1",
		"SELECT o.id, o.f = l.f FROM odd.t o, live.odd l WHERE o.id = 1":      "1|1",
		"SELECT id FROM odd.t WHERE i = '2 days' AND z = '11:00:00+02'":       "2",
		`SELECT "b64.text" FROM my.t`:                                         "18446744073709551615",
	} {
		want(t, c, sql, row)
	}
}

// NaN is no number of SQLite's, which would sort it after every one as the text it is.
func TestNotANumber(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", dump(t, "CREATE TABLE public.t (id integer, f double precision);\n\nCOPY public.t (id, f) FROM stdin;\n1\tNaN\n2\t3\n\\.\n"))
	if out, err := ask(t, c, "SELECT id FROM a.t WHERE f > 5"); err == nil || !strings.Contains(err.Error(), "a.t.f holds NaN, which SQLite has no number for") {
		t.Errorf("%q, %v", out.rows, err)
	}
	want(t, c, `SELECT "f.text" FROM a.t`, "NaN", "3")
}

func TestBackup(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "bak", opened(t, "../files/testdata/shop.bak"))
	out, err := ask(t, c, "SELECT count(*) FROM bak.sales.customers a JOIN bak.sales.customers b ON a.id = b.id")
	if err != nil || out.rows[0] == "0" {
		t.Errorf("a backup's table: %v, %v", out.rows, err)
	}
	if _, err := ask(t, c, "SELECT * FROM bak.sales.open_orders"); err == nil || !strings.Contains(err.Error(), "open_orders is a view") {
		t.Errorf("a backup's view: %v", err)
	}
}

// SQLite answers a comparison of two kinds, and nobody asked for its answer.
func TestKindsApart(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", dump(t, "CREATE TABLE public.t (id integer, flag boolean, d date, at timestamp, tm time, u uuid, name text);\n\nCOPY public.t (id, flag, d, at, tm, u, name) FROM stdin;\n"+
		"1\tt\t2026-02-01\t2026-02-01 10:00:00\t10:30:00\t6f9619ff-8b86-d011-b42d-00c04fc964ff\tx\n\\.\n"))
	c.add(t, "b", csv(t, map[string]string{"sales.csv": "id,amount,yes\n1,\"1,234.50\",t\n2,900.00,f\n3,10.00,t\n"}))
	for sql, refused := range map[string]string{
		"SELECT * FROM a.t WHERE flag = 't'":                 "a.t.flag is true or false, and is compared with 't'",
		"SELECT * FROM a.t WHERE flag <> 't'":                "a.t.flag is true or false, and is compared with 't'",
		"SELECT * FROM a.t WHERE id > 'x'":                   "a.t.id is a number, and is compared with the text 'x'",
		"SELECT * FROM a.t WHERE d > 20260101":               "a.t.d is a date or a time, and is compared with 20260101",
		"SELECT * FROM a.t WHERE at > '10:30'":               "a.t.at is a date or a time, and is compared with '10:30'",
		"SELECT * FROM a.t WHERE tm > '2026-01-01'":          "a.t.tm is a time of day, and is compared with '2026-01-01'",
		"SELECT * FROM a.t WHERE u > 5":                      "a.t.u is a UUID, and is compared with 5",
		"SELECT * FROM b.sales WHERE amount > 100":           "amount is text, and every text is more than the number 100",
		"SELECT sum(amount) FROM b.sales":                    "'1,234.50' is no number to add",
		"SELECT avg(amount) OVER (ORDER BY id) FROM b.sales": "'1,234.50' is no number to add",
		"SELECT total(name) FROM a.t":                        "'x' is no number to add",
	} {
		if out, err := ask(t, c, sql); err == nil || !strings.Contains(err.Error(), refused) {
			t.Errorf("%s: %q, %v, want it refused: %s", sql, out.rows, err, refused)
		}
	}
	for sql, row := range map[string]string{
		"SELECT id FROM a.t WHERE flag = true AND flag = 1 AND flag = '1'":                                                             "1",
		"SELECT id FROM a.t WHERE d = '2026-02-01' AND tm = '10:30' AND at > '2026-02-01'":                                             "1",
		"SELECT count(*) FROM b.sales WHERE id <> '' AND amount <> ''":                                                                 "3",
		"SELECT count(*) FROM a.t WHERE at LIKE '2026-02%' AND d GLOB '2026-0*' AND tm LIKE '10:%' AND id LIKE '1%' AND flag LIKE '1'": "1",
		"SELECT count(*) FROM b.sales WHERE amount > '5'":                                                                              "1",
		"SELECT id FROM b.sales WHERE CAST(amount AS REAL) > 100":                                                                      "2",
		"SELECT sum(amount) FROM b.sales WHERE id > 1":                                                                                 "910",
		"SELECT sum(x) FROM (SELECT ' 1.5 ' AS x UNION ALL SELECT 'Infinity')":                                                         "+Inf",
	} {
		if out := want(t, c, sql, row); len(out.notices) > 0 {
			t.Errorf("%s: %q", sql, out.notices)
		}
	}
	c.add(t, "l", lite(t, "CREATE TABLE s (yes TEXT)", "INSERT INTO s VALUES ('t')"))
	// A join of two kinds, or a condition of equality with one, is answered, and said.
	for sql, notice := range map[string]string{
		"SELECT count(*) FROM b.sales s JOIN a.t ON t.flag = s.yes": "is a number, or true or false, which is 1 or 0 here",
		"SELECT count(*) FROM b.sales s JOIN a.t ON t.at = s.id":    "and no value that it was compared with is one",
		"SELECT count(*) FROM a.t CROSS JOIN l.s ON s.yes = t.flag": "l.s.yes is text, and every value that it was compared with is a number",
		"SELECT count(*) FROM b.sales WHERE amount = 900":           "amount is text, and 900 is compared with it as the text '900'",
	} {
		if out := want(t, c, sql, "0"); len(out.notices) != 1 || !strings.Contains(out.notices[0], notice) {
			t.Errorf("%s: %q, want %s", sql, out.notices, notice)
		}
	}
}

// A parameter's value is not known before the statement runs.
func TestParameterKinds(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "b", csv(t, map[string]string{"sales.csv": "id,amount,day\n1,\"1,234.50\",2026-01-01\n2,900.00,2026-01-02\n"}))
	c.add(t, "s", lite(t, "CREATE TABLE x (id INTEGER)"))
	for sql, tt := range map[string]struct {
		kind         dbselectv1.ParameterType
		text, notice string
	}{
		"SELECT count(*) FROM b.sales WHERE day > :v":    {dbselectv1.ParameterType_PARAMETER_TYPE_TEXT, "abc", "b.sales.day is a date or a time, and was compared with a value that is not"},
		"SELECT count(*) FROM b.sales WHERE amount > :v": {dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER, "1000", "b.sales.amount is text, and was compared with a number"},
		"SELECT count(*) FROM b.sales WHERE day = :v":    {dbselectv1.ParameterType_PARAMETER_TYPE_NUMBER, "20260101", "b.sales.day is a date or a time, and no value"},
		"SELECT count(*) FROM b.sales WHERE day <= :v":   {dbselectv1.ParameterType_PARAMETER_TYPE_TEXT, "2026-01-01", ""},
	} {
		out, err := with(t, c, engine.ExecParams{SQL: sql, MaxRows: 10, Parameters: []*dbselectv1.QueryParameter{dbselectv1.QueryParameter_builder{Name: proto.String("v"), Type: tt.kind.Enum(), Text: &tt.text}.Build()}})
		if err != nil || (tt.notice == "") != (len(out.notices) == 0) || !strings.Contains(strings.Join(out.notices, "; "), tt.notice) {
			t.Errorf("%s: %v, %q, %v, want %q", sql, out.rows, out.notices, err, tt.notice)
		}
	}
}

// A virtual table numbers its rows itself, in the order they come.
func TestRowNumbers(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", lite(t, "CREATE TABLE gaps (v TEXT)", "INSERT INTO gaps VALUES ('a'), ('b'), ('c')", "DELETE FROM gaps WHERE v = 'a'", "CREATE TABLE own (rowid INT, v TEXT)", "INSERT INTO own VALUES (77, 'x')"))
	for _, name := range []string{"rowid", "g.oid", "_rowid_", "g.ROWID"} {
		if out, err := ask(t, c, "SELECT "+name+", v FROM a.gaps g"); err == nil || !strings.Contains(err.Error(), "a.gaps has no column rowid") {
			t.Errorf("%s: %q, %v", name, out.rows, err)
		}
	}
	want(t, c, "SELECT rowid, v FROM a.own", "77|x")
	want(t, c, "SELECT count(*), count(v) FROM a.gaps", "2|2")
}

// SQLite keeps NULL in a primary key that is not an integer, in as many rows as there are.
func TestNullKeys(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", lite(t, "CREATE TABLE k (k TEXT PRIMARY KEY, v INT)", "INSERT INTO k VALUES (NULL, 1), (NULL, 2), ('a', 3), ('b', 4)", "CREATE TABLE one (x INT)", "INSERT INTO one VALUES (1), (3), (9)"))
	want(t, c, "SELECT o.x, t.k, t.v FROM a.one o RIGHT JOIN a.k t ON t.v = o.x", "1|NULL|1", "3|a|3", "NULL|NULL|2", "NULL|b|4")
	want(t, c, "SELECT o.x, t.k, t.v FROM a.one o FULL JOIN a.k t ON t.v = o.x", "1|NULL|1", "3|a|3", "9|NULL|NULL", "NULL|NULL|2", "NULL|b|4")
}

// IN goes by the left side's collation, which a text has none of.
func TestAmong(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "a", dump(t, "CREATE TABLE public.t (id integer, u uuid, at timestamp);\n\nCOPY public.t (id, u, at) FROM stdin;\n1\t6f9619ff-8b86-d011-b42d-00c04fc964ff\t2026-02-01 00:00:00\n\\.\n"))
	c.add(t, "b", lite(t, "CREATE TABLE s (n INT, id TEXT, day TEXT)", "INSERT INTO s VALUES (1, '6F9619FF-8B86-D011-B42D-00C04FC964FF', '2026-02-01'), (2, 'x', 'y')"))
	for sql, row := range map[string]string{
		"SELECT n FROM b.s WHERE id IN (SELECT u FROM a.t)":                       "1",
		"SELECT n FROM b.s WHERE s.id NOT IN (SELECT DISTINCT t.u FROM a.t)":      "2",
		"SELECT n FROM b.s WHERE day IN (SELECT at FROM a.t)":                     "1",
		"SELECT n FROM b.s WHERE trim(id) NOT IN (SELECT u FROM a.t)":             "2",
		"SELECT count(*) FROM b.s WHERE (id, n) IN (SELECT u, id FROM a.t)":       "0",
		"SELECT count(*) FROM b.s WHERE id COLLATE BINARY IN (SELECT u FROM a.t)": "0",
		"SELECT count(*) FROM b.s WHERE id COLLATE NOCASE IN (SELECT u FROM a.t)": "1",
	} {
		want(t, c, sql, row)
	}
}

// A number of a file that a 64-bit float does not hold is not one of its neighbours.
func TestLongNumbers(t *testing.T) {
	t.Parallel()
	c := &connections{}
	c.add(t, "files", csv(t, map[string]string{"j.json": `[{"id": 1, "n": 9007199254740993}, {"id": 2, "n": 1.5}]`, "m.csv": "id,n\n1,9007199254740993\n2,1.5\n"}))
	want(t, c, "SELECT n FROM files.j", "9007199254740993", "1.5")
	want(t, c, "SELECT n FROM files.m", "9007199254740993", "1.5")
}
