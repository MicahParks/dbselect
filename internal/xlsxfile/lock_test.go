package xlsxfile

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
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
			head := make([]byte, 512)
			if _, err := file.ReadAt(head, 0); err != nil || !Encrypted(file, stat.Size(), head) {
				t.Fatalf("not told as encrypted: %v", err)
			}
			for _, wrong := range []string{"", "cafe 7"} {
				if _, err := Unlock(file, stat.Size(), wrong); !errors.Is(err, ErrPassword) {
					t.Errorf("the password %q: %v", wrong, err)
				}
			}
			lock, err := Unlock(file, stat.Size(), lockedBy)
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
			book, err := Open(plain, lock.Size)
			if err != nil {
				t.Fatal(err)
			}
			defer book.Close()
			rows, err := book.Rows(0, plain)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			if err := rows.Walk(t.Context(), func(*Row) bool { count++; return true }); err != nil || count != 301 {
				t.Fatalf("%d rows: %v", count, err)
			}
		})
	}
}

// FuzzUnlock has the reader of a damaged container end, whatever its chains lead to.
func FuzzUnlock(f *testing.F) {
	whole, err := os.ReadFile("testdata/standard.xlsx")
	if err != nil {
		f.Fatal(err)
	}
	f.Add(whole, 48, byte(1))
	f.Add(whole, 600, byte(0))
	f.Fuzz(func(t *testing.T, file []byte, at int, b byte) {
		if at >= 0 && at < len(file) {
			file = bytes.Clone(file)
			file[at] = b
		}
		if Encrypted(bytes.NewReader(file), int64(len(file)), file[:min(len(file), 512)]) {
			c, err := openCompound(bytes.NewReader(file), int64(len(file)))
			if err != nil {
				return
			}
			_, _, _ = c.stream("EncryptionInfo")
		}
	})
}
