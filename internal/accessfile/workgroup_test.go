package accessfile_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
)

func TestWorkgroup(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		rights int
		barred bool
	}{
		"nothing":             {barred: true},
		"the definition only": {rights: 0x04, barred: true},
		"the rows":            {rights: 0x14},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := accesstest.Shop(accessfile.Access2000)
			db.Workgroup, db.Rights = true, tt.rights
			path := filepath.Join(t.TempDir(), "shop.mdb")
			if err := accesstest.Write(path, db); err != nil {
				t.Fatal(err)
			}
			f, err := accessfile.Open(t.Context(), path, "")
			if err == nil {
				_ = f.Close()
			}
			if _, barred := errors.AsType[*accessfile.BarredError](err); barred != tt.barred || err != nil && !barred {
				t.Errorf("opened with %v", err)
			}
		})
	}
}
