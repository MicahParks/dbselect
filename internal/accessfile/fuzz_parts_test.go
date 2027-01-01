package accessfile

import (
	"bytes"
	"encoding/binary"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MicahParks/dbselect/internal/codepage"
)

type noFile struct{ *bytes.Reader }

func (noFile) Close() error { return nil }

// bare is a file of the pages given and nothing else, for the layers above them.
func bare(tb testing.TB, l layout, b []byte) *File {
	tb.Helper()
	b = append(bytes.Clone(b), make([]byte, l.pageSize-len(b)%l.pageSize)...)
	info, err := fs.Stat(fstest.MapFS{"x": {Data: b}}, "x")
	if err != nil {
		tb.Fatal(err)
	}
	f := &File{Version: l.version, layout: &l, pages: newPages("", nil, info, l.pageSize)}
	f.pages.file = noFile{bytes.NewReader(b)}
	if l.version == Access97 {
		f.encoding, _ = codepage.Encoding(0)
	}
	return f
}

func layouts() []layout {
	ace := jet4
	ace.version, ace.columnComplex = Access2019, 11
	return []layout{jet3, jet4, ace}
}

// FuzzRow reads rows of any bytes as those of a table with a column of each type, kept in the row's fixed part, apart
// from it, and calculated.
func FuzzRow(f *testing.F) {
	f.Add(uint8(1), []byte("\x03\x00\x01\x00\x00\x00abc\x06\x00\x09\x00\x01\x00\x07"))
	f.Add(uint8(0), append(bytes.Repeat([]byte{3}, 300), 1, 0xff, 1, 7))
	f.Add(uint8(2), append(binary.LittleEndian.AppendUint32(nil, 0x40000010), bytes.Repeat([]byte{0, 1, 0, 0}, 20)...))
	f.Fuzz(func(t *testing.T, which uint8, row []byte) {
		l := layouts()[int(which)%3]
		if len(row) > l.pageSize-l.rowStart-2 {
			return
		}
		page := make([]byte, l.pageSize)
		page[0] = pageData
		binary.LittleEndian.PutUint16(page[l.rowsOnPage:], 1)
		start := l.pageSize - len(row)
		binary.LittleEndian.PutUint16(page[l.rowStart:], uint16(start))
		copy(page[start:], row)
		// The first page is masked when it is read, so the row is on the second.
		file := bare(t, l, append(make([]byte, l.pageSize), page...))
		table := &Table{Name: "T", file: file, page: 1, measured: true, turn: make(chan struct{}, 1), pages: []uint32{1}, starts: []int64{0}, rows: 1}
		for kind := range typeNames {
			n := len(table.Columns)
			table.Columns = append(table.Columns,
				Column{Name: "fixed", Type: kind, number: n, fixed: true, at: n, stored: 8, Scale: n % 30},
				Column{Name: "apart", Type: kind, number: n + 1, nth: n / 4},
				Column{Name: "calculated", Type: kind, number: n + 2, nth: n / 4, Calculated: true},
				Column{Name: "attached", Type: OLE, number: n + 3, nth: n / 4, attached: true})
		}
		rows := Rows{table: table, page: page, row: 0}
		if rows.position() != nil {
			return
		}
		for i := range table.Columns {
			if v := rows.Value(i); v.Kind == Text && len(v.Bytes) > 3*len(page) {
				t.Errorf("a text of %d bytes", len(v.Bytes))
			}
		}
	})
}

// FuzzDefinition reads any page as a table's definition, and any row as a list of pages.
func FuzzDefinition(f *testing.F) {
	f.Add(uint8(1), []byte{2, 1, 0, 0, 0, 0, 0, 0})
	f.Add(uint8(0), append([]byte{2, 1}, bytes.Repeat([]byte{1}, 200)...))
	f.Fuzz(func(t *testing.T, which uint8, b []byte) {
		l := layouts()[int(which)%3]
		file := bare(t, l, append(make([]byte, l.pageSize), b...))
		for page := range file.pages.count {
			if table, err := file.table("T", page, nil); err == nil {
				if len(table.Columns) > maxColumns {
					t.Errorf("%d columns", len(table.Columns))
				}
				_, _ = table.Rows(t.Context(), 0)
			}
			for row := range 3 {
				if list, err := file.usage(page, row); err == nil && len(list) > int(file.pages.count) {
					t.Errorf("%d pages of %d", len(list), file.pages.count)
				}
			}
		}
	})
}

