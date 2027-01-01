package csvfile

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestLines(t *testing.T) {
	wide := func(s string) []byte {
		out := []byte{0xFF, 0xFE}
		for _, u := range utf16.Encode([]rune(s)) {
			out = append(out, byte(u), byte(u>>8))
		}
		return out
	}
	// A row past the first block, where the lines before it are counted by blocks.
	long := "a,b\n" + strings.Repeat("1,2\r\n", linesBlock/4) + "3\n"
	for name, tt := range map[string]struct {
		content []byte
		want    []int64
	}{
		"line feeds":       {[]byte("a,b\n1,2\n3\n4,5\n6\n"), []int64{3, 5}},
		"returns":          {[]byte("a,b\r1,2\r3\r4,5\r6\r"), []int64{3, 5}},
		"both":             {[]byte("a,b\r\n1,2\r\n3\r\n4,5\r\n6\r\n"), []int64{3, 5}},
		"breaks in values": {[]byte("a,b\n1,\"x\ny\nz\"\n3\n"), []int64{5}},
		"empty lines":      {[]byte("a,b\n\n\n1\n"), []int64{4}},
		"UTF-16":           {wide("a,b\nਅਊ,ഊ\n3\n"), []int64{3}},
		"past a block":     {[]byte(long), []int64{linesBlock/4 + 2}},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "a.csv")
			if err := os.WriteFile(path, tt.content, 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := Open(path, Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if err := f.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			var offsets []int64
			for _, p := range f.Stats().Problems {
				if err := f.Page(t.Context(), p.Row, 1, func(r *Row) error {
					offsets = append(offsets, r.Offset)
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				got, err := f.Lines(t.Context(), offsets)
				if err != nil || !slices.Equal(got, tt.want) {
					t.Errorf("the short rows are on the lines %v, want %v: %v", got, tt.want, err)
				}
			}
		})
	}
}
