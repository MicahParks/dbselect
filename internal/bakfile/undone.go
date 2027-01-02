package bakfile

import (
	"context"
	"errors"
	"runtime"
	"sync"

	"github.com/MicahParks/dbselect/internal/crash"
)

// Under accelerated recovery a rollback leaves the rows a transaction wrote as they are, and readers go by a list of the
// transactions that don't count until a cleaner has put the rows back. Each row says which transaction wrote it last, and
// whether it deleted it. Every checkpoint writes the list to the log, and the log has what joins it after, so the log of
// a backup, which begins at a checkpoint, says which transactions RESTORE would take back. A table that holds no row of
// one of them is as RESTORE gives it. The versions themselves are not read: a table that holds one is in doubt.
const (
	logBegin           = 0x80
	logCheckpointBegin = 0x96
	logCheckpointList  = 0x98
	logCheckpointEnd   = 0x99
	logAbortPart       = 0xF4

	// What a checkpoint's list is of, and how an aborted transaction was left: to the cleaner, or put back at once.
	logRunning      = 0x00
	logLeft         = 0x16
	logBootPage     = 0x17
	logLeftPart     = 0x26
	checkpointEntry = 80

	tagSize = 14

	doubtLeft    = "The table holds rows of transactions that were rolled back, which RESTORE would put back to what they were. Accelerated recovery does that some time after the rollback."
	doubtChecked = "Whether the table holds rows of transactions that were rolled back can't be told, since not all of its pages can be read."
)

// undone are the transactions of a log under accelerated recovery that RESTORE would take back.
type undone struct {
	// left are those that were aborted, or had a part rolled back, and whose rows may be in the pages.
	left map[uint64]bool
	// begun are those the log has the beginning of, and running those a checkpoint found, without those that ended.
	begun, running map[uint64]bool
	// ended are those that ended since a checkpoint began, which its list may still have.
	ended map[uint64]bool
	// lists is how many checkpoints are whole, and within one that is being read.
	lists  int
	within bool
	// unknown is a list, or too long a one, that can't be read.
	unknown bool
}

func newUndone() *undone {
	return &undone{left: map[uint64]bool{}, begun: map[uint64]bool{}, running: map[uint64]bool{}, ended: map[uint64]bool{}}
}

func (u *undone) add(to map[uint64]bool, transaction uint64) {
	if len(to) == changesMost {
		u.unknown = true
		return
	}
	to[transaction] = true
}

func (u *undone) end(transaction uint64) {
	delete(u.begun, transaction)
	delete(u.running, transaction)
	if u.within {
		u.add(u.ended, transaction)
	}
}

// record takes what a record of the log says of a transaction.
func (u *undone) record(op, where byte, transaction uint64, r []byte) {
	switch op {
	case logBegin:
		u.add(u.begun, transaction)
	case logCommit:
		u.end(transaction)
	case logAbort:
		if u.end(transaction); where == logLeft {
			u.add(u.left, transaction)
		} else if where != 0 {
			u.unknown = true
		}
	case logAbortPart:
		u.add(u.left, transaction)
	case logCheckpointBegin:
		u.within = true
		clear(u.ended)
	case logCheckpointEnd:
		if u.within {
			u.lists++
		}
		u.within = false
	case logCheckpointList:
		if where != logBootPage {
			u.list(where, r)
		}
	}
}

func (u *undone) list(where byte, r []byte) {
	if where != logRunning && where != logLeft && where != logLeftPart || u16(r, 2) != 24 {
		u.unknown = true
		return
	}
	at := 26 + 2*u16(r, 24)
	at = (at + 3) &^ 3
	for i := range u16(r, 24) {
		size := u16(r, 26+2*i)
		if size%checkpointEntry != 0 {
			u.unknown = true
			return
		}
		for ; size > 0; size -= checkpointEntry {
			transaction := uint64(u32(r, at)) | uint64(u16(r, at+4))<<32
			at += checkpointEntry
			if where != logRunning {
				u.add(u.left, transaction)
			} else if !u.ended[transaction] {
				u.add(u.running, transaction)
			}
		}
	}
}

