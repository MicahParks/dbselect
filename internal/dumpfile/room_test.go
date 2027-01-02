package dumpfile

import (
	"fmt"
	"maps"
	"slices"
	"testing"
)

// TestPointsOfManyDumps has the points of all the open dumps take no more than they may together, each dump still
// with some, and nothing once they are closed.
func TestPointsOfManyDumps(t *testing.T) {
	closePoints(t)
	most := mostRooms
	t.Cleanup(func() { mostRooms = most })
	// What tests before this one left without a dump.
	for _, m := range slices.Collect(maps.Keys(rooms.all)) {
		m.close()
	}
	content := []byte(gz(string(numbered(300_000))))
	alone := dumpOf(t, "alone.sql.gz", content)
	ended(t, alone)
	mostRooms = 2 * alone.room.held
	dumps := []*Dump{alone}
	for i := range 5 {
		d := dumpOf(t, fmt.Sprintf("%d.sql.gz", i), content)
		ended(t, d)
		dumps = append(dumps, d)
		if rooms.held > mostRooms {
			t.Fatalf("%d dumps hold %d of %d bytes", len(dumps), rooms.held, mostRooms)
		}
	}
	for i, d := range dumps {
		if d.room.held == 0 {
			t.Errorf("dump %d has no points", i)
		}
		pageOf(t, d.Tables()[0], 250_000, 500)
	}
	for _, d := range dumps {
		d.Close()
	}
	if rooms.held != 0 || len(rooms.all) != 0 {
		t.Errorf("%d bytes are held for dumps that are closed", rooms.held)
	}
}
