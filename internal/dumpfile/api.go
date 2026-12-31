package dumpfile

import (
	"context"
	"slices"
)

// Status is a dump as far as it is read.
type Status struct {
	Facts
	State State
	// Err is why the file can't be read on, and Changed what has happened to it since it was opened.
	Err, Changed error
	Size, Read   int64
	// In is the table the read is in, and EndLine the line a dump cut short ends at, zero in an archive.
	In         *Table
	EndLine    int64
	Statements int64
	Indexes    int
	// Counts are how many of each kind of item there are.
	Counts map[ItemKind]int64
	Tables []TableStatus
}

// Path is the dump's file, or the folder it is.
func (d *Dump) Path() string {
	if d.members != nil && d.members.tar == nil {
		return d.members.folder
	}
	return d.source.path
}

// Postgres reports a dump of PostgreSQL's, else it is MySQL's or MariaDB's.
func (d *Dump) Postgres() bool { return d.sql == postgres }

// Status is what is known now.
func (d *Dump) Status() Status {
	changed := d.source.changed()
	d.mu.Lock()
	defer d.mu.Unlock()
	size := d.source.size
	if d.members != nil {
		size = d.total
	}
	out := Status{
		Facts: d.facts, State: d.state, Err: d.err, Changed: changed, Size: size, Read: min(d.done.Load(), size),
		Statements: d.statements, Indexes: d.indexes, Counts: map[ItemKind]int64{},
	}
	if d.state != Reading && d.state != Stopped {
		if d.state == Whole || d.state == Unmarked {
			out.Read = out.Size
		}
		if !d.facts.Lists {
			out.EndLine = d.endLine
		}
	}
	out.In = d.current
	for kind, n := range d.counts {
		if n > 0 {
			out.Counts[ItemKind(kind)] = n
		}
	}
	out.Tables = make([]TableStatus, len(d.tables))
	for i, t := range d.tables {
		out.Tables[i] = t.status()
	}
	return out
}

// Facts are what the dump has said of itself so far.
func (d *Dump) Facts() Facts {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.facts
}

// Items are the first of a kind.
func (d *Dump) Items(kind ItemKind) []Item {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.items[kind])
}

// Tables are those met so far, in the file's order: more may come, and none goes.
func (d *Dump) Tables() []*Table {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.tables[:len(d.tables):len(d.tables)]
}

// Objects are what the dump defines that is no table, as far as is read.
func (d *Dump) Objects() []Object {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Object, len(d.listed))
	for i, o := range d.listed {
		out[i] = *o
		out[i].text = slices.Clone(o.text)
	}
	return out
}

// Grown returns once there are more than n tables, and is false once no more will come.
func (d *Dump) Grown(ctx context.Context, n int) (bool, error) {
	more := false
	err := d.wait(ctx, func() (bool, error) {
		if more = len(d.tables) > n; more {
			return true, nil
		}
		if d.state == Stopped && !d.facts.Lists {
			return false, ErrStopped
		}
		return d.state != Reading || d.facts.Lists, nil
	})
	return more, err
}

// Listed returns once the first rows are met, by which a tool has named most of its tables, or no more will come.
func (d *Dump) Listed(ctx context.Context) error {
	return d.wait(ctx, func() (bool, error) {
		return d.state != Reading || d.facts.Lists || slices.ContainsFunc(d.tables, func(t *Table) bool { return t.started }), nil
	})
}

// Cluster reports pg_dumpall's: every database of a server.
func (d *Dump) Cluster() bool { return d.cluster }

// Status is the table as far as it is read.
func (t *Table) Status() TableStatus {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	return t.status()
}

// Own reports a partitioned table that has rows under its own name in the dump.
func (t *Table) Own() bool {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	return t.started
}

// Foreign is a table whose rows are on another server, and not in the dump.
func (t *Table) Foreign() bool { return t.foreign }

// Key is the primary key's columns, which most dumps name after the rows.
func (t *Table) Key() []string {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	return slices.Clone(t.PrimaryKey)
}

// ColumnsNow are the table's columns with the comments found so far.
func (t *Table) ColumnsNow() []Column {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	out := slices.Clone(t.Columns)
	for i, note := range t.notes {
		out[i].Comment = note
	}
	return out
}

// Comment is the table's, as far as the dump is read.
func (t *Table) Comment() string {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	return t.about
}

// Partition reports a table whose rows are a partitioned one's too.
func (t *Table) Partition() bool {
	t.dump.mu.Lock()
	defer t.dump.mu.Unlock()
	return t.parent != nil && t.parent.Partitioned
}

// Changed is an error where the file is not as it was when it was opened: what was read of it just now may be another's.
func (t *Table) Changed() error {
	if err := t.changed(); err != nil || t.dump.members == nil {
		return err
	}
	for _, part := range t.Parts {
		if err := part.Changed(); err != nil {
			return err
		}
	}
	return nil
}

// changed is Changed of the table's own rows.
func (t *Table) changed() error {
	if err := t.dump.source.changed(); err != nil || t.member == nil {
		return err
	}
	return t.member.changed()
}