// settle is why no table is certain once the log is read, and "" where the transactions are known. What one wrote that
// had not ended is as if it was rolled back.
func (u *undone) settle() string {
	if u.unknown || u.lists == 0 {
		return doubtOld
	}
	for _, open := range []map[uint64]bool{u.running, u.begun} {
		for transaction := range open {
			u.add(u.left, transaction)
		}
	}
	if u.unknown {
		return doubtOld
	}
	return ""
}

// writer is the transaction that wrote a record of a page last, and false where it does not say.
func writer(b []byte) (transaction uint64, ok bool) {
	at := 0
	switch {
	case b[0]&1 != 0:
		if b[0]&2 == 0 {
			return 0, false
		}
		at = packedEnd(b)
	case b[0]&0x40 == 0:
		return 0, false
	default:
		switch b[0] >> 1 & 7 {
		case recordStub:
			at = stubSize
		case recordBlob:
			at = u16(b, 2)
		default:
			at = plainEnd(b)
		}
	}
	tag := b[at : at+tagSize]
	return uint64(u32(tag, 8)) | uint64(u16(tag, 12))<<32, true
}

// stubSize is how long a pointer to where a row has moved is.
const stubSize = 9

// plainEnd is how long a row is without its tag.
func plainEnd(b []byte) int {
	at := u16(b, 2)
	if b[0]&0x10 != 0 {
		at += 2 + (u16(b, at)+7)/8
	}
	if b[0]&0x20 != 0 {
		if many := u16(b, at); many > 0 {
			return u16(b, at+2*many) & 0x7FFF
		}
		at += 2
	}
	return at
}

// packedEnd is how long a compressed row is without its tag.
func packedEnd(b []byte) int {
	at := 1
	n := int(b[at])
	at++
	if n&0x80 != 0 {
		n = n&0x7F<<8 | int(b[at])
		at++
	}
	codes := b[at : at+(n+1)/2]
	shares := max((n+packedShare-1)/packedShare-1, 0)
	at += len(codes) + shares
	for i := range n {
		switch code := codes[i/2] >> (4 * (i & 1)) & 15; {
		case code >= 2 && code <= 9:
			at += int(code) - 1
		case code == packedSymbol:
			at++
		}
	}
	if b[0]&0x20 == 0 {
		return at
	}
	many := u16(b, at+1)
	end := 0
	if many > 0 {
		end = u16(b, at+3+2*(many-1)) & 0x7FFF
	}
	return at + 3 + 2*many + shares + end
}

// holds reports a page that has a record which one of the transactions wrote.
func (p page) holds(left map[uint64]bool) (found bool, err error) {
	defer guard(&err, func() string { return "page " + p.id().String() })
	end := p.slotArray()
	for i := range p.slots() {
		at := p.slot(i)
		if at < pageHeader {
			continue
		}
		if transaction, ok := writer(p[at:end]); ok && left[transaction] {
			return true, nil
		}
	}
	return false, nil
}

// checkedTogether is how many pages are looked through by one goroutine at a time.
const checkedTogether = 256

var errHolds = errors.New("a row of a transaction that was rolled back")

