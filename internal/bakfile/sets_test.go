package bakfile

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestSetsOfCutFile reads a file of two backups that ends too early, or goes on after them: the sets before its end are
// whole, and the latest of those is opened.
func TestSetsOfCutFile(t *testing.T) {
	for _, path := range []string{shopBackup, "testdata/columns.bak"} {
		whole, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		// Its blocks are of 4 KB: the first is its label, and the second the filemark its sets begin after.
		second := whole[2*4096:]
		for name, c := range map[string]struct {
			bytes  []byte
			sets   int
			chosen int
			cut    []bool
		}{
			"one":                          {whole, 1, 1, []bool{false}},
			"one and zeros":                {append(bytes.Clone(whole), make([]byte, 8192)...), 1, 1, []bool{false}},
			"one and what is no set":       {append(bytes.Clone(whole), bytes.Repeat([]byte("no set"), 900)...), 2, 1, []bool{false, true}},
			"one less its end":             {whole[:len(whole)-4096], 1, 1, []bool{true}},
			"two, the second cut":          {append(bytes.Clone(whole), second[:len(second)*9/10]...), 2, 1, []bool{false, true}},
			"two, no more than begun":      {append(bytes.Clone(whole), second[:100]...), 2, 1, []bool{false, true}},
			"two, the file's end left out": {append(bytes.Clone(whole), second[:len(second)-4096]...), 2, 1, []bool{false, true}},
		} {
			t.Run(filepath.Base(path)+" "+name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "sets.bak")
				if err := os.WriteFile(path, c.bytes, 0o600); err != nil {
					t.Fatal(err)
				}
				d, err := Open(t.Context(), []string{path}, Options{})
				if err != nil {
					t.Fatal(err)
				}
				defer d.Close()
				if len(d.Sets) != c.sets || d.Chosen != c.chosen || d.Cut() != c.cut[c.chosen-1] {
					t.Fatalf("it has %d sets, and opens %d, cut %v", len(d.Sets), d.Chosen, d.Cut())
				}
				for i, s := range d.Sets {
					if s.Position != i+1 || s.Cut != c.cut[i] {
						t.Errorf("set %d is at %d, cut %v", i+1, s.Position, s.Cut)
					}
				}
			})
		}
	}
}
