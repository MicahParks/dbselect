package accessfile_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
)

// Any number of the catalog's rows may name one long value, so a small file could take all of the memory there is.
func TestOneLongValueOfManyRows(t *testing.T) {
	const size, links, other = 1 << 20, 20, 304
	db := accesstest.DB{Version: accessfile.Access2007}
	for i := range links {
		l := accessfile.Linked{Name: fmt.Sprintf("l%d", i), Connect: strings.Repeat("x", other), Table: "t", ODBC: true}
		if i == 0 {
			l.Connect = strings.Repeat("y", size)
		}
		db.Linked = append(db.Linked, l)
	}
	path := filepath.Join(t.TempDir(), "x.accdb")
	if err := accesstest.Write(path, db); err != nil {
		t.Fatal(err)
	}
	if f, err := accessfile.Open(t.Context(), path, ""); err != nil || len(f.Linked) != links {
		t.Fatal("as it was written:", err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A reference is the value's length and flags, its place, and four zeros.
	find := func(from int, is func(length uint32) bool) int {
		for at := from; at+12 < len(b); at++ {
			if is(binary.LittleEndian.Uint32(b[at:])) && bytes.Equal(b[at+8:at+12], make([]byte, 4)) && !bytes.Equal(b[at+4:at+8], make([]byte, 4)) {
				return at
			}
		}
		return -1
	}
	at := find(0, func(n uint32) bool { return n >= size && n < size+16 })
	if at < 0 {
		t.Fatal("the long value is not found")
	}
	long, pointed := bytes.Clone(b[at:at+12]), 0
	for at = 0; ; pointed++ {
		if at = find(at, func(n uint32) bool { return n == 0x40000000|(other+2) || n == 0x40000000|other*2 }); at < 0 {
			break
		}
		copy(b[at:], long)
	}
	if pointed < links-1 {
		t.Fatalf("%d rows name the long value", pointed)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := accessfile.Open(t.Context(), path, ""); err == nil || !strings.Contains(err.Error(), "longer than the file") {
		t.Errorf("opened: %v", err)
	}
}

// A byte that is no letter of the code page is shown as the character of its number, as Windows does.
func TestByteNoLetter(t *testing.T) {
	db := accesstest.DB{Version: accessfile.Access97, Tables: []accesstest.Table{{Name: "t", Columns: []accesstest.Column{{Name: "a", Type: accessfile.ShortText}}, Rows: [][]any{{"ABCDEF"}}}}}
	path := filepath.Join(t.TempDir(), "x.mdb")
	if err := accesstest.Write(path, db); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(b, []byte("ABCDEF"), []byte("AB\x81\x80EF"), 1), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := accessfile.Open(t.Context(), path, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%q", cells(t, table(t, f, "t"))); got != fmt.Sprintf("%q", [][]string{{"AB\u0081€EF"}}) {
		t.Errorf("read as %s", got)
	}
}
