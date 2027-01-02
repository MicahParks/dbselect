package dumpfile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/MicahParks/dbselect/internal/crash"
)

// spacing is about how many bytes of a table's rows are between two of the places kept of it, to begin with, and
// maxExtents the most places: past it every second is let go of.
var (
	spacing    int64 = 1 << 20
	maxExtents       = 8192
)

// extent is a run of a table's rows in its stream. Others' rows may stand between them.
type extent struct {
	start, end int64
	// first is the number of its first row, from 0.
	first, rows int64
	// state is what the text before it decided, and body the COPY or INSERT it begins inside of, nil where it begins
	// at a statement.
	state *state
	body  *body
}

// through reads a plain dump from its first byte to its last.
func (d *Dump) through(from *whole, text []byte) error {
	raw, err := from.through(&live{Context: d.ctx})
	if err != nil {
		return err
	}
	defer raw.Close()
	s := newScanner(raw, 0, longestStatement)
	if s.at("\xef\xbb\xbf") {
		s.pos += 3
	}
	r := newReader(s, d.sql, state{escapes: d.sql == mysql})
	p := &pass{Dump: d, reader: r, stream: from}
	return p.run()
}

// pass is one read through a stream that finds the tables in it, and where their rows are.
type pass struct {
	*Dump
	*reader
	stream stream
	// only is the table an archive's entry holds, nil in a plain dump.
	only  *Table
	state *state
}

func (p *pass) run() error {
	for {
		if err := p.unlessStopped(); err != nil {
			return err
		}
		it, err := p.next()
		if err != nil {
			p.mu.Lock()
			if p.only == nil {
				p.endLine = p.lineHere()
			}
			p.mu.Unlock()
			if errors.Is(err, errNotRow) {
				err = fmt.Errorf("line %d: %w", p.lineHere(), err)
			}
			return err
		}
		switch it.kind {
		case itemEnd:
			p.mu.Lock()
			p.endLine = it.line
			p.mu.Unlock()
			return nil
		case itemComment:
			p.locked(func() { p.comments(string(p.decode(it.text))) })
		case itemCommand:
			p.locked(func() {
				p.settle(nil)
				p.note(ClientCommand, it.line, "", it.text)
				if p.reader.state.database != "" && !p.cluster && p.facts.Database == "" {
					p.facts.Database = p.reader.state.database
				}
			})
		case itemStatement:
			p.locked(func() {
				err = p.statement(p.decode(it.text), it, &p.reader.state)
				if e := p.reader.state.encoding; e != "" {
					p.facts.Encoding = encodingName(p.sql, e)
				}
			})
			if err != nil {
				return err
			}
			if err := readable(p.sql, p.reader.state.encoding); err != nil {
				return err
			}
		case itemRows:
			if err := p.rows(it); err != nil {
				p.mu.Lock()
				if p.only == nil {
					p.endLine = p.lineHere()
				}
				p.mu.Unlock()
				return err
			}
		}
	}
}

// snapshot is the reader's state, the same one while it does not change.
func (p *pass) snapshot() *state {
	if p.state == nil || *p.state != p.reader.state {
		st := p.reader.state
		p.state = &st
	}
	return p.state
}

// rows reads the rows of a COPY or an INSERT, for how many there are and where.
func (p *pass) rows(it item) error {
	b, t := p.body, p.only
	p.locked(func() {
		p.statements++
		if t == nil {
			t = p.table(it.name, &p.reader.state)
		}
	})
	if b.unreadable {
		p.mu.Lock()
		p.note(Statement, it.line, "the rows of a COPY in another layout", nil)
		p.mu.Unlock()
		return p.passOver()
	}
	var first []byte
	if t == nil {
		// Rows of a table the dump does not define: their own list names its columns, or the first row counts them.
		names := b.columns
		if names == nil {
			row, more, err := p.row()
			if err != nil && !errors.Is(err, errLongRow) {
				return err
			}
			if !more {
				return nil
			}
			n := p.fields
			if b.copy {
				n = bytes.Count(row, tab) + 1
			}
			for i := range min(n, maxColumns) {
				names = append(names, fmt.Sprintf("column%d", i+1))
			}
			first = row
		}
		t = &Table{dump: p.Dump, Line: it.line}
		for _, name := range names {
			t.Columns = append(t.Columns, Column{Name: valid([]byte(name))})
		}
		var err error
		p.locked(func() {
			t.Database, t.Schema, t.Name = p.place(it.name, &p.reader.state)
			p.facts.DataOnly = len(p.tables) == 0 || p.facts.DataOnly
			err = p.addTable(t)
		})
		if err != nil {
			return err
		}
	}
	started := int64(0)
	if first != nil {
		started = 1
	}
	return p.rowsOf(t, it.offset, started, nil)
}

