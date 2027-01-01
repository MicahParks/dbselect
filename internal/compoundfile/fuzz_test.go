package compoundfile

import (
	"bytes"
	"io"
	"os"
	"testing"
)

// FuzzOpen has the reader of a damaged container end, whatever its chains lead to.
func FuzzOpen(f *testing.F) {
	whole, err := os.ReadFile("../xlsxfile/testdata/standard.xlsx")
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
		c, err := Open(bytes.NewReader(file), int64(len(file)))
		if err != nil {
			return
		}
		for _, name := range []string{"EncryptionInfo", "Workbook"} {
			if s, err := c.Stream(name); err == nil {
				_, _ = io.Copy(io.Discard, io.NewSectionReader(s.Over(bytes.NewReader(file)), 0, s.Size))
			}
		}
	})
}
