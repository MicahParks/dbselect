package dumpfile

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// readAll opens a file and reads every row of it. Whatever the file is, a table's rows are as many as it says, or an
// error says why not.
func readAll(t *testing.T, content []byte) {
	path := filepath.Join(t.TempDir(), "a.sql")
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	readPath(t, path)
}

func readPath(t *testing.T, path string) {
	d, err := Open(path)
	if err != nil {
		return
	}
	defer d.Close()
	s := ended(t, d)
	for _, table := range d.Tables() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		ready := table.Ready(ctx)
		if errors.Is(ready, context.DeadlineExceeded) {
			t.Fatalf("%s is never read, state %d", table.Name, s.State)
		}
		n := int64(0)
		rows, err := table.Rows(ctx, 0)
		if err == nil {
			for rows.Next(ctx) {
				n++
			}
			err = rows.Err()
			rows.Close()
		}
		if status := table.Status(); ready == nil && err == nil && n != status.Rows {
			t.Fatalf("%s has %d rows, and says %d", table.Name, n, status.Rows)
		} else if ready == nil && (status.State == TableCut || status.State == TableMissing) {
			t.Fatalf("%s is cut short, and is ready", table.Name)
		}
		_ = table.Definition()
		cancel()
	}
	for _, o := range d.Objects() {
		_ = o.Definition()
	}
}

