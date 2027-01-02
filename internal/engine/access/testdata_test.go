package access

import (
	"flag"
	"path/filepath"
	"testing"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
)

var update = flag.Bool("update", false, "write the databases the browser's tests open")

// The databases of testdata are the ones the browser's tests open.
func TestTestdata(t *testing.T) {
	locked := accesstest.Shop(accessfile.Access2010)
	locked.Encryption, locked.Password = accesstest.Agile, "open sesame"
	for name, db := range map[string]accesstest.DB{"shop.accdb": accesstest.Shop(accessfile.Access2007), "locked.accdb": locked} {
		path := filepath.Join("testdata", name)
		if *update {
			if err := accesstest.Write(path, db); err != nil {
				t.Fatal(err)
			}
		}
		f, err := accessfile.Open(t.Context(), path, db.Password)
		if err != nil {
			t.Fatal(err)
		}
		made := filepath.Join(t.TempDir(), name)
		if err := accesstest.Write(made, db); err != nil {
			t.Fatal(err)
		}
		same, err := accessfile.Open(t.Context(), made, db.Password)
		if err != nil {
			t.Fatal(err)
		}
		if len(f.Tables) != len(same.Tables) || len(f.Queries) != len(same.Queries) || len(f.Linked) != len(same.Linked) {
			t.Errorf("%s is not what the writer makes now: run the test with -update", name)
		}
		_, _ = f.Close(), same.Close()
	}
	if databases, _ := filepath.Glob("testdata/*.accdb"); len(databases) != 2 {
		t.Errorf("testdata has %d databases", len(databases))
	}
}
