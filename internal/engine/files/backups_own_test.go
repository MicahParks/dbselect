package files

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestBackupOwn holds what a type of SQL Server's own is shown as and copied as, and that what is not read for certain
// says so on a screen and stops a copy.
func TestBackupOwn(t *testing.T) {
	table := &backupTable{
		schema: "dbo", name: "places", source: &backupSource{backup: &bakfile.Database{}},
		Table: &bakfile.Table{Columns: []bakfile.Column{{Name: "at", Base: "geometry", Kind: bakfile.KindBytes}, {Name: "path", Base: "hierarchyid", Kind: bakfile.KindBytes}}},
	}
	point := bakfile.Value{Bytes: []byte("\x11\x0F\x00\x00\x01\x0C\x00\x00\x00\x00\x00\x00\xF0\x3F\x00\x00\x00\x00\x00\x00\x00\x40")}
	later := bakfile.Value{Bytes: append([]byte("\x11\x0F\x00\x00\x03"), point.Bytes[5:]...)}
	for name, c := range map[string]struct {
		column             int
		value              bakfile.Value
		shown, given, left string
	}{
		"a shape":                       {0, point, "POINT (1 2)", "SRID=3857;POINT (1 2)", ""},
		"a path":                        {1, bakfile.Value{Bytes: []byte{0x5B, 0x40}}, "/1/2/", "/1/2/", ""},
		"a shape of a later version":    {0, later, "not read for certain, its bytes are 0x110f0000030c000000000000f03f0000000000000040", "", "dbo.places has a geometry in at that is not read for certain"},
		"a shape of no bytes":           {0, bakfile.Value{}, "not read for certain, its bytes are 0x", "", "a geometry in at"},
		"a path that no server has had": {1, bakfile.Value{Bytes: []byte{1}}, "not read for certain, its bytes are 0x01", "", "a hierarchyid in path"},
	} {
		if got := string(table.appendOwnShown(nil, c.column, c.value.Bytes)); got != c.shown {
			t.Errorf("%s is shown as %s, not %s", name, got, c.shown)
		}
		given, err := table.appendGiven(nil, c.column, c.value, engine.KindText)
		if c.left != "" {
			if err == nil || !strings.Contains(err.Error(), c.left) {
				t.Errorf("%s is copied: %s, %v", name, given, err)
			}
		} else if err != nil || string(given) != c.given {
			t.Errorf("%s is given as %s, %v, not %s", name, given, err, c.given)
		}
		if as, err := table.appendGiven(nil, c.column, c.value, engine.KindOwn); err != nil || len(as) != 2*len(c.value.Bytes) {
			t.Errorf("%s is given to another SQL Server as %s, %v", name, as, err)
		}
	}
}
