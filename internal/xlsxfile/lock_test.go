package xlsxfile

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/compoundfile"
)

// The files of testdata are one workbook of 300 rows, encrypted by msoffcrypto in the newer way, and in the older by
// its container's writer.
const lockedBy = "café 7"

func TestUnlock(t *testing.T) {
	for _, name := range []string{"agile", "standard"} {
		t.Run(name, func(t *testing.T) {
			file, err := os.Open("testdata/" + name + ".xlsx")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = file.Close() }()
			stat, err := file.Stat()
			if err != nil {
				t.Fatal(err)
			}
			box, err := compoundfile.Open(file, stat.Size())
			if err != nil || !Encrypted(box) {
				t.Fatalf("not told as encrypted: %v", err)
			}
			for _, wrong := range []string{"", "cafe 7"} {
				if _, err := Unlock(box, file, wrong); !errors.Is(err, bookfile.ErrPassword) {
					t.Errorf("the password %q: %v", wrong, err)
				}
			}
			lock, err := Unlock(box, file, lockedBy)
			if err != nil {
				t.Fatal(err)
			}
			plain := lock.Over(file)
			whole, err := io.ReadAll(io.NewSectionReader(plain, 0, lock.Size))
			if err != nil || int64(len(whole)) != lock.Size {
				t.Fatalf("read %d of %d bytes: %v", len(whole), lock.Size, err)
			}
			for _, at := range []int64{0, 1, 15, 4095, 4096, 4097, 9000, lock.Size - 7} {
				got := make([]byte, 5000)
				n, err := plain.ReadAt(got, at)
				want := whole[at:min(at+5000, lock.Size)]
				if !bytes.Equal(got[:n], want) || (n < len(got)) != (err == io.EOF) {
					t.Errorf("read %d bytes at %d: %v", n, at, err)
				}
			}
			parts, err := bookfile.OpenParts(plain, lock.Size)
			if err != nil {
				t.Fatal(err)
			}
			book, err := Open(parts, "xl/workbook.xml")
			if err != nil {
				t.Fatal(err)
			}
			defer book.Close()
			rows, err := book.Rows(0, plain)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			if err := rows.Walk(t.Context(), func(*bookfile.Row) bool { count++; return true }); err != nil || count != 301 {
				t.Fatalf("%d rows: %v", count, err)
			}
		})
	}
}
