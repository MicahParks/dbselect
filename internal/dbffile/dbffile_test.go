package dbffile

import (
	"bytes"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// tableOf is a table of one row by hand, each field its letter, its width, and its flags.
func tableOf(version byte, fields [][3]byte, record string) []byte {
	start, each := 32, 32
	if version&7 == 4 {
		start, each = 68, 48
	}
	out := make([]byte, start+each*len(fields)+1)
	out[0], out[2], out[3], out[4] = version, 1, 1, 1
	binary.LittleEndian.PutUint16(out[8:], uint16(len(out)))
	binary.LittleEndian.PutUint16(out[10:], uint16(len(record)))
	for i, f := range fields {
		d := out[start+i*each:]
		d[0] = byte('A' + i)
		if each == 48 {
			d[32], d[33] = f[0], f[1]
		} else {
			d[11], d[16], d[18] = f[0], f[1], f[2]
		}
	}
	out[len(out)-1] = 0x0D
	return append(out, record...)
}

// endless is a memo file of one letter that no mark ends, and counts what is read of it.
type endless struct{ read int64 }

func (e *endless) ReadAt(p []byte, at int64) (int, error) {
	e.read += int64(len(p))
	for i := range p {
		p[i] = 'a'
	}
	if at == 0 && len(p) >= 4 {
		copy(p, []byte{1, 0, 0, 0})
	}
	return len(p), nil
}

// TestBudget reads many rows that point at one memo without an end.
func TestBudget(t *testing.T) {
	record := strings.Repeat(" ", 10) + "1"
	file := tableOf(0x83, [][3]byte{{'M', 10, 0}}, record)
	table, err := Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	from := new(endless)
	memos, err := OpenMemos(from, 1<<30, false)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := EncodingOf("windows-1252")
	budget := memos.Budget()
	for range 400 {
		if _, state, _ := table.Value(nil, []byte(record), &table.Fields[0], text, memos, &budget); state == Given {
			t.Fatal("a memo without an end was read")
		}
	}
	if most := 4 * memos.Budget(); from.read > most {
		t.Errorf("400 rows read %d MB of it, over %d", from.read>>20, most>>20)
	}
}

func TestNamed(t *testing.T) {
	for text, want := range map[string]string{
		"UTF-8": "utf-8", "\ufeffutf8": "utf-8", "65001": "utf-8", "1252": "windows-1252", "ANSI 1252": "windows-1252", "windows-1251": "windows-1251", "CP850": "cp850",
		"OEM 866": "cp866", "IBM437": "cp437", "ISO-8859-1": "iso-8859-1", "ISO 88591": "iso-8859-1", "932": "shift_jis", "SJIS": "shift_jis", "GBK": "gb18030", "950": "big5",
		"949": "euc-kr", "857": "", "": "", "ISO 88592": "", "x": "",
	} {
		if got := Named(text); got != want {
			t.Errorf("%q is %q, want %q", text, got, want)
		}
	}
	for driver, name := range drivers {
		if _, ok := EncodingOf(name); !ok {
			t.Errorf("%#x names %s, which is not read", driver, name)
		}
	}
	for number, name := range numbered {
		if _, ok := EncodingOf(name); !ok {
			t.Errorf("%s names %s, which is not read", number, name)
		}
	}
	for name, want := range map[string]string{"DBWINUS0": "windows-1252", "DB850US0": "cp850", "DB437": "cp437", "DB": "", "": "", "DBxyz": ""} {
		if got := driverNamed([]byte(name)); got != want {
			t.Errorf("the driver %q is %q, want %q", name, got, want)
		}
	}
}

// read is every value of every record of a table, and holds that each is text.
func read(t *testing.T, file, memos []byte, fox bool) {
	table, err := Read(bytes.NewReader(file), int64(len(file)))
	if err != nil {
		return
	}
	table.Extra(bytes.NewReader(file), int64(len(file)))
	var beside *Memos
	if len(memos) > 0 {
		if beside, err = OpenMemos(bytes.NewReader(memos), int64(len(memos)), fox); err != nil {
			t.Fatal(err)
		}
	}
	name := table.Encoding
	if name == "" {
		name = "utf-8"
	}
	encoding, ok := EncodingOf(name)
	if !ok {
		t.Fatalf("%s is not read", name)
	}
	for i := range min(table.Whole(int64(len(file))), 200) {
		from := table.Start + i*int64(table.Width)
		record, budget, held := file[from:from+int64(table.Width)], beside.Budget(), 0
		for j := range table.Fields {
			f := &table.Fields[j]
			out, state, _ := table.Value([]byte("x"), record, f, encoding, beside, &budget)
			if out[0] != 'x' || state == Null && len(out) > 1 || !utf8.Valid(out) {
				t.Fatalf("the field %c of %d bytes reads as %q, %d", f.Type, f.Width, out, state)
			}
			if f.Kind == Memo && state == Given {
				held += len(out) - 1
			}
		}
		if held > 6*len(memos) {
			t.Fatalf("a record holds %d bytes of %d of memos", held, len(memos))
		}
	}
}

func FuzzRead(f *testing.F) {
	all := [][3]byte{{'C', 5, 0}, {'N', 5, 0}, {'F', 5, 0}, {'D', 8, 0}, {'L', 1, 0}, {'M', 10, 0}, {'I', 4, 2}, {'T', 8, 2}, {'Y', 8, 0}, {'B', 8, 0}, {'V', 4, 2}, {'Q', 3, 0}, {'M', 4, 0}, {'G', 4, 0}, {'0', 1, 5}}
	width := 1
	for _, a := range all {
		width += int(a[1])
	}
	record := string(bytes.Repeat([]byte("1"), width))
	three := append([]byte{1, 0, 0, 0}, make([]byte, 508)...)
	three = append(three, "a memo\x1A\x1A"...)
	fox := append([]byte{0, 0, 0, 1, 0, 0, 0, 1}, make([]byte, 504)...)
	fox = append(fox, "\x00\x00\x00\x01\x00\x00\x00\x04memo"...)
	for _, version := range []byte{0x03, 0x83, 0x8B, 0xF5, 0x30, 0x32} {
		f.Add(tableOf(version, all, record), three, false)
		f.Add(tableOf(version, all, record), fox, true)
	}
	f.Add(tableOf(0x04, [][3]byte{{'C', 5, 0}, {'I', 4, 0}, {'+', 4, 0}, {'O', 8, 0}, {'@', 8, 0}, {'M', 10, 0}}, " "+string(bytes.Repeat([]byte("9"), 39))), three, false)
	f.Add(slices.Concat(tableOf(0x03, all[:1], " abcde"), []byte(" fghij\x1A")), []byte{}, false)
	f.Fuzz(read)
}
