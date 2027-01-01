package dumpfile

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

const (
	archiveMagic = "PGDMP"
	// The versions of the custom format that are read: PostgreSQL 9.0's to 19's.
	oldestArchive = 12
	newestArchive = 16
	// longestText is the most of one of the list's texts, and longestList of them all.
	longestText = 64 << 20
	longestList = 256 << 20
	maxEntries  = 1_000_000
)

// The formats an archive's header names: a folder's list and a tar's say the same.
const (
	customFormat = 1
	besideFormat = 3
	// formatAt is the place of the format in an archive.
	formatAt = 10
)

// The kinds of a block, and what an entry says of its place.
const (
	dataBlock  = 1
	blobsBlock = 3
	placeSet   = 2
	placeNone  = 3
)

// archive reads pg_dump's custom format: a list of what is in it, then the rows of each table, in blocks.
type archive struct {
	r       *bufio.Reader
	at      int64
	size    int64
	held    int64
	version int
	integer int
	offset  int
	how     packing
	// members are the files beside the list that have the rows, nil in the custom format.
	members *members
}

func (a *archive) read(p []byte) error {
	n, err := io.ReadFull(a.r, p)
	a.at += int64(n)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errUnfinished
	}
	return err
}

func (a *archive) byte() (byte, error) {
	var b [1]byte
	err := a.read(b[:])
	return b[0], err
}

// number is a sign, then the bytes of an integer, the lowest first.
func (a *archive) number() (int64, error) {
	var b [9]byte
	if err := a.read(b[:1+a.integer]); err != nil {
		return 0, err
	}
	n := int64(binary.LittleEndian.Uint64(b[1:]))
	if b[0] != 0 {
		n = -n
	}
	return n, nil
}

// text is a string after its length, which is below zero where there is none.
func (a *archive) text() (string, bool, error) {
	n, err := a.number()
	if err != nil || n < 0 {
		return "", false, err
	}
	if a.held += n; n > longestText || a.held > longestList {
		return "", false, errors.New("its list of tables is longer than dbSelect holds")
	}
	if n > a.size-a.at {
		return "", false, errUnfinished
	}
	b := make([]byte, n)
	err = a.read(b)
	return string(b), true, err
}

// texts reads several, and is empty for one that is not there.
func (a *archive) texts(into ...*string) error {
	for _, t := range into {
		var err error
		if *t, _, err = a.text(); err != nil {
			return err
		}
	}
	return nil
}

// entry is one of the list's.
type entry struct {
	id                     int64
	tag, what, sql         string
	copy, schema           string
	place                  int64
	placed, data, unplaced bool
	// file is the one its rows are in, beside the list.
	file string
}

