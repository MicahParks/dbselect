package dumpfile

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

// besideList is the list of a folder or a tar: a table a.t for each file, with its rows by COPY, or by INSERT for one
// that begins with +.
func besideList(files ...string) []byte {
	b := archiveHead(0, int32(2*len(files)))
	b[formatAt] = besideFormat
	entry := func(id int32, tag, what, sql, copied, file string) {
		b = archiveNumber(archiveNumber(b, id), 1)
		for _, s := range []string{"0", "0", tag, what} {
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
		b = archiveText(archiveNumber(b, -1), file)
	}
	for i, file := range files {
		name := fmt.Sprintf("t%d", i)
		copied := "COPY a." + name + " (id, v) FROM stdin;\n"
		if strings.HasPrefix(file, "+") {
			file, copied = file[1:], ""
		}
		entry(int32(10*i+1), name, "TABLE", "CREATE TABLE a."+name+" (\n    id integer,\n    v text\n);\n", "", "")
		entry(int32(10*i+2), name, "TABLE DATA", "", copied, file)
	}
	return b
}

type tarFile struct {
	name, text string
	kind       byte
	size       int64
}

// tarOf is a tar of files, one of which may say another size than it has.
func tarOf(t testing.TB, files ...tarFile) []byte {
	var out bytes.Buffer
	for _, f := range files {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		size := int64(len(f.text))
		h := &tar.Header{Name: f.name, Mode: 0o600, Size: size, Typeflag: f.kind, Format: tar.FormatUSTAR}
		if f.kind == 0 {
			h.Typeflag = tar.TypeReg
		} else {
			h.Linkname, h.Size = f.text, 0
		}
		if f.size != 0 {
			h.Size = f.size
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if f.kind == 0 {
			b.WriteString(f.text)
			b.Write(make([]byte, (tarBlock-len(f.text)%tarBlock)%tarBlock))
		}
		out.Write(b.Bytes())
	}
	return append(out.Bytes(), make([]byte, 2*tarBlock)...)
}

func gz(text string) string {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	_, _ = w.Write([]byte(text))
	_ = w.Close()
	return b.String()
}

const (
	copiedRows   = "1\tx\n2\ty\n\\.\n\n\n"
	insertedRows = "INSERT INTO a.t1 VALUES (1, 'x');\nINSERT INTO a.t1 VALUES (2, 'y');\n\n\n"
)

func folderOf(t testing.TB, files map[string]string) string {
	path := t.TempDir()
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(path, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return path
}

func TestFolders(t *testing.T) {
	z, _ := zstd.NewWriter(nil)
	zs := string(z.EncodeAll([]byte(copiedRows), nil))
	list := string(besideList("1.dat", "+2.dat"))
	rows := []string{"1|x", "2|y"}
	for name, test := range map[string]struct {
		files map[string]string
		state State
		// tables are each one's state, and failed what its rows are refused with.
		tables []TableState
		failed []string
	}{
		"plain":            {files: map[string]string{"toc.dat": list, "1.dat": copiedRows, "2.dat": insertedRows}, state: Whole, tables: []TableState{TableWhole, TableWhole}},
		"gzip":             {files: map[string]string{"toc.dat": list, "1.dat.gz": gz(copiedRows), "2.dat.gz": gz(insertedRows)}, state: Whole, tables: []TableState{TableWhole, TableWhole}},
		"zstd and LZ4":     {files: map[string]string{"toc.dat": list, "1.dat.zst": zs, "2.dat.lz4": string(lz4Frame([]byte(insertedRows)))}, state: Whole, tables: []TableState{TableWhole, TableWhole}},
		"one is not there": {files: map[string]string{"toc.dat": list, "2.dat": insertedRows}, state: Cut, tables: []TableState{TableMissing, TableWhole}, failed: []string{"it lacks 1.dat, the file of the rows of t0", ""}},
		"COPY cut":         {files: map[string]string{"toc.dat": list, "1.dat": "1\tx\n2\ty\n", "2.dat": insertedRows}, state: Cut, tables: []TableState{TableCut, TableWhole}, failed: []string{"where its file 1.dat ends", ""}},
		"INSERT cut between two": {files: map[string]string{"toc.dat": list, "1.dat": copiedRows, "2.dat": "INSERT INTO a.t1 VALUES (1, 'x');\n"}, state: Cut,
			tables: []TableState{TableWhole, TableCut}, failed: []string{"", "where its file 2.dat ends"}},
		"gzip cut":     {files: map[string]string{"toc.dat": list, "1.dat.gz": gz(copiedRows)[:20], "2.dat": insertedRows}, state: Cut, tables: []TableState{TableCut, TableWhole}, failed: []string{"1.dat.gz", ""}},
		"gzip's sum":   {files: map[string]string{"toc.dat": list, "1.dat.gz": gz(copiedRows)[:len(gz(copiedRows))-8] + "12345678", "2.dat": insertedRows}, state: Damaged, tables: []TableState{TableCut, TableWhole}, failed: []string{"1.dat.gz: gzip", ""}},
		"an empty one": {files: map[string]string{"toc.dat": list, "1.dat.gz": "", "2.dat": ""}, state: Cut, tables: []TableState{TableCut, TableCut}, failed: []string{"1.dat.gz", "2.dat"}},
	} {
		for _, at := range []string{"", "toc.dat"} {
			t.Run(name+at, func(t *testing.T) {
				path := folderOf(t, test.files)
				if !Is(filepath.Join(path, at)) {
					t.Error("it is not taken for a dump")
				}
				d, err := Open(filepath.Join(path, at))
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				if d.Path() != path {
					t.Errorf("its path is %s", d.Path())
				}
				if s := ended(t, d); s.State != test.state {
					t.Errorf("the state is %d, want %d: %v", s.State, test.state, s.Err)
				}
				for i, table := range d.Tables() {
					ready := table.Ready(t.Context())
					if s := table.Status(); s.State != test.tables[i] {
						t.Errorf("%s is in state %d, want %d", table.Name, s.State, test.tables[i])
					}
					if test.failed == nil || test.failed[i] == "" {
						if got, err := texts(t, table); ready != nil || err != nil || !slices.Equal(got, rows) {
							t.Errorf("%s holds %q, %v, %v", table.Name, got, ready, err)
						}
					} else if ready == nil || !strings.Contains(ready.Error(), test.failed[i]) {
						t.Errorf("%s fails with %v, want %s", table.Name, ready, test.failed[i])
					}
				}
			})
		}
	}
}

// TestFolderStopped stops the read through a folder: a table not read by then waits for no one, and is read on with.
func TestFolderStopped(t *testing.T) {
	const rows = 100_000
	long := strings.Repeat("1\t"+strings.Repeat("x", 100)+"\n", rows) + "\\.\n\n\n"
	files, names := map[string]string{}, []string(nil)
	for i := range 2 * memberReaders {
		names = append(names, fmt.Sprintf("%d.dat", i+1))
		files[names[i]] = long
	}
	names, files["99.dat"] = append(names, "99.dat"), copiedRows
	files["toc.dat"] = string(besideList(names...))
	d, err := Open(folderOf(t, files))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.SetReading(false)
	last := d.Tables()[len(names)-1]
	before := d.Status()
	if before.State != Stopped {
		t.Skipf("the read ended before it could be stopped: %d", before.State)
	}
	if err := last.Ready(t.Context()); !errors.Is(err, ErrStopped) || last.Status().State != TableNotReached {
		t.Errorf("a table after the stop: %v, state %d", err, last.Status().State)
	}
	if more, err := d.Grown(t.Context(), len(names)); more || err != nil {
		t.Errorf("the list grows: %v, %v", more, err)
	}
	for i, s := range d.Status().Tables {
		if s.Rows != before.Tables[i].Rows {
			t.Errorf("%s was read on once stopped: %d rows, then %d", s.Name, before.Tables[i].Rows, s.Rows)
		}
	}
	d.SetReading(true)
	s := ended(t, d)
	if s.State != Whole || s.Read != s.Size {
		t.Errorf("read on, it is in state %d, %d of %d bytes", s.State, s.Read, s.Size)
	}
	for i, table := range s.Tables {
		if want := int64(rows); table.Rows != want && (i < len(names)-1 || table.Rows != 2) {
			t.Errorf("table %d has %d rows", i, table.Rows)
		}
	}
}

func TestFolderChanged(t *testing.T) {
	path := folderOf(t, map[string]string{"toc.dat": string(besideList("1.dat")), "1.dat": copiedRows})
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ended(t, d)
	if err := os.WriteFile(filepath.Join(path, "1.dat"), []byte("9"+copiedRows), 0o600); err != nil {
		t.Fatal(err)
	}
	var changed *ChangedError
	if _, err := texts(t, d.Tables()[0]); !errors.As(err, &changed) || filepath.Base(changed.Path) != "1.dat" {
		t.Errorf("a changed file's rows: %v", err)
	}
}

func TestTars(t *testing.T) {
	list := tarFile{name: "toc.dat", text: string(besideList("1.dat", "+2.dat"))}
	first, second := tarFile{name: "1.dat", text: copiedRows}, tarFile{name: "2.dat", text: insertedRows}
	restore := tarFile{name: "restore.sql", text: "\\! touch /tmp/never"}
	whole := tarOf(t, list, first, second, restore)
	broken := slices.Clone(whole)
	broken[bytes.LastIndex(whole, []byte("2.dat\x00"))] = '9'
	for name, test := range map[string]struct {
		file    []byte
		refused string
		state   State
		tables  []TableState
	}{
		"whole":                 {file: whole, state: Whole, tables: []TableState{TableWhole, TableWhole}},
		"its end cut":           {file: whole[:len(whole)-2*tarBlock], state: Cut, tables: []TableState{TableWhole, TableWhole}},
		"cut in a file":         {file: whole[:bytes.Index(whole, []byte("INSERT"))+40], state: Cut, tables: []TableState{TableWhole, TableCut}},
		"cut before a file":     {file: whole[:bytes.LastIndex(whole, []byte("2.dat\x00"))], state: Cut, tables: []TableState{TableWhole, TableMissing}},
		"cut in the list":       {file: whole[:700], refused: "cut short in its list"},
		"a header damaged":      {file: broken, state: Damaged, tables: []TableState{TableWhole, TableMissing}},
		"a size past its end":   {file: tarOf(t, list, first, tarFile{name: "2.dat", text: insertedRows, size: 1 << 32}), state: Cut, tables: []TableState{TableWhole, TableCut}},
		"a size too small":      {file: tarOf(t, list, tarFile{name: "1.dat", text: copiedRows, size: 4}, second), state: Cut, tables: []TableState{TableCut, TableWhole}},
		"a size over the next":  {file: tarOf(t, list, tarFile{name: "1.dat", text: copiedRows, size: 700}, second), state: Damaged, tables: []TableState{TableWhole, TableMissing}},
		"a name twice":          {file: tarOf(t, list, first, first, second), refused: "holds 1.dat twice"},
		"a link for a file":     {file: tarOf(t, list, tarFile{name: "1.dat", text: "/etc/passwd", kind: tar.TypeSymlink}, second), refused: "a link or no file"},
		"a hard link":           {file: tarOf(t, list, tarFile{name: "1.dat", text: "/etc/passwd", kind: tar.TypeLink}, second), refused: "a link or no file"},
		"a file never asked of": {file: tarOf(t, list, first, second, tarFile{name: "../../a", text: "x"}), state: Whole, tables: []TableState{TableWhole, TableWhole}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.tar")
			if err := os.WriteFile(path, test.file, 0o600); err != nil {
				t.Fatal(err)
			}
			if !Is(path) {
				t.Error("it is not taken for a dump")
			}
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
			if s := ended(t, d); s.State != test.state {
				t.Errorf("the state is %d, want %d: %v", s.State, test.state, s.Err)
			}
			for i, table := range d.Tables() {
				ready := table.Ready(t.Context())
				s := table.Status()
				if s.State != test.tables[i] || (ready == nil) != (s.State == TableWhole) {
					t.Errorf("%s is in state %d, want %d: %v", table.Name, s.State, test.tables[i], ready)
				}
				if got, err := texts(t, table); ready == nil && (err != nil || !slices.Equal(got, []string{"1|x", "2|y"})) {
					t.Errorf("%s holds %q, %v", table.Name, got, err)
				}
			}
		})
	}
}

// TestCutMembers cuts a tar, and each file of a folder, after every byte. A table that says it is whole has every row.
func TestCutMembers(t *testing.T) {
	check := func(name, path string) {
		d, err := Open(path)
		if err != nil {
			return
		}
		defer d.Close()
		s := ended(t, d)
		for _, table := range d.Tables() {
			ready := table.Ready(t.Context())
			got, err := texts(t, table)
			if ready == nil && (err != nil || !slices.Equal(got, []string{"1|x", "2|y"})) {
				t.Errorf("%s: %s is whole, and holds %q, %v", name, table.Name, got, err)
			}
			if ready != nil && s.State == Whole {
				t.Errorf("%s: the dump is whole, and %s is not: %v", name, table.Name, ready)
			}
		}
		if s.State == Whole {
			t.Errorf("%s: it is taken for whole", name)
		}
	}
	files := map[string]string{"toc.dat": string(besideList("1.dat", "+2.dat")), "1.dat.gz": gz(copiedRows), "2.dat": insertedRows}
	whole := tarOf(t, tarFile{name: "toc.dat", text: files["toc.dat"]}, tarFile{name: "1.dat", text: copiedRows}, tarFile{name: "2.dat", text: insertedRows})
	path := filepath.Join(t.TempDir(), "a.tar")
	for n := range len(whole) - 2*tarBlock {
		if err := os.WriteFile(path, whole[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		check(fmt.Sprintf("the tar at %d", n), path)
	}
	folder := folderOf(t, files)
	for name, text := range files {
		// All rows are there before the last of a file's empty lines.
		for n := range strings.TrimRight(text, "\n") {
			if err := os.WriteFile(filepath.Join(folder, name), []byte(text[:n]), 0o600); err != nil {
				t.Fatal(err)
			}
			check(fmt.Sprintf("%s at %d", name, n), folder)
		}
		if err := os.WriteFile(filepath.Join(folder, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestHostileFolders holds a list that names what is not a file of the dump's own to a refusal, and reads none of it.
func TestHostileFolders(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "9.dat")
	if err := os.WriteFile(outside, []byte(copiedRows), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{"above": "../9.dat", "absolute": outside, "below": "a/9.dat", "none": "", "a stream": "9.dat:x", "a null": "9.dat\x00", "itself": "toc.dat", "a device": "CON"} {
		t.Run(name, func(t *testing.T) {
			if _, err := Open(folderOf(t, map[string]string{"toc.dat": string(besideList(file)), "9.dat": copiedRows})); err == nil || !strings.Contains(err.Error(), "damaged: it names") {
				t.Errorf("%q: %v", file, err)
			}
		})
	}
	if _, err := Open(folderOf(t, map[string]string{"toc.dat": string(besideList("9.dat", "9.dat")), "9.dat": copiedRows})); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("two tables in a file: %v", err)
	}
	for _, link := range []string{"9.dat", "9.dat.gz", "toc.dat"} {
		path := folderOf(t, map[string]string{"toc.dat": string(besideList("9.dat"))})
		_ = os.Remove(filepath.Join(path, link))
		if err := os.Symlink(outside, filepath.Join(path, link)); err != nil {
			t.Skip(err)
		}
		if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "a link or no file") {
			t.Errorf("%s is a link: %v", link, err)
		}
	}
	if path := folderOf(t, map[string]string{"toc.dat": "id,name\n1,x\n", "a.csv": "a\n1\n"}); Is(path) {
		t.Error("a folder with another program's toc.dat is taken for a dump")
	}
}

func FuzzFolder(f *testing.F) {
	f.Add(besideList("1.dat", "+2.dat"), []byte(copiedRows), []byte(insertedRows))
	f.Add(besideList("1.dat"), []byte("1\t\\N\n"), []byte{})
	f.Fuzz(func(t *testing.T, list, first, second []byte) {
		if len(list) > formatAt {
			copy(list, archiveMagic)
			list[formatAt] = besideFormat
		}
		readPath(t, folderOf(t, map[string]string{"toc.dat": string(list), "1.dat": string(first), "2.dat": string(second), "3.dat.gz": string(first)}))
	})
}

func FuzzTar(f *testing.F) {
	list := tarFile{name: "toc.dat", text: string(besideList("1.dat", "+2.dat"))}
	f.Add(tarOf(f, list, tarFile{name: "1.dat", text: copiedRows}, tarFile{name: "2.dat", text: insertedRows}), uint16(tarBlock), byte(0))
	f.Add(tarOf(f, list, tarFile{name: "1.dat.gz", text: gz(copiedRows)}), uint16(3000), byte(1))
	f.Fuzz(func(t *testing.T, content []byte, at uint16, value byte) {
		if len(content) == 0 {
			return
		}
		content[int(at)%len(content)] ^= value
		// Each header's sum is made right, or no change would be read past it.
		for at := 0; at+tarBlock <= len(content); at += tarBlock {
			if head := content[at : at+tarBlock]; string(head[257:262]) == "ustar" {
				copy(head[148:156], "        ")
				sum := 0
				for _, b := range head {
					sum += int(b)
				}
				copy(head[148:156], fmt.Sprintf("%06o\x00 ", sum))
			}
		}
		readAll(t, content)
	})
}