// holds reports units that have a record which one of the transactions wrote, in any of their pages.
func (d *Database) holds(ctx context.Context, units []*allocUnit, left map[uint64]bool) (bool, error) {
	if len(left) == 0 {
		return false, nil
	}
	group, within := crash.WithContext(ctx)
	group.SetLimit(runtime.GOMAXPROCS(0))
	look := func(unit uint64, pages []pageID) {
		group.Go(func() error {
			for _, id := range pages {
				if err := within.Err(); err != nil {
					return err
				}
				if d.closed.Load() {
					return errClosed
				}
				p, err := d.store.read(id)
				if err != nil {
					return err
				}
				if p.unit() != unit {
					return damaged("page %s is another table's", id)
				}
				if kind := p.kind(); kind != pageData && kind != pageTextMix && kind != pageTextTree {
					continue
				}
				if found, err := p.holds(left); err != nil {
					return err
				} else if found {
					return errHolds
				}
			}
			return nil
		})
	}
	var listing error
	for _, unit := range units {
		maps, err := d.store.pagesOf(unit.iam, unit.id)
		if err != nil {
			listing = err
			break
		}
		var pages []pageID
		err = d.store.each(within, maps, func(id pageID) error {
			if pages = append(pages, id); len(pages) == checkedTogether {
				look(unit.id, pages)
				pages = nil
			}
			return within.Err()
		})
		look(unit.id, pages)
		if err != nil {
			listing = err
			break
		}
	}
	err := group.Wait()
	if errors.Is(err, errHolds) {
		return true, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err == nil {
		err = listing
	}
	return false, err
}

// checked keeps what was found of a table, which takes a read of all its pages.
type checked struct {
	sync.Mutex
	done  bool
	doubt string
}

// leftRows is why the table may hold rows of transactions that were rolled back, and "" where it holds none.
func (t *Table) leftRows(ctx context.Context) (string, error) {
	t.checked.Lock()
	defer t.checked.Unlock()
	if t.checked.done {
		return t.checked.doubt, nil
	}
	found, err := t.db.holds(ctx, t.db.catalog.ownUnits(t.id), t.db.consistent.left)
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.Is(err, errClosed) || t.db.closed.Load():
		return "", errClosed
	case err != nil:
		t.checked.doubt = doubtChecked
	case found:
		t.checked.doubt = doubtLeft
	}
	t.checked.done = true
	return t.checked.doubt, nil
}

// ownUnits are where a table's rows and long values are, without its other indexes.
func (c *catalog) ownUnits(table int32) []*allocUnit {
	var out []*allocUnit
	for _, s := range c.base[table] {
		for _, u := range []*allocUnit{s.inRow, s.lob, s.over} {
			if s.index <= 1 && u != nil {
				out = append(out, u)
			}
		}
	}
	return out
}

// readUnits are where the rows are of the system tables that were read.
func (c *catalog) readUnits() []*allocUnit {
	seen := map[int32]bool{}
	var out []*allocUnit
	c.reads.Range(func(unit, _ any) bool {
		u := c.units[unit.(uint64)]
		if u == nil {
			return true
		}
		s := c.rowsets[u.rowset]
		if s == nil {
			out = append(out, u)
		} else if o := c.objects[s.object]; o != nil && o.kind == "S" && !seen[s.object] {
			seen[s.object] = true
			out = append(out, c.ownUnits(s.object)...)
		}
		return true
	})
	return out
}

// leftKeys is where a row of a system table says what it is of: a table or what belongs to one, or else a rowset of it.
// The first two say that of the others, and a row of any other system table may be of every table.
var leftKeys = []struct {
	table, column string
	rowset        bool
}{
	{"sysrowsets", "idmajor", false}, {"sysschobjs", "id", false}, {"sysallocunits", "ownerid", true}, {"sysrscols", "rsid", true},
	{"syscolpars", "id", false}, {"sysidxstats", "id", false}, {"sysiscols", "idmajor", false}, {"sysobjvalues", "objid", false},
	{"sysseobjvalues", "id", true}, {"sysxprops", "id", false}, {"syscsrowgroups", "hobt_id", true},
	{"syscscolsegments", "hobt_id", true}, {"syscsdictionaries", "hobt_id", true},
}

// recordDeleted is a row that was deleted, and is as it was but for its first byte.
const recordDeleted = 6