func FuzzDump(f *testing.F) {
	for _, name := range []string{"small-copy.sql", "small-inserts.sql", "small-rows-per-insert.sql", "small-mysql.sql", "small-mariadb.sql"} {
		content, err := os.ReadFile(filepath.Join("../engine/files/testdata/dumps", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(content)
	}
	f.Add([]byte(pgHead + "CREATE TABLE a.t (id integer);\nCOPY a.t (id) FROM stdin;\n1\n\\.\n" + pgTail))
	f.Add([]byte(pgHead + "INSERT INTO a.t VALUES (1, 'x'), (2, $$y$$);\nCREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1; END;\n" + pgTail))
	f.Add([]byte(myHead + "DELIMITER ;;\nCREATE PROCEDURE `p`() BEGIN SELECT 1; END ;;\nDELIMITER ;\nINSERT INTO `t` (`a`) VALUES (_binary 'x\\0'),(0x41);\n" + myTail))
	f.Fuzz(readAll)
}

func FuzzArchive(f *testing.F) {
	for _, name := range []string{"small-none.dump", "small-gzip.dump", "small-lz4.dump", "small-zstd.dump", "small-pipe.dump"} {
		content, err := os.ReadFile(filepath.Join("../engine/files/testdata/dumps", name))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(content)
	}
	f.Fuzz(func(t *testing.T, content []byte) {
		if !bytes.HasPrefix(content, []byte(archiveMagic)) {
			content = append([]byte(archiveMagic), content...)
		}
		readAll(t, content)
	})
}

var copyEscapes = strings.NewReplacer("\\", "\\\\", "\n", "\\n", "\r", "\\r", "\t", "\\t", "\b", "\\b", "\f", "\\f", "\v", "\\v")
var mysqlEscapes = strings.NewReplacer("\\", "\\\\", "'", "\\'", "\"", "\\\"", "\n", "\\n", "\r", "\\r", "\x00", "\\0", "\x1a", "\\Z")

// FuzzValues writes a row as each tool does, and reads it back.
func FuzzValues(f *testing.F) {
	f.Add("a", "b", true)
	f.Add("\\.", "'); DROP TABLE t; --", false)
	f.Add("\t\n\\N", "it''s \\' $$ /* ", false)
	f.Fuzz(func(t *testing.T, a, b string, null bool) {
		if !utf8.ValidString(a) || !utf8.ValidString(b) {
			t.Skip()
		}
		want := a + "|" + b
		if null {
			want = "NULL|" + b
		}
		value := func(quoted, none string) string {
			if null {
				return none
			}
			return quoted
		}
		if x, y := "'"+mysqlEscapes.Replace(a)+"'", "'"+strings.ReplaceAll(b, "'", "''")+"'"; !strings.Contains(b, "\\") {
			d := dumpOf(t, "my.sql", []byte(myHead+"CREATE TABLE `t` (`a` text, `b` text);\nINSERT INTO `t` VALUES ("+value(x, "NULL")+","+y+"),(1,2);\n"+myTail))
			ended(t, d)
			if got, err := texts(t, d.Tables()[0]); err != nil || !slices.Equal(got, []string{want, "1|2"}) {
				t.Errorf("MySQL: %v\ngot  %q\nwant %q", err, got, want)
			}
		}
		if strings.ContainsRune(a+b, 0) {
			// PostgreSQL's text holds none.
			return
		}
		quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		for style, rows := range map[string]string{
			"copy":   "COPY a.t (a, b) FROM stdin;\n" + value(copyEscapes.Replace(a), "\\N") + "\t" + copyEscapes.Replace(b) + "\n1\t2\n\\.\n",
			"insert": "INSERT INTO a.t VALUES (" + value(quote(a), "NULL") + ", " + quote(b) + ");\nINSERT INTO a.t VALUES (1, 2);\n",
		} {
			d := dumpOf(t, style+".sql", []byte(pgHead+"CREATE TABLE a.t (\n    a text,\n    b text\n);\n\n"+rows+pgTail))
			ended(t, d)
			if got, err := texts(t, d.Tables()[0]); err != nil || !slices.Equal(got, []string{want, "1|2"}) {
				t.Errorf("%s: %v\ngot  %q\nwant %q", style, err, got, want)
			}
		}
	})
}

// FuzzDefinitions reads one statement of either dialect.
func FuzzDefinitions(f *testing.F) {
	for _, s := range []string{
		"CREATE TABLE a.t (id integer DEFAULT nextval('s'::regclass) NOT NULL, v character varying(3)[] COLLATE \"C\", CONSTRAINT c CHECK ((id > 0)), PRIMARY KEY (id)) PARTITION BY RANGE (id)",
		"ALTER TABLE ONLY a.t ADD CONSTRAINT p PRIMARY KEY (id, v)", "ALTER TABLE ONLY a.t ATTACH PARTITION a.u FOR VALUES FROM (1) TO (2)",
		"CREATE TYPE a.e AS ENUM ('x', 'y''z')", "CREATE DOMAIN a.d AS numeric(3,2)", "CREATE VIEW a.v AS SELECT 1", "COMMENT ON COLUMN a.t.id IS 'x'",
		"CREATE FUNCTION a.f(a integer DEFAULT 1) RETURNS text LANGUAGE sql AS $_$ SELECT 1; $_$", "CREATE USER MAPPING FOR x SERVER y OPTIONS (password 'z')",
		"CREATE TABLE `t` (`id` int unsigned NOT NULL AUTO_INCREMENT, `v` enum('a','b''c') DEFAULT 'a' COMMENT 'x', `g` int GENERATED ALWAYS AS (`id` + 1) VIRTUAL, PRIMARY KEY (`id`), KEY `k` (`v`(3))) ENGINE=InnoDB COMMENT='y'",
	} {
		f.Add(s, false)
		f.Add(s, true)
	}
	f.Fuzz(func(t *testing.T, statement string, my bool) {
		if my {
			readAll(t, []byte(myHead+statement+";\nINSERT INTO `t` VALUES (1,2,3);\n"+myTail))
			return
		}
		readAll(t, []byte(pgHead+statement+";\nINSERT INTO a.t VALUES (1, 2);\n"+pgTail))
	})
}

func FuzzLZ4(f *testing.F) {
	f.Add([]byte("x"), true)
	f.Add(bytes.Repeat([]byte("xyz"), 50_000), true)
	f.Add([]byte{0x1f, 'a', 1, 0, 0, 0x50, 'b', 'b', 'b', 'b', 'b'}, false)
	f.Fuzz(func(t *testing.T, content []byte, whole bool) {
		if whole {
			got, err := io.ReadAll(newLZ4(bytes.NewReader(lz4Frame(content)), nil, nil))
			if err != nil || !bytes.Equal(got, content) {
				t.Fatalf("%d bytes came back as %d: %v", len(content), len(got), err)
			}
			_, _ = io.Copy(io.Discard, io.LimitReader(newLZ4(bytes.NewReader(content), nil, nil), 64<<20))
			return
		}
		if out, err := lz4Block(nil, content, 1<<16); len(out) > 1<<16 {
			t.Fatalf("a block gave %d bytes: %v", len(out), err)
		}
	})
}