// rowsOf reads the rest of the body's rows for their table, which begin at a place, inside of a statement where it is
// not nil.
func (p *pass) rowsOf(t *Table, at, started int64, inside *body) error {
	b := p.body
	p.mu.Lock()
	p.settle(t)
	p.reading(t)
	// A tool writes a table's rows together; a file put together by hand may not.
	t.settled = false
	t.started, t.reached, t.none = true, true, false
	if t.stream == nil {
		// A read of the rows known so far may have it in hand.
		t.stream = p.stream
	}
	want := t.takes(b)
	e := p.extent(t, at, inside)
	p.mu.Unlock()
	e.rows += started
	copied, columns := b.copy, b.columns
	for {
		row, more, err := p.row()
		if err != nil && !errors.Is(err, errLongRow) {
			p.publish(t, e, p.rowStart)
			return err
		}
		if !more {
			break
		}
		if p.rowStart-e.start > t.spacing && e.rows > 0 {
			p.publish(t, e, p.rowStart)
			if err := p.unlessStopped(); err != nil {
				return err
			}
			p.mu.Lock()
			e = p.extent(t, p.rowStart, &body{copy: copied, columns: columns})
			p.mu.Unlock()
		}
		e.rows++
		if err != nil {
			p.mu.Lock()
			if t.err == nil {
				t.err = fmt.Errorf("row %d: %w", e.first+e.rows, err)
			}
			p.mu.Unlock()
			continue
		}
		n := p.fields
		if copied {
			if n = 0; len(row) > 0 || want > 0 {
				n = bytes.Count(row, tab) + 1
			}
		}
		if n != want && !b.blank {
			p.mu.Lock()
			shown := row
			if slices.ContainsFunc(t.Columns, Column.Hidden) {
				shown = nil
			}
			p.note(OddRow, 0, fmt.Sprintf("%s, row %d: %d values, the table has %d columns", t.Name, e.first+e.rows, n, want), shown)
			t.odd++
			p.mu.Unlock()
		}
	}
	p.publish(t, e, p.offset())
	if copied && p.marked {
		p.mu.Lock()
		p.settle(nil)
		p.mu.Unlock()
	}
	return nil
}

var tab = []byte{'\t'}

// passOver reads past the rows of a COPY that is not read.
func (p *pass) passOver() error {
	for {
		if _, more, err := p.row(); err != nil && !errors.Is(err, errLongRow) {
			return err
		} else if !more {
			return nil
		}
	}
}

// extent is where the next rows of a table go: its last where they are near it, else another. It is called under the
// lock, and only the pass that made it writes to it until it is published.
func (p *pass) extent(t *Table, at int64, inside *body) *extent {
	if t.spacing == 0 {
		t.spacing = spacing
	}
	if n := len(t.extents); n > 0 && inside == nil {
		last := &t.extents[n-1]
		if at-last.end < t.spacing && at-last.start < t.spacing {
			e := *last
			return &e
		}
	}
	if len(t.extents) >= maxExtents {
		kept := t.extents[:0:0]
		for i := 0; i < len(t.extents); i += 2 {
			e := t.extents[i]
			if i+1 < len(t.extents) {
				e.end, e.rows = t.extents[i+1].end, e.rows+t.extents[i+1].rows
			}
			kept = append(kept, e)
		}
		t.extents, t.spacing = kept, 2*t.spacing
	}
	return &extent{start: at, end: at, first: t.count, state: p.snapshot(), body: inside}
}

// publish lets the rows of an extent be read.
func (p *pass) publish(t *Table, e *extent, end int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e.end = max(end, e.start)
	// Its last row begins within the spacing.
	t.longest = max(t.longest, e.end-e.start-t.spacing)
	n := len(t.extents)
	switch {
	case n > 0 && t.extents[n-1].start == e.start && t.extents[n-1].first == e.first:
		t.extents[n-1] = *e
	case e.rows > 0:
		t.extents = append(t.extents, *e)
	}
	t.count = e.first + e.rows
	p.wake()
}

// reading says which table the read is in. It is called under the lock.
func (d *Dump) reading(t *Table) {
	if t != nil {
		d.current = t
	}
}

// settle ends the table the read was in, where what is next is not its own: its rows are all read, if its tool is one
// that writes a table's rows together. It is called under the lock.
func (d *Dump) settle(next *Table) {
	t := d.current
	if t == nil || t == next {
		return
	}
	d.current = nil
	if d.marked && !t.Partitioned && !t.lazy {
		t.settled = true
	}
	d.wake()
}

var (
	titled   = regexp.MustCompile(`^-- (?:Data for )?Name: (.*); Type: ([A-Z ]+); Schema: (.*); Owner:`)
	dataFor  = regexp.MustCompile("^-- (?:Dumping data for table|Дамп данных таблицы) [`\"](.*)[`\"]$")
	hostLine = regexp.MustCompile(`^-- Host: .*\sDatabase:\s*(\S.*)$`)
	madeBy   = regexp.MustCompile(`^-- (MySQL|MariaDB) dump \S+\s+Distrib ([^,]+)|^-- MariaDB dump \S*?-([0-9][^,]*?)(?:-MariaDB)?,`)
)

