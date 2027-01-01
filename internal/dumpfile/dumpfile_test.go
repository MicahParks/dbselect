package dumpfile

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

const pgHead = "--\n-- PostgreSQL database dump\n--\n\nSET standard_conforming_strings = on;\nSELECT pg_catalog.set_config('search_path', '', false);\n\n"
const pgTail = "\n--\n-- PostgreSQL database dump complete\n--\n\n"
const myHead = "-- MySQL dump 10.13  Distrib 8.4.0, for Linux (x86_64)\n--\n-- Host: localhost    Database: shop\n-- ------------------------------------------------------\n/*!50503 SET NAMES utf8mb4 */;\n"
const myTail = "\n-- Dump completed on 2026-01-01  0:00:00\n"

func dumpOf(t testing.TB, name string, content []byte) *Dump {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(d.Close)
	return d
}

// ended waits for the read through the file.
func ended(t testing.TB, d *Dump) Status {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for n := 0; ; {
		more, err := d.Grown(ctx, n)
		if err != nil {
			t.Fatalf("Grown: %v", err)
		}
		if !more {
			if d.members != nil {
				_ = d.wait(ctx, func() (bool, error) { return d.state != Reading, nil })
			}
			return d.Status()
		}
		n = len(d.Tables())
	}
}

// texts are a table's rows, NULL for no value and - for one that is not in the dump.
func texts(t testing.TB, table *Table) ([]string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	ready := table.Ready(ctx)
	rows, err := table.Rows(ctx, 0)
	if err != nil {
		return nil, errors.Join(ready, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next(ctx) {
		var row []string
		for _, v := range append(slices.Clone(rows.Values()), rows.Extra()...) {
			switch v.Kind {
			case Null:
				row = append(row, "NULL")
			case Absent:
				row = append(row, "-")
			case Bytes:
				row = append(row, fmt.Sprintf("x%x", v.Data))
			default:
				row = append(row, string(v.Data))
			}
		}
		out = append(out, strings.Join(row, "|"))
	}
	return out, errors.Join(ready, rows.Err())
}

func TestRows(t *testing.T) {
	for name, test := range map[string]struct {
		dump string
		want []string
	}{
		"copy": {
			pgHead + "CREATE TABLE a.t (\n    id integer NOT NULL,\n    v text\n);\n\nCOPY a.t (id, v) FROM stdin;\n1\ta\\tb\\\\c\\n\n2\t\\N\n3\t\n4\t\\\\.\n5\tINSERT INTO x VALUES (1);\n\\.\n\n" + pgTail,
			[]string{"1|a\tb\\c\n", "2|NULL", "3|", "4|\\.", "5|INSERT INTO x VALUES (1);"},
		},
		"copy with Windows's line ends": {
			strings.ReplaceAll(pgHead+"CREATE TABLE a.t (\n    id integer,\n    v text\n);\n\nCOPY a.t (id, v) FROM stdin;\n1\tx\n2\t\\r\n\\.\n\n"+pgTail, "\n", "\r\n"),
			[]string{"1|x", "2|\r"},
		},
		"inserts": {
			pgHead + "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n\nINSERT INTO a.t VALUES (1, 'it''s; \\');\nINSERT INTO a.t VALUES (2, NULL);\nINSERT INTO a.t VALUES (3, 'a\n-- b\n''),(''');\nINSERT INTO a.t VALUES (4, E'x\\ty');\n" + pgTail,
			[]string{"1|it's; \\", "2|NULL", "3|a\n-- b\n'),('", "4|x\ty"},
		},
		"inserts that name their columns": {
			pgHead + "CREATE TABLE a.t (\n    id integer,\n    v text,\n    w integer GENERATED ALWAYS AS ((id * 2)) STORED\n);\n\nINSERT INTO a.t (v, id) VALUES ('x', -1.5);\nINSERT INTO a.t VALUES (2, 'y', DEFAULT);\n" + pgTail,
			[]string{"-1.5|x|-", "2|y|-"},
		},
		"several rows, and what follows them": {
			pgHead + "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n\nINSERT INTO a.t VALUES\n\t(1, 'x'),\n\t(2, 'y') ON CONFLICT DO NOTHING;\nINSERT INTO a.t VALUES (3, 'z');\n" + pgTail,
			[]string{"1|x", "2|y", "3|z"},
		},
		"no column": {
			pgHead + "CREATE TABLE a.t (\n);\n\nCOPY a.t  FROM stdin;\n\n\n\\.\n\n" + pgTail,
			[]string{"", ""},
		},
		"MySQL": {
			myHead + "CREATE TABLE `t` (\n  `id` int NOT NULL,\n  `v` blob,\n  PRIMARY KEY (`id`)\n) ENGINE=InnoDB;\nINSERT INTO `t` VALUES (1,'a\\'b\\\\'),(2,_binary 'x\\0'),(3,0x4142),(4,NULL),(5,'don''t; -- no\\Z');\n" + myTail,
			[]string{"1|a'b\\", "2|x7800", "3|x4142", "4|NULL", "5|don't; -- no\x1a"},
		},
		"MySQL with no backslash escapes": {
			myHead + "/*!40101 SET SQL_MODE='NO_BACKSLASH_ESCAPES' */;\nCREATE TABLE `t` (\n  `v` text\n);\nINSERT INTO `t` VALUES ('a\\'),('b');\n" + myTail,
			[]string{"a\\", "b"},
		},
		"Shift JIS, a letter of which ends as a backslash does": {
			pgHead + "SET client_encoding = 'SJIS';\nCREATE TABLE a.t (\n    v text,\n    w text\n);\n\nCOPY a.t (v, w) FROM stdin;\n\x95\x5c\tn\n\\.\n\n" + pgTail,
			[]string{"表|n"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := dumpOf(t, "a.sql", []byte(test.dump))
			if s := ended(t, d); s.State != Whole || len(s.Tables) != 1 || s.Counts[Statement] != 0 || s.Counts[OddRow] != 0 {
				t.Fatalf("state %d, %v, %d tables, %v", s.State, s.Err, len(s.Tables), s.Counts)
			}
			got, err := texts(t, d.Tables()[0])
			if err != nil || !slices.Equal(got, test.want) {
				t.Errorf("%v\ngot  %q\nwant %q", err, got, test.want)
			}
		})
	}
}

// A row is read from wherever a page begins, compressed or not, in a table far longer than one place in the file.
func TestPages(t *testing.T) {
	const count = 90_000
	for _, style := range []string{"copy", "insert", "rows"} {
		var b bytes.Buffer
		b.WriteString(pgHead + "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n\n")
		row := func(i int) string { return strings.Repeat("v", i%97) }
		switch style {
		case "copy":
			b.WriteString("COPY a.t (id, v) FROM stdin;\n")
			for i := range count {
				fmt.Fprintf(&b, "%d\t%s\n", i, row(i))
			}
			b.WriteString("\\.\n\n")
		case "insert":
			for i := range count {
				fmt.Fprintf(&b, "INSERT INTO a.t VALUES (%d, '%s');\n", i, row(i))
			}
		case "rows":
			for i := range count {
				if i%5000 == 0 {
					b.WriteString("INSERT INTO a.t VALUES\n")
				}
				end := ","
				if i%5000 == 4999 || i == count-1 {
					end = ";"
				}
				fmt.Fprintf(&b, "\t(%d, '%s')%s\n", i, row(i), end)
			}
		}
		b.WriteString(pgTail)
		var gz bytes.Buffer
		z := gzip.NewWriter(&gz)
		_, _ = z.Write(b.Bytes())
		_ = z.Close()
		zs, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		for name, content := range map[string][]byte{"a.sql": b.Bytes(), "a.sql.gz": gz.Bytes(), "a.sql.zst": zs.EncodeAll(b.Bytes(), nil)} {
			t.Run(style+" "+name, func(t *testing.T) {
				d := dumpOf(t, name, content)
				table := d.Tables
				ended(t, d)
				one := table()[0]
				if n := one.Status().Rows; n != count {
					t.Fatalf("%d rows", n)
				}
				for _, from := range []int64{0, 1, 7, 4999, 5000, 40_000, 40_100, 39_000, count - 3, count} {
					rows, err := one.Rows(t.Context(), from)
					if err != nil {
						t.Fatalf("from %d: %v", from, err)
					}
					n := from
					for ; n < min(from+100, count) && rows.Next(t.Context()); n++ {
						if got := string(rows.Values()[0].Data); got != fmt.Sprint(n) || string(rows.Values()[1].Data) != row(int(n)) || rows.Number() != n+1 {
							t.Fatalf("row %d is %q, number %d", n, rows.Values(), rows.Number())
						}
					}
					if rows.Err() != nil || n != min(from+100, count) {
						t.Fatalf("from %d: ended at %d: %v", from, n, rows.Err())
					}
					rows.Close()
				}
			})
		}
	}
}

func TestSecrets(t *testing.T) {
	const secret = "hunter2"
	for name, dump := range map[string]string{
		"role":                 pgHead + "CREATE TABLE a.t (id integer);\nCREATE ROLE ann;\nALTER ROLE ann WITH LOGIN PASSWORD 'SCRAM-hunter2';\n" + pgTail,
		"user mapping":         pgHead + "CREATE TABLE a.t (id integer);\nCREATE USER MAPPING FOR ann SERVER far OPTIONS (\n    password 'hunter2',\n    \"user\" 'ann'\n);\n" + pgTail,
		"subscription":         pgHead + "CREATE TABLE a.t (id integer);\nCREATE SUBSCRIPTION s CONNECTION 'host=x password=hunter2' PUBLICATION p WITH (connect = false);\n" + pgTail,
		"escaped string":       pgHead + "CREATE TABLE a.t (id integer);\nCREATE SUBSCRIPTION s CONNECTION E'host=x password=\\'hunter2\\'' PUBLICATION p;\n" + pgTail,
		"dollar quoted":        pgHead + "CREATE TABLE a.t (id integer);\nCREATE USER MAPPING FOR ann SERVER far OPTIONS (password $$hunter2$$);\n" + pgTail,
		"MySQL user":           myHead + "CREATE TABLE `t` (`id` int);\nCREATE USER `ann`@`%` IDENTIFIED WITH 'x' AS 'hunter2';\nGRANT ALL ON *.* TO `ann`@`%` IDENTIFIED BY PASSWORD 'hunter2';\nSET PASSWORD FOR ann = 'hunter2';\n" + myTail,
		"MySQL replica":        myHead + "CREATE TABLE `t` (`id` int);\nCHANGE MASTER TO MASTER_HOST='x', MASTER_PASSWORD='hunter2';\n" + myTail,
		"MySQL server":         myHead + "CREATE TABLE `t` (`id` int);\nCREATE SERVER s FOREIGN DATA WRAPPER mysql OPTIONS (USER 'a', PASSWORD 'hunter2');\n" + myTail,
		"psql's connect":       pgHead + "CREATE TABLE a.t (id integer);\n\\connect postgresql://ann:hunter2@host/db\n\\connect \"dbname=x password=hunter2\"\nCREATE ROLE b PASSWORD 'x';\n" + pgTail,
		"MySQL's own table":    myHead + "USE `mysql`;\nCREATE TABLE `user` (`Host` char(3), `User` char(3), `authentication_string` text);\nINSERT INTO `user` VALUES ('a','b','hunter2'),('a','b','c','hunter2');\n" + myTail,
		"a database's setting": pgHead + "CREATE TABLE a.t (id integer);\nALTER DATABASE x SET \"app.settings.jwt_secret\" TO 'hunter2';\nALTER DATABASE x SET app.secret_key_v2 = E'it''s hunter2';\n" + pgTail,
		"a role's setting":     pgHead + "CREATE TABLE a.t (id integer);\nALTER ROLE ann IN DATABASE x SET \"pgrst.jwt_secret\" TO 'hunter2';\n" + pgTail,
		"a session's setting":  pgHead + "CREATE TABLE a.t (id integer);\nSELECT pg_catalog.set_config('app.password', 'hunter2', false);\nSET app.api_key = 'hunter2';\n" + pgTail,
		"a trigger's header":   pgHead + "CREATE TABLE a.t (id integer);\nCREATE TRIGGER h AFTER INSERT ON a.t FOR EACH ROW EXECUTE FUNCTION f.http_request('https://x.co/f', 'POST', '{\"Content-type\":\"application/json\",\"Authorization\":\"Bearer hunter2hunter2\"}', '{}', '1000');\n" + pgTail,
		"a routine's headers":  pgHead + "CREATE TABLE a.t (id integer);\nCREATE FUNCTION a.h() RETURNS void LANGUAGE sql AS $$ select net.http_post('https://x', headers := '{\"apikey\": \"hunter2\", \"Authorization\": \"Basic hunter2hunter2\"}'::jsonb || jsonb_build_object('Authorization', 'hunter2', 'x-api-key', 'hunter2')) $$;\n" + pgTail,
		"comments":             pgHead + "CREATE TABLE a.t (id integer);\nCOMMENT ON TABLE a.t IS 'password: hunter2';\nCOMMENT ON COLUMN a.t.id IS 'see https://ann:hunter2@host/';\n" + pgTail,
		"MySQL's comments":     myHead + "CREATE TABLE `t` (`id` int COMMENT 'token=hunter2') COMMENT='password: hunter2';\n" + myTail,
		"cut":                  pgHead + "CREATE TABLE a.t (id integer);\nALTER ROLE ann WITH PASSWORD 'hunter2",
	} {
		t.Run(name, func(t *testing.T) {
			d := dumpOf(t, "a.sql", []byte(dump))
			s := ended(t, d)
			var shown strings.Builder
			fmt.Fprintln(&shown, s.Err)
			for kind := range itemKinds {
				for _, i := range d.Items(ItemKind(kind)) {
					fmt.Fprintln(&shown, i.Title, i.Text)
				}
			}
			for _, o := range d.Objects() {
				fmt.Fprintln(&shown, o.Definition())
			}
			for _, table := range d.Tables() {
				fmt.Fprintln(&shown, table.Definition(), table.Comment(), table.ColumnsNow(), table.Database, d.Status().Database)
				rows, _ := texts(t, table)
				fmt.Fprintln(&shown, rows)
			}
			if strings.Contains(shown.String(), secret) {
				t.Errorf("the secret is shown:\n%s", &shown)
			}
			if name != "cut" && s.Counts[Secret] == 0 {
				t.Errorf("nothing says that a secret is hidden: %v", s.Counts)
			}
		})
	}
}

// TestClearText keeps what is no secret, and is the same when it is cleared again.
func TestClearText(t *testing.T) {
	const h = Hidden
	for text, want := range map[string]string{
		"SELECT * FROM t WHERE author = 'ann' AND token_type = 'x'": "SELECT * FROM t WHERE author = 'ann' AND token_type = 'x'",
		"password text DEFAULT 'x' NOT NULL":                        "password text DEFAULT 'x' NOT NULL",
		"SET search_path TO 'a'; -- the password":                   "SET search_path TO 'a'; -- the password",
		"see https://host:8080/a@b":                                 "see https://host:8080/a@b",
		"p := 'host=x password=abc'":                                "p := 'host=x password=" + h + "'",
		`{"db_password": "a b", "n": 1}`:                            `{"db_password": ` + h + `, "n": 1}`,
		"redis://:abc@host/0":                                       "redis://:" + h + "@host/0",
		"SET x.auth_url = 'a', x = 'b'":                             "SET x.auth_url = '" + h + "', x = 'b'",
	} {
		got := string(clearText([]byte(text)))
		if got != want {
			t.Errorf("%s is shown as %s, want %s", text, got, want)
		}
		if again := string(clearText([]byte(got))); again != got {
			t.Errorf("%s is then shown as %s", got, again)
		}
	}
}

func TestConnected(t *testing.T) {
	for args, want := range map[string]string{
		"db": "db", "db ann host 5432": "db", `"a ""b"""`: `a "b"`, `-reuse-previous=on "dbname='it\'s = x'"`: "it's = x",
		"postgresql://ann:hunter2@host/prod?sslmode=require": "prod", "postgresql://ann:hunter2@host": "", "postgresql://ann:%zz@host/prod": "",
		`"host=db password=hunter2 dbname=x"`: "x", "host=db password=hunter2": "", "": "",
	} {
		if got := connected(args); got != want {
			t.Errorf("%s connects to %q, want %q", args, got, want)
		}
	}
}

// heap runs the read of a hostile file, and fails where it held more than most.
func heap(t *testing.T, most uint64, read func()) {
	t.Helper()
	runtime.GC()
	var before runtime.MemStats
	runtime.ReadMemStats(&before)
	done := make(chan uint64)
	stop := make(chan struct{})
	go func() {
		var peak uint64
		for {
			var now runtime.MemStats
			runtime.ReadMemStats(&now)
			peak = max(peak, now.HeapAlloc)
			select {
			case <-stop:
				done <- peak
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
	}()
	read()
	close(stop)
	if peak := <-done; peak > before.HeapAlloc+most {
		t.Errorf("held %d MB", (peak-before.HeapAlloc)>>20)
	}
}

func TestHostile(t *testing.T) {
	rows, free := longestRow, freeUnpacked
	longestRow, freeUnpacked = 4<<20, 64<<20
	t.Cleanup(func() { longestRow, freeUnpacked = rows, free })
	table := pgHead + "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n\nCREATE TABLE a.after (\n    id integer\n);\n\n"
	after := "COPY a.after (id) FROM stdin;\n1\n\\.\n\n" + pgTail
	bomb := func() []byte {
		var b bytes.Buffer
		z, _ := zstd.NewWriter(&b)
		_, _ = z.Write([]byte(table + "COPY a.t (id, v) FROM stdin;\n"))
		_, _ = z.Write([]byte("1\t"))
		zeros := make([]byte, 1<<20)
		for range 512 {
			_, _ = z.Write(zeros)
		}
		_ = z.Close()
		return b.Bytes()
	}
	for name, test := range map[string]struct {
		dump []byte
		// holds is part of what is said of it, somewhere, and most how much it may hold in memory.
		holds string
		most  uint64
		state State
	}{
		"a long line":                {[]byte(table + "COPY a.t (id, v) FROM stdin;\n1\t" + strings.Repeat("x", 48<<20) + "\n2\ty\n\\.\n\n" + after), "row 1", 96 << 20, Whole},
		"a long value":               {[]byte(table + "INSERT INTO a.t VALUES (1, '" + strings.Repeat("x", 48<<20) + "');\n" + after), "row 1", 96 << 20, Whole},
		"a string with no end":       {[]byte(table + "INSERT INTO a.t VALUES (1, '" + strings.Repeat("x", 48<<20)), "", 96 << 20, Cut},
		"a long statement":           {[]byte(table + "CREATE VIEW a.v AS SELECT '" + strings.Repeat("x", 48<<20) + "';\n" + after), "", 160 << 20, Whole},
		"parentheses in parentheses": {[]byte(table + "CREATE VIEW a.v AS SELECT " + strings.Repeat("(", 8<<20) + "1" + strings.Repeat(")", 8<<20) + ";\n" + after), "", 160 << 20, Whole},
		"parentheses in a row":       {[]byte(table + "INSERT INTO a.t VALUES (1, " + strings.Repeat("(", 3<<20) + strings.Repeat(")", 3<<20) + ");\n" + after), "", 96 << 20, Whole},
		"comments in comments":       {[]byte(table + strings.Repeat("/*", 4<<20) + strings.Repeat("*/", 4<<20) + "\n" + after), "", 96 << 20, Whole},
		"a comment with no end":      {[]byte(table + strings.Repeat("/*", 20<<20)), "", 96 << 20, Cut},
		"too many columns":           {[]byte(pgHead + "CREATE TABLE a.t (" + strings.Repeat("c integer,\n", 200_000) + "d integer);\n" + after), "", 256 << 20, Whole},
		"too many tables": {[]byte(pgHead + func() string {
			var b strings.Builder
			for i := range 60_000 {
				fmt.Fprintf(&b, "CREATE TABLE a.t%d (id integer);\n", i)
			}
			return b.String()
		}() + after), "50000", 256 << 20, Damaged},
		"far more text than its size": {bomb(), "unpacks to more", 160 << 20, Damaged},
		"names of no end":             {[]byte(table + "CREATE TABLE \"" + strings.Repeat("n", 40<<20) + "\" (id integer);\n" + after), "", 200 << 20, Whole},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.sql")
			if err := os.WriteFile(path, test.dump, 0o600); err != nil {
				t.Fatal(err)
			}
			heap(t, test.most, func() {
				d, err := Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				s := ended(t, d)
				if s.State != test.state {
					t.Errorf("the state is %d, want %d: %v", s.State, test.state, s.Err)
				}
				said := fmt.Sprint(s.Err)
				for _, table := range d.Tables()[:min(len(d.Tables()), 5)] {
					got, err := texts(t, table)
					said += fmt.Sprintln(table.Name, err, table.Status().Err)
					if table.Name == "after" && test.state == Whole && (err != nil || !slices.Equal(got, []string{"1"})) {
						t.Errorf("the table after it holds %q: %v", got, err)
					}
				}
				if !strings.Contains(said, test.holds) {
					t.Errorf("%q is said nowhere: %.300s", test.holds, said)
				}
			})
		})
	}
}

// lz4Frame packs content in blocks that hold it as it is, each with its checksum.
func lz4Frame(content []byte) []byte {
	header := []byte{0x60 | 0x10 | 0x04, 0x40}
	var sum xxh32
	sum.reset()
	sum.write(header)
	out := binary.LittleEndian.AppendUint32(nil, lz4Magic)
	out = append(append(out, header...), byte(sum.sum()>>8))
	for part := range slices.Chunk(content, 1<<16) {
		out = binary.LittleEndian.AppendUint32(out, uint32(len(part))|1<<31)
		out = append(out, part...)
		sum.reset()
		sum.write(part)
		out = binary.LittleEndian.AppendUint32(out, sum.sum())
	}
	out = binary.LittleEndian.AppendUint32(out, 0)
	sum.reset()
	sum.write(content)
	return binary.LittleEndian.AppendUint32(out, sum.sum())
}

// archiveHead begins a custom archive of version 1.16, up to how many entries its list holds.
func archiveHead(how byte, entries int32) []byte {
	b := append([]byte(archiveMagic), 1, 16, 0, 4, 8, 1, how)
	for range 7 {
		b = archiveNumber(b, 1)
	}
	for _, s := range []string{"shop", "18.1", "18.1"} {
		b = archiveText(b, s)
	}
	return archiveNumber(b, entries)
}

func archiveNumber(b []byte, n int32) []byte {
	sign := byte(0)
	if n < 0 {
		sign, n = 1, -n
	}
	return binary.LittleEndian.AppendUint32(append(b, sign), uint32(n))
}

func archiveText(b []byte, s string) []byte { return append(archiveNumber(b, int32(len(s))), s...) }

// archiveEntry is one of the list's, its rows in the file's only block, whose place is told by no one.
func archiveEntry(b []byte, id int32, what, sql, copied string, rows bool) []byte {
	b = archiveNumber(b, id)
	flag, dumped := byte(3), int32(0)
	if rows {
		flag, dumped = 1, 1
	}
	b = archiveNumber(b, dumped)
	for _, s := range []string{"0", "0", "t", what} {
		b = archiveText(b, s)
	}
	b = archiveNumber(b, 2)
	for _, s := range []string{sql, "", copied, "a", "", ""} {
		b = archiveText(b, s)
	}
	b = archiveNumber(b, 'r')
	for _, s := range []string{"ann", "false"} {
		b = archiveText(b, s)
	}
	return append(append(archiveNumber(b, -1), flag), make([]byte, 8)...)
}

func archiveOf(how byte, packed []byte) []byte {
	b := archiveEntry(archiveHead(how, 2), 1, "TABLE", "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n", "", false)
	b = archiveEntry(b, 2, "TABLE DATA", "", "COPY a.t (id, v) FROM stdin;\n", true)
	b = archiveNumber(append(b, dataBlock), 2)
	return archiveNumber(append(archiveNumber(b, int32(len(packed))), packed...), 0)
}

// pg_dump of 16 and later writes its list a second time, after the rows, into a file that the shell opened for it.
func TestArchiveListedAgain(t *testing.T) {
	file := archiveOf(0, []byte("1\tx\n2\ty\n\\.\n\n\n"))
	head := len(archiveHead(0, 2)) - 5
	entries := archiveEntry(nil, 1, "TABLE", "CREATE TABLE a.t (\n    id integer,\n    v text\n);\n", "", false)
	entries = archiveEntry(entries, 2, "TABLE DATA", "", "COPY a.t (id, v) FROM stdin;\n", true)
	list := slices.Clone(file[head : head+5+len(entries)])
	placed := slices.Clone(list)
	placed[len(placed)-9] = placeSet
	binary.LittleEndian.PutUint64(placed[len(placed)-8:], uint64(head+len(list)))
	other := slices.Clone(placed)
	other[5+1] = 7
	for name, test := range map[string]struct {
		after []byte
		state State
	}{
		"nothing":           {nil, Whole},
		"the list":          {placed, Whole},
		"the list, cut":     {placed[:len(placed)-20], Cut},
		"the list and more": {append(slices.Clone(placed), 0), Damaged},
		"another list":      {other, Damaged},
		"zeros":             {make([]byte, 100), Damaged},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.dump")
			if err := os.WriteFile(path, append(slices.Clone(file), test.after...), 0o600); err != nil {
				t.Fatal(err)
			}
			d, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer d.Close()
			_ = d.wait(t.Context(), func() (bool, error) { return d.state != Reading, nil })
			if s := d.Status(); s.State != test.state {
				t.Errorf("it is %v, %v", s.State, s.Err)
			}
			if got, err := texts(t, d.Tables()[0]); err != nil || !slices.Equal(got, []string{"1|x", "2|y"}) {
				t.Errorf("it holds %q, %v", got, err)
			}
		})
	}
}

