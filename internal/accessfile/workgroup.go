package accessfile

import (
	"context"
	"fmt"
)

// The names of Admin, of the group Users, and of the engine take two bytes, hidden another way in each file. A user or
// a group of a workgroup's own takes more.
const everyone = 2

// mayRead is the right to read a table's rows.
const mayRead = 0x14

// BarredError is a file whose workgroup keeps the rows of a table to its own users.
type BarredError struct{ Table string }

func (e *BarredError) Error() string {
	return fmt.Sprintf("it is protected by workgroup security, which lets only the workgroup's own users read %s: have one of them give the group Users the right to read the tables, in Access", e.Table)
}

// barred is a BarredError where a table's owner is one of a workgroup's own users, and Access would read its rows for
// nobody who signs in to no workgroup.
func (f *File) barred(ctx context.Context, own []*object, rights *object) error {
	asked := map[int64]*object{}
	for _, o := range own {
		if len(o.owner) > everyone {
			asked[o.id] = o
		}
	}
	if len(asked) == 0 || rights == nil {
		return nil
	}
	t, err := f.table(rights.name, rights.page(), nil)
	if err != nil {
		return fmt.Errorf("who may read its tables can't be read: %w", err)
	}
	listed, open := map[int64]bool{}, map[int64]bool{}
	err = f.rowsOf(ctx, t, func(get func(string) Value) error {
		id := get("objectid").Whole
		listed[id] = true
		if sid := get("sid").Bytes; len(sid) <= everyone && get("acm").Whole&mayRead == mayRead {
			open[id] = true
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("who may read its tables can't be read: %w", err)
	}
	for _, o := range own {
		if asked[o.id] != nil && listed[o.id] && !open[o.id] {
			return &BarredError{Table: o.name}
		}
	}
	return nil
}