func FuzzProperties(f *testing.F) {
	f.Add([]byte("MR2\x00\x0c\x00\x00\x00\x80\x00\x04\x00a\x00b\x00\x1a\x00\x00\x00\x00\x00\x06\x00\x00\x00\x00\x00\x0a\x00\x00\x0c\x00\x00\x02\x00x\x00"))
	f.Fuzz(func(t *testing.T, b []byte) {
		file := bare(t, jet4, nil)
		props, err := file.properties(b)
		if err != nil {
			return
		}
		for _, p := range props {
			for name := range p {
				p.text(name)
				p.yes(name)
				p.number(name)
			}
		}
	})
}

func FuzzAttached(f *testing.F) {
	f.Add([]byte("\x00\x00\x00\x00\x06\x00\x00\x00\x04\x00\x00\x00ab"))
	f.Add([]byte("\x01\x00\x00\x00\x06\x00\x00\x00\x78\x9c\x63\x61\x60\x60\x48\x4c\x02\x00\x01\x2e\x00\xc8"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if out, err := attached(b); err == nil && len(out) > 1100*len(b) {
			t.Errorf("%d bytes from %d", len(out), len(b))
		}
	})
}

// FuzzOffice reads any bytes as what says how a file is encrypted.
func FuzzOffice(f *testing.F) {
	for _, version := range []string{"\x01\x00\x01\x00", "\x04\x00\x02\x00\x04\x00\x00\x00", "\x04\x00\x02\x00\x24\x00\x00\x00", "\x04\x00\x04\x00\x40\x00\x00\x00<encryption>", "\x04\x00\x03\x00"} {
		f.Add([]byte(version + strings.Repeat("\x10\x00\x00\x00", 40)))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		if bytes.Contains(b, []byte("spinCount")) || len(b) > 3000 {
			return
		}
		l := layouts()[2]
		first := make([]byte, l.pageSize)
		first[keyAt] = 1
		binary.LittleEndian.PutUint16(first[officeAt:], uint16(len(b)))
		copy(first[officeAt+2:], b)
		file := bare(t, l, make([]byte, 2*l.pageSize))
		if _, err := file.unlock(first, "x"); err == nil && file.pages.decrypt != nil {
			_, _ = file.pages.page(1)
		}
	})
}

func TestText(t *testing.T) {
	file := bare(t, jet4, nil)
	for name, tt := range map[string]struct{ in, want string }{
		"empty":           {"", ""},
		"wide":            {"a\x00\xe9\x00", "aé"},
		"packed":          {"\xff\xfea\xe9", "aé"},
		"turned":          {"\xff\xfea\x00\x01\x4e\x00b", "a丁b"},
		"half a pair":     {"\x3d\xd8a\x00", "\ufffda"},
		"a pair":          {"\x3c\xd8\x00\xdf", "🌀"},
		"an odd last one": {"a\x00b", "a\ufffd"},
	} {
		if got, err := file.text(nil, []byte(tt.in)); err != nil || string(got) != tt.want {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

// TestLongEnds follows a long value whose parts name each other.
func TestLongEnds(t *testing.T) {
	l := jet4
	page := make([]byte, l.pageSize)
	page[0] = pageData
	binary.LittleEndian.PutUint16(page[l.rowsOnPage:], 1)
	binary.LittleEndian.PutUint16(page[l.rowStart:], uint16(l.pageSize-5))
	copy(page[l.pageSize-5:], []byte{0, 1, 0, 0, 'x'})
	file := bare(t, l, append(make([]byte, l.pageSize), page...))
	if _, err := file.long([]byte{0, 0x10, 0, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Error("it ended")
	}
}