// comments reads what a tool says in a comment of its own. It is called under the lock.
func (d *Dump) comments(text string) {
	if len(text) > 3 {
		if t := d.current; t != nil {
			d.settle(nil)
		}
	}
	after := func(before string) (string, bool) {
		rest, ok := strings.CutPrefix(text, before)
		return strings.TrimSpace(valid([]byte(rest))), ok
	}
	if text != "" && text != "--" {
		d.awaited = nil
	}
	if d.sql == postgres {
		switch {
		case text == "-- PostgreSQL database dump" || text == "-- PostgreSQL database cluster dump":
			d.marked = true
			if d.facts.MadeBy == "" {
				d.facts.MadeBy = "pg_dump"
			}
			return
		case text == "-- PostgreSQL database cluster dump complete" || text == "-- PostgreSQL database dump complete" && !d.cluster:
			d.ended = true
			return
		}
		if v, ok := after("-- Dumped from database version "); ok {
			d.facts.Server = "PostgreSQL " + v
		} else if v, ok := after("-- Dumped by pg_dump version "); ok {
			tool := "pg_dump "
			if d.cluster {
				tool = "pg_dumpall "
			}
			d.facts.MadeBy = tool + v
		} else if v, ok := after("-- Started on "); ok {
			d.facts.MadeAt = v
		} else if m := titled.FindStringSubmatch(text); m != nil && strings.HasPrefix(text, "-- Data") && strings.HasPrefix(m[2], "TABLE DATA") {
			for _, t := range d.tables {
				if t.Name == m[1] && t.Schema == m[3] {
					t.reached, d.awaited = true, t
				}
			}
		}
		return
	}
	if m := madeBy.FindStringSubmatch(text); m != nil {
		d.marked = true
		tool, version := "mysqldump", m[2]
		if m[1] == "MariaDB" || m[3] != "" {
			tool, d.facts.MariaDB = "mariadb-dump", true
			version = max(m[2], m[3])
		}
		d.facts.MadeBy = tool + " " + version
		d.facts.MySQL = !d.facts.MariaDB
	} else if v, ok := after("-- Server version"); ok {
		server := "MySQL "
		if strings.Contains(v, "MariaDB") {
			server, d.facts.MariaDB = "MariaDB ", true
		}
		d.facts.Server = server + v
	} else if m := hostLine.FindStringSubmatch(text); m != nil {
		d.facts.Database = m[1]
	} else if v, ok := after("-- Dump completed"); ok {
		d.ended = true
		if at, ok := strings.CutPrefix(v, "on "); ok {
			d.facts.MadeAt = at
		}
	} else if m := dataFor.FindStringSubmatch(text); m != nil {
		for _, t := range slices.Backward(d.tables) {
			if t.Name == strings.ReplaceAll(m[1], "``", "`") {
				t.reached, d.awaited = true, t
				break
			}
		}
	} else if strings.HasPrefix(text, "-- phpMyAdmin SQL Dump") {
		d.facts.MadeBy = "phpMyAdmin"
	}
}

// index reads through an archive's entry once, for how many rows it holds and where. It is called under the lock.
func (d *Dump) index(t *Table) {
	if !t.lazy || t.stream == nil || t.indexing || t.settled || d.closed {
		return
	}
	t.indexing = true
	d.readers++
	d.reads.Go(func() {
		err := func() (err error) {
			defer crash.Reported(&err)
			return d.entry(d.ctx, t)
		}()
		d.mu.Lock()
		defer d.mu.Unlock()
		d.readers--
		switch {
		case err == nil:
		case errors.Is(err, errUnfinished):
			t.short, t.finished = true, true
			d.cutShort()
		case errors.Is(err, context.Canceled):
		default:
			t.finished = true
			if t.member != nil {
				err = fmt.Errorf("%s: %w", t.file, err)
				t.short = true
			}
			if t.err == nil {
				t.err = err
			}
		}
		if changed := t.changed(); changed != nil && !d.closed {
			t.err = changed
			t.finished = true
		}
		d.wake()
	})
}

func (d *Dump) entry(ctx context.Context, t *Table) error {
	raw, _, err := t.stream.open(&live{Context: ctx}, 0)
	if err != nil {
		return err
	}
	defer raw.Close()
	st := *t.state
	p := &pass{Dump: d, reader: newReader(newScanner(raw, 0, longestRow), d.sql, st), stream: t.stream, only: t}
	if t.copied {
		// The rows of a COPY, whose statement is in the archive's list.
		inside := &body{copy: true, columns: t.copies}
		b := *inside
		p.body = &b
		if err := p.rowsOf(t, 0, 0, inside); err != nil {
			return err
		}
		if t.member != nil {
			// The sum a compressed file ends with is told only at its end.
			if err := p.failed(); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, raw); err != nil {
				return err
			}
		}
		d.mu.Lock()
		t.settled = true
		d.mu.Unlock()
		return nil
	}
	for {
		it, err := p.next()
		if err != nil {
			return err
		}
		switch it.kind {
		case itemEnd:
			d.mu.Lock()
			t.settled = true
			d.mu.Unlock()
			return nil
		case itemRows:
			if err := p.rows(it); err != nil {
				return err
			}
		}
	}
}