func (d *Dump) openArchive() error {
	a := &archive{r: bufio.NewReaderSize(d.source.section(0, nil), 64<<10), size: d.source.size, members: d.members}
	d.facts.Format, d.facts.Lists, d.marked = "custom archive", true, true
	if m := d.members; m != nil {
		d.facts.Format = m.format
		if m.tar != nil {
			list, ok := m.inTar[listName]
			if !ok {
				return refuse("is a tar archive without pg_dump's list of tables: unpack it first")
			}
			a.r, a.size = bufio.NewReaderSize(io.NewSectionReader(d.source.file, list.at, list.size), 64<<10), list.size
		}
	}
	entries, err := a.head(&d.facts)
	if errors.Is(err, errUnfinished) {
		return refuse("is a pg_dump archive cut short in its list of tables: nothing in it can be read")
	}
	if err != nil {
		return err
	}
	d.facts.Compression = string(a.how)
	if a.how == zlibbed {
		d.facts.Compression = string(gzipped)
	}
	if d.members != nil {
		// Each file says by its name how it is packed.
		d.facts.Compression = string(unpacked)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	st := &state{}
	byID := map[int64]*Table{}
	for _, e := range entries {
		if err := d.takeEntry(a, e, st, byID); err != nil {
			return err
		}
	}
	if err := readable(postgres, st.encoding); err != nil {
		return refuse("%s", err)
	}
	any := false
	for _, t := range d.tables {
		t.state = st
		any = any || t.lazy
		t.none = !t.lazy
	}
	d.facts.StructureOnly = !any && len(d.tables) > 0
	for _, t := range d.tables {
		if t.none && !t.empty() && any {
			d.note(NoRows, 0, t.Name, nil)
		}
	}
	if d.members == nil {
		d.background(func() error { return d.walk(a, entries, byID) })
		return nil
	}
	var tables []*Table
	d.total = a.size
	d.done.Store(a.size)
	for _, e := range entries {
		t := byID[e.id]
		if t == nil {
			continue
		}
		tables = append(tables, t)
		if t.member != nil {
			d.total += t.member.size
			if t.member.how != unpacked {
				d.facts.Compression = string(t.member.how)
			}
		}
	}
	d.background(func() error { return d.readMembers(tables) })
	return nil
}

func (a *archive) head(facts *Facts) ([]entry, error) {
	var h [8]byte
	if err := a.read(h[:]); err != nil {
		return nil, err
	}
	major, minor := int(h[5]), int(h[6])
	a.version = minor
	switch {
	case major > 1 || minor > newestArchive:
		return nil, refuse("is a pg_dump archive of version %d.%d, newer than this dbSelect reads. Update dbSelect", major, minor)
	case major < 1 || minor < oldestArchive:
		return nil, refuse("is a pg_dump archive of version %d.%d, older than dbSelect reads", major, minor)
	}
	var sizes [3]byte
	if err := a.read(sizes[:]); err != nil {
		return nil, err
	}
	a.integer, a.offset = int(sizes[0]), int(sizes[1])
	if a.integer < 1 || a.integer > 8 || a.offset < 1 || a.offset > 8 {
		return nil, refuse("is a pg_dump archive whose header is damaged")
	}
	switch {
	case a.members == nil && sizes[2] == besideFormat:
		return nil, refuse("is the list of a pg_dump folder, under another name than toc.dat. Open the folder")
	case a.members == nil && sizes[2] != customFormat, a.members != nil && sizes[2] != besideFormat:
		return nil, refuse("is a pg_dump archive of a layout dbSelect does not know")
	}
	if a.version >= 15 {
		how, err := a.byte()
		if err != nil {
			return nil, err
		}
		if int(how) > 3 {
			return nil, refuse("is a pg_dump archive compressed in a way dbSelect does not know")
		}
		a.how = []packing{unpacked, zlibbed, lz4ed, zstded}[how]
	} else {
		level, err := a.number()
		if err != nil {
			return nil, err
		}
		a.how = zlibbed
		if level == 0 {
			a.how = unpacked
		}
	}
	var made [7]int64
	for i := range made {
		var err error
		if made[i], err = a.number(); err != nil {
			return nil, err
		}
	}
	facts.MadeAt = time.Date(int(1900+made[5]), time.Month(made[4]+1), int(made[3]), int(made[2]), int(made[1]), int(made[0]), 0, time.UTC).Format("2006-01-02 15:04:05")
	var server, tool string
	if err := a.texts(&facts.Database, &server, &tool); err != nil {
		return nil, err
	}
	facts.Database, facts.Server, facts.MadeBy = valid([]byte(facts.Database)), "PostgreSQL "+valid([]byte(server)), "pg_dump "+valid([]byte(tool))
	n, err := a.number()
	if err != nil {
		return nil, err
	}
	if n < 0 || n > maxEntries {
		return nil, refuse("is a pg_dump archive whose list of tables is damaged")
	}
	var out []entry
	for range n {
		e, err := a.entry()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func (a *archive) entry() (entry, error) {
	var e entry
	var err error
	if e.id, err = a.number(); err != nil {
		return e, err
	}
	dumped, err := a.number()
	if err != nil {
		return e, err
	}
	var oid, table, drop, space, method, owner, oids string
	if err := a.texts(&table, &oid, &e.tag, &e.what); err != nil {
		return e, err
	}
	if _, err := a.number(); err != nil {
		return e, err
	}
	if err := a.texts(&e.sql, &drop, &e.copy, &e.schema, &space); err != nil {
		return e, err
	}
	if a.version >= 14 {
		if err := a.texts(&method); err != nil {
			return e, err
		}
	}
	if a.version >= 16 {
		if _, err := a.number(); err != nil {
			return e, err
		}
	}
	if err := a.texts(&owner, &oids); err != nil {
		return e, err
	}
	for {
		_, more, err := a.text()
		if err != nil {
			return e, err
		}
		if !more {
			break
		}
	}
	if a.members != nil {
		return e, a.texts(&e.file)
	}
	flag, err := a.byte()
	if err != nil {
		return e, err
	}
	var b [8]byte
	if err := a.read(b[:a.offset]); err != nil {
		return e, err
	}
	switch flag {
	case placeSet:
		e.place, e.placed = int64(binary.LittleEndian.Uint64(b[:])), true
		if e.place < 0 {
			return e, refuse("is a pg_dump archive whose list of tables is damaged")
		}
	case placeNone:
	case 1:
		e.unplaced = dumped != 0
	default:
		return e, refuse("is a pg_dump archive whose list of tables is damaged")
	}
	e.data = e.placed || e.unplaced
	return e, nil
}

// takeEntry takes in one of the list's entries. It is called under the lock.
func (d *Dump) takeEntry(a *archive, e entry, st *state, byID map[int64]*Table) error {
	if e.what == "TABLE DATA" || e.what == "BLOBS" || e.what == "BLOB" || e.what == "BLOB METADATA" || e.what == "LARGE OBJECT" || e.what == "BLOB COMMENTS" {
		if e.what != "TABLE DATA" {
			d.note(LargeObject, 0, e.tag, []byte(e.sql))
			return nil
		}
		t := d.byName[key(st.database, e.schema, e.tag)]
		names, columns := []string(nil), []string(nil)
		if e.copy != "" {
			r := newReader(overText([]byte(e.copy+"\n")), postgres, *st)
			it, err := r.next()
			if err != nil || it.kind != itemRows || r.body == nil || r.body.unreadable {
				d.note(Statement, 0, e.tag, []byte(e.copy))
				return nil
			}
			names, columns = it.name, r.body.columns
		}
		if len(names) > 0 {
			// Its rows may be loaded through the table it is a part of.
			if through := d.table(names, st); through != nil && through != t && t != nil {
				d.attachRows(through, t)
			}
		}
		if t == nil {
			t = &Table{dump: d}
			t.Schema, t.Name = e.schema, valid([]byte(e.tag))
			for _, name := range columns {
				t.Columns = append(t.Columns, Column{Name: valid([]byte(name))})
			}
			d.facts.DataOnly = true
			if e.copy == "" {
				d.note(Statement, 0, e.tag+": rows with neither a definition nor the names of their columns", nil)
				return nil
			}
			if err := d.addTable(t); err != nil {
				return err
			}
		}
		if t.lazy {
			d.note(Statement, 0, "a second set of rows for "+t.Name, nil)
			return nil
		}
		t.lazy, t.reached = true, true
		t.copied, t.copies = e.copy != "", columns
		byID[e.id] = t
		if a.members != nil {
			m, err := a.members.find(e.file)
			if err != nil {
				return err
			}
			if t.file = e.file; m == nil {
				t.missing = true
				return nil
			}
			m.inserts = !t.copied
			m.keeps(d.room)
			t.stream, t.member, t.file = m, m, m.name
			return nil
		}
		b := &blocks{source: d.source, archive: *a, dump: d, id: e.id, place: e.place, placed: e.placed}
		if a.how != unpacked {
			b.points = d.room.points(a.how, b.raw)
		}
		t.stream = b
		return nil
	}
	if e.sql == "" {
		return nil
	}
	s := newScanner(bytes.NewReader([]byte(e.sql)), 0, longestStatement)
	r := newReader(s, postgres, *st)
	for {
		it, err := r.next()
		if err != nil {
			d.note(Statement, 0, e.what+" "+e.tag, []byte(e.sql))
			return nil
		}
		switch it.kind {
		case itemEnd:
			*st = r.state
			if st.encoding != "" {
				d.facts.Encoding = encodingName(postgres, st.encoding)
			}
			return nil
		case itemStatement:
			it.line = 0
			// An old dump names a table without its schema, which its entry has.
			if st.schema = e.schema; st.schema == "" {
				st.schema = r.state.schema
			}
			own := r.state
			own.schema = st.schema
			if err := d.statement(r.decode(it.text), it, &own); err != nil {
				return err
			}
		case itemRows:
			d.note(Statement, 0, e.what+" "+e.tag, []byte(e.sql))
			return nil
		}
	}
}

// attachRows has a table show rows that the dump holds under one of its parts, which are both's already where the dump
// says it is one.
func (d *Dump) attachRows(parent, part *Table) {
	if part.parent == nil {
		d.attach(parent, part)
	}
}

// walk reads the archive's blocks: every one where the list does not say where each is, for a pipe can't be gone back
// in, else those of the last, whose end is the archive's.
func (d *Dump) walk(a *archive, entries []entry, byID map[int64]*Table) error {
	first := a.at
	var last entry
	unplaced, beyond := false, false
	for _, e := range entries {
		if e.placed && e.place >= last.place {
			last = e
		}
		unplaced = unplaced || e.unplaced
		if e.placed && e.place >= d.source.size {
			beyond = true
			d.mu.Lock()
			if t := byID[e.id]; t != nil {
				t.missing = true
			}
			d.mu.Unlock()
		}
	}
	if beyond {
		d.done.Store(d.source.size)
		return errUnfinished
	}
	found := map[int64]bool{}
	at := first
	if !unplaced {
		if !last.placed {
			d.done.Store(d.source.size)
			d.mu.Lock()
			d.ended = true
			d.mu.Unlock()
			return nil
		}
		at = last.place
	}
	w := *a
	ctx := &live{Context: d.ctx}
	w.r, w.at = bufio.NewReaderSize(&until{ctx, d.source.section(at, nil)}, 256<<10), at
	left := func(err error) error {
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, e := range entries {
			if t := byID[e.id]; t != nil && e.unplaced && !found[e.id] {
				t.missing = true
			}
		}
		d.wake()
		return err
	}
	for w.at < d.source.size {
		if err := d.unlessStopped(); err != nil {
			return err
		}
		start := w.at
		if b, _ := w.r.Peek(1); unplaced && len(b) == 1 && b[0] == 0 {
			if err := w.listAgain(entries); err != nil {
				return left(err)
			}
			break
		}
		kind, err := w.byte()
		if err != nil {
			return left(err)
		}
		id, err := w.number()
		if err != nil {
			return left(err)
		}
		if t := byID[id]; t != nil && !found[id] {
			d.mu.Lock()
			t.stream.(*blocks).found(start)
			d.reading(t)
			d.wake()
			d.mu.Unlock()
		}
		found[id] = true
		switch kind {
		case dataBlock:
			err = w.skipChunks(d)
		case blobsBlock:
			for {
				var oid int64
				if oid, err = w.number(); err != nil || oid == 0 {
					break
				}
				if err = w.skipChunks(d); err != nil {
					break
				}
			}
		default:
			d.mu.Lock()
			d.note(UnknownBlock, 0, fmt.Sprintf("a block of kind %d at byte %d", kind, start), nil)
			d.mu.Unlock()
			return left(fmt.Errorf("a block at byte %d is of a kind dbSelect does not know", start))
		}
		if err != nil {
			d.mu.Lock()
			if t := byID[id]; t != nil && errors.Is(err, errUnfinished) {
				t.short, t.finished = true, true
			}
			d.mu.Unlock()
			return left(err)
		}
	}
	d.done.Store(d.source.size)
	if unplaced && len(found) == 0 && len(byID) > 0 {
		return left(errUnfinished)
	}
	d.mu.Lock()
	d.ended = true
	d.mu.Unlock()
	for _, e := range entries {
		if e.unplaced && byID[e.id] != nil && !found[e.id] {
			return left(errUnfinished)
		}
	}
	return nil
}

// listAgain reads past the list that pg_dump of 16 and later writes again after the last block, with each place in it,
// where its output is a file that the shell opened: it goes back to write over the first, but the file is appended to.
func (a *archive) listAgain(entries []entry) error {
	start := a.at
	unknown := fmt.Errorf("a block at byte %d is of a kind dbSelect does not know", start)
	n, err := a.number()
	if err != nil {
		return err
	}
	if n != int64(len(entries)) {
		return unknown
	}
	a.held = 0
	for _, e := range entries {
		again, err := a.entry()
		if err != nil {
			return err
		}
		if again.id != e.id || again.what != e.what || again.tag != e.tag {
			return unknown
		}
	}
	if a.at != a.size {
		return unknown
	}
	return nil
}

// skipChunks reads past a block's chunks, which end with one of no length.
func (a *archive) skipChunks(d *Dump) error {
	for {
		n, err := a.number()
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		if n < 0 || n > a.size-a.at {
			if n < 0 {
				return errors.New("a block's length is damaged")
			}
			a.at = a.size
			return errUnfinished
		}
		if n > int64(a.r.Buffered()) {
			// Past what is held, the file is entered again further on.
			a.at += n
			a.r.Reset(&until{&live{Context: d.ctx}, d.source.section(a.at, nil)})
		} else if _, err := a.r.Discard(int(n)); err != nil {
			return err
		} else {
			a.at += n
		}
		d.done.Store(a.at)
	}
}

// blocks is the rows of one table in an archive.
type blocks struct {
	*source
	archive archive
	dump    *Dump
	id      int64
	place   int64
	placed  bool
	points  *points

	mu sync.Mutex
	// chunks are some of those the rows are in, by where each begins in the rows and in the file.
	chunks []chunk
}

type chunk struct{ in, at int64 }

// chunkEvery is how much of a table's rows is between two of its chunks that are kept, as they are in the file.
const chunkEvery = 1 << 20

func (b *blocks) seeks() bool { return false }

func (b *blocks) apart() bool { return b.points.many() }

func (b *blocks) spans() bool { return b.points.spans() }

func (b *blocks) base(at int64) int64 {
	if b.points == nil {
		return b.before(at).in
	}
	return b.points.base(at)
}

// found says where the rows are, where the list does not. It is called under the dump's lock.
func (b *blocks) found(at int64) {
	if !b.placed {
		b.place, b.placed = at, true
	}
}

func (b *blocks) open(ctx *live, at int64) (io.ReadCloser, int64, error) {
	if b.points != nil {
		return b.points.open(ctx, at)
	}
	at = b.before(at).in
	r, err := b.raw(ctx, at)
	return r, at, err
}

// before is the last chunk known that begins at a place or before it, and none where that is the first.
func (b *blocks) before(in int64) chunk {
	b.mu.Lock()
	defer b.mu.Unlock()
	if i := sort.Search(len(b.chunks), func(i int) bool { return b.chunks[i].in > in }); i > 0 {
		return b.chunks[i-1]
	}
	return chunk{}
}

// passes keeps a chunk's place.
func (b *blocks) passes(c chunk) {
	b.mu.Lock()
	defer b.mu.Unlock()
	last := int64(0)
	if n := len(b.chunks); n > 0 {
		last = b.chunks[n-1].in
	}
	if c.in-last >= chunkEvery {
		b.chunks = append(b.chunks, c)
	}
}

// raw reads the rows as the chunks have them, from a place in them on.
func (b *blocks) raw(ctx *live, in int64) (io.ReadCloser, error) {
	if err := b.dump.wait(ctx, func() (bool, error) {
		if !b.placed && b.dump.state != Reading && b.dump.state != Stopped {
			return false, errUnfinished
		}
		if !b.placed && b.dump.state == Stopped {
			return false, ErrStopped
		}
		return b.placed, nil
	}); err != nil {
		return nil, err
	}
	a, from := b.archive, b.before(in)
	a.at = from.at
	if from == (chunk{}) {
		a.at = b.place
	}
	a.r = bufio.NewReaderSize(&until{ctx, b.section(a.at, nil)}, 64<<10)
	if from == (chunk{}) {
		kind, err := a.byte()
		if err != nil {
			return nil, err
		}
		id, err := a.number()
		if err != nil {
			return nil, err
		}
		if kind != dataBlock || id != b.id {
			return nil, errors.New("the archive's list names a place that is another's")
		}
	}
	r := &chunks{a: &a, blocks: b, in: from.in}
	if _, err := io.CopyN(io.Discard, r, in-from.in); err != nil {
		return nil, inside(err)
	}
	return io.NopCloser(r), nil
}

// chunks reads a block's chunks as one.
type chunks struct {
	a      *archive
	blocks *blocks
	// in is the place in the rows, and left how much of the chunk is left.
	in, left int64
	done     bool
}

func (c *chunks) Read(p []byte) (int, error) {
	for c.left == 0 {
		if c.done {
			return 0, io.EOF
		}
		c.blocks.passes(chunk{c.in, c.a.at})
		n, err := c.a.number()
		if err != nil {
			return 0, err
		}
		if n < 0 || n > c.a.size-c.a.at {
			return 0, errUnfinished
		}
		c.left, c.done = n, n == 0
	}
	n, err := c.a.r.Read(p[:min(int64(len(p)), c.left)])
	c.a.at += int64(n)
	c.in += int64(n)
	c.left -= int64(n)
	if errors.Is(err, io.EOF) {
		err = errUnfinished
	}
	return n, err
}