func TestHostileArchives(t *testing.T) {
	free := freeUnpacked
	freeUnpacked = 16 << 20
	t.Cleanup(func() { freeUnpacked = free })
	zs := func(content []byte, window int) []byte {
		var b bytes.Buffer
		z, err := zstd.NewWriter(&b, zstd.WithWindowSize(window))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = z.Write(content)
		_ = z.Close()
		return b.Bytes()
	}
	rows := []byte("1\tx\n2\ty\n\\.\n\n\n")
	broken := zs(rows, 1<<20)
	broken[len(broken)-6] ^= 0xff
	for name, test := range map[string]struct {
		file []byte
		// refused is what opening it says, and failed what its table does. Its rows are right where neither is there.
		refused, failed string
	}{
		"none":                       {file: archiveOf(0, rows)},
		"LZ4":                        {file: archiveOf(2, lz4Frame(rows))},
		"zstd":                       {file: archiveOf(3, zs(rows, 1<<20))},
		"more entries than it holds": {file: archiveHead(0, maxEntries), refused: "cut short"},
		"entries beyond the cap":     {file: archiveHead(0, 1<<31-1), refused: "damaged"},
		"entries below none":         {file: archiveHead(0, -5), refused: "damaged"},
		"a text of 1 GB":             {file: append(archiveNumber(archiveNumber(archiveHead(0, 1), 1), 0), 0, 0, 0, 0, 0x40), refused: "longer than dbSelect holds"},
		"a text past the file's end": {file: append(archiveNumber(archiveNumber(archiveHead(0, 1), 1), 0), 0, 0, 0, 0x10, 0), refused: "cut short"},
		"a window of 1 GB":           {file: archiveOf(3, append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0x00, 20 << 3}, zs(rows, 1<<20)[6:]...)), failed: "zstd"},
		"rows damaged":               {file: archiveOf(3, broken), failed: "zstd"},
		"LZ4 damaged":                {file: archiveOf(2, append(lz4Frame(rows)[:20], make([]byte, 40)...)), failed: "lz4"},
		"far more than its size":     {file: archiveOf(3, zs(append([]byte("1\t"), make([]byte, 1<<29)...), 1<<20)), failed: "more than dbSelect will read"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.dump")
			if err := os.WriteFile(path, test.file, 0o600); err != nil {
				t.Fatal(err)
			}
			heap(t, 128<<20, func() {
				d, err := Open(path)
				if test.refused != "" {
					if err == nil || !strings.Contains(err.Error(), test.refused) {
						t.Errorf("it is refused by %v", err)
					}
				}
				if err != nil {
					if test.refused == "" {
						t.Errorf("it is refused: %v", err)
					}
					return
				}
				defer d.Close()
				ended(t, d)
				got, err := texts(t, d.Tables()[0])
				if test.failed == "" && (err != nil || !slices.Equal(got, []string{"1|x", "2|y"})) {
					t.Errorf("it holds %q, %v", got, err)
				}
				if test.failed != "" && (err == nil || !strings.Contains(err.Error(), test.failed)) {
					t.Errorf("its rows fail with %v", err)
				}
			})
		})
	}
}

// A file is known by its compression whatever its first bytes are, and one padded with zeros is whole.
func TestPackedFiles(t *testing.T) {
	closePoints(t)
	content := numbered(30_000)
	zst := packings["zstd"]
	for name, packed := range map[string][]byte{
		"gzip, with a header's every field": packings["gzip"].pack(t, content, 1<<8|3),
		"gzip, padded":                      packings["gzip"].pack(t, content, 1<<9|3),
		"gzip, of many parts":               packings["gzip"].pack(t, content, 3<<4|9),
		"zstd":                              zst.pack(t, content, 6<<2),
		"zstd, after a frame to pass over":  zst.pack(t, content, 1<<10|3<<6|6<<2),
		"LZ4":                               lz4Packed(content, true),
	} {
		t.Run(name, func(t *testing.T) {
			d := dumpOf(t, "a.sql", packed)
			if s := ended(t, d); s.State != Whole || len(d.Tables()) != 1 || s.Err != nil {
				t.Fatalf("the state is %d, with %d tables: %v", s.State, len(d.Tables()), s.Err)
			}
			pageOf(t, d.Tables()[0], 29_990, 10)
			samePages(t, d.Tables()[0], 1000)
		})
	}
}