// leftOf finds which tables the system rows are of that the transactions wrote, and is false where that is not known, or
// where one is of no table that is listed: of one that was dropped, or of a view.
func (c *catalog) leftOf(listed map[int32]bool, left map[uint64]bool) (tables map[int32]bool, known bool, err error) {
	tables = map[int32]bool{}
	rowsets, parents := map[int64]int32{}, map[int32]int32{}
	for _, key := range leftKeys {
		o := c.system[key.table]
		if o == nil {
			continue
		}
		at, size := 0, 0
		fixed := map[string]int{}
		for _, s := range c.base[o.id] {
			if s.index > 1 {
				continue
			}
			for _, p := range c.stored[s.id] {
				for _, column := range c.columns[o.id] {
					if column.id == p.id && !p.dropped() && p.offset > 0 {
						if fixed[column.name] = p.offset; column.name == key.column {
							at, size = p.offset, p.width()
						}
					}
				}
			}
		}
		if at == 0 || size != 4 && size != 8 {
			return nil, false, nil
		}
		whole := true
		look := func(b []byte) {
			if writer, ok := writer(b); !ok || !left[writer] {
				return
			}
			if kind := b[0] >> 1 & 7; b[0]&1 != 0 || kind != recordRow && kind != recordDeleted || at+size > u16(b, 2) {
				whole = false
				return
			}
			of := int64(i32(b, at))
			if size == 8 {
				of = i64(b, at)
			}
			switch {
			case key.rowset:
				table, ok := rowsets[of]
				if s := c.rowsets[of]; !ok && s != nil {
					table, ok = s.object, true
				}
				if !ok {
					whole = false
					return
				}
				of = int64(table)
			case key.table == "sysrowsets":
				rowsets[i64(b, 4)] = int32(of)
			case key.table == "sysschobjs":
				parents[int32(of)] = i32(b, fixed["pid"])
			}
			id := int32(of)
			if parent, ok := parents[id]; ok && parent != 0 {
				id = parent
			} else if o := c.objects[id]; !ok && o != nil && o.parent != 0 {
				id = o.parent
			}
			if !listed[id] {
				whole = false
				return
			}
			tables[id] = true
		}
		for _, s := range c.base[o.id] {
			if s.index > 1 || s.inRow == nil {
				continue
			}
			err := c.walk(s.inRow, func(p page) (err error) {
				defer guard(&err, func() string { return "the system table " + key.table })
				for i := range p.slots() {
					if at := p.slot(i); at >= pageHeader && whole {
						look(p[at:p.slotArray()])
					}
				}
				return nil
			})
			if err != nil {
				return nil, false, err
			}
		}
		if !whole {
			return nil, false, nil
		}
	}
	return tables, true, nil
}

// systemLeft is why no table is certain, where the system tables hold rows of transactions that were rolled back and it
// is not known of which tables, and else says which those are.
func (d *Database) systemLeft(ctx context.Context) (why string, tables map[int32]bool, err error) {
	// A columnstore's are read when its rows are.
	_ = d.columnstores.load(ctx, d)
	c := *d.catalog
	c.ctx = ctx
	known := map[int32]bool{}
	for _, key := range leftKeys {
		if o := c.system[key.table]; o != nil {
			known[o.id] = true
		}
	}
	var of, others []*allocUnit
	for _, u := range c.readUnits() {
		if s := c.rowsets[u.rowset]; s != nil && known[s.object] {
			of = append(of, u)
		} else {
			others = append(others, u)
		}
	}
	found, err := d.holds(ctx, others, d.consistent.left)
	if err == nil && !found {
		if found, err = d.holds(ctx, of, d.consistent.left); err == nil && found {
			listed := map[int32]bool{}
			for _, t := range d.Tables {
				listed[t.id] = true
			}
			var whole bool
			if tables, whole, err = c.leftOf(listed, d.consistent.left); whole && len(tables) > 0 {
				found = false
			}
		}
	}
	switch {
	case errors.Is(err, errClosed) || d.closed.Load():
		return "", nil, errClosed
	case err != nil:
		return doubtOld, nil, nil
	case found:
		return doubtCatalog, nil, nil
	}
	return "", tables, nil
}

const (
	doubtCatalog = "A change to the database's tables was rolled back shortly before the backup, and under accelerated recovery the backup may hold a part of it."
	doubtAltered = "A change to the table itself was rolled back shortly before the backup, or a load of many rows was, and the backup holds a part of it. RESTORE would take it back."
)
