package bakfile

import (
	"cmp"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"sync"

	"github.com/MicahParks/dbselect/internal/crash"
)

// A backup copies the database's pages while it is written to, and with them the log from before it began to its end,
// by which RESTORE makes the pages one moment's. The log is not replayed here. It says instead which tables it would
// change: those with a row written later than the copy of its page, or by a transaction that had not ended. Under a
// differential backup the full one's log is replayed too, and what it changes may be in neither's pages.
const (
	logSector    = 512
	logUnit      = 64 << 10
	logEncrypted = 0x4
	// changesMost is how many changed pages are told apart. Past it, a table is taken as changed at its first.
	changesMost = 4 << 20
	doubtLog    = "The backup's log can't be read to its end, so whether the table was written to while the backup was taken is not known."
	doubtRows   = "The table was written to while the backup was taken: RESTORE would add, change, or remove some of these rows."
	doubtTables = "The database's tables were changed while the backup was taken, and RESTORE may give others, or other rows."
	doubtStaged = "The table keeps the old rows of a memory-optimized table, and the latest of them may still be where that table's rows are, which dbSelect does not read. RESTORE gives them all."
	doubtOld    = "The database uses accelerated recovery, and the backup doesn't say which of its rows are of transactions that were rolled back."
)

// The operations of the log that matter here.
const (
	logFormat    = 0x01
	logInsert    = 0x02
	logDelete    = 0x03
	logModify    = 0x04
	logModifyAll = 0x06
	logSetBits   = 0x07
	logSplit     = 0x0B
	logCommit    = 0x81
	logAbort     = 0x82
	logInIAM     = 0x0A
)

type consistency struct {
	once sync.Once
	done chan struct{}
	err  error
	// all is why no table is certain, and units those that RESTORE would change.
	all   string
	units map[uint64]bool
	// left are the transactions whose rows don't count, under accelerated recovery.
	left map[uint64]bool
	// altered are the tables that the system tables hold such rows of.
	altered map[int32]bool
}

// Doubt says why a table's rows may not be those RESTORE would give, and is "" where they are. It reads the backup's log
// the first time.
func (t *Table) Doubt(ctx context.Context) (string, error) {
	d := t.db
	d.consistent.once.Do(func() {
		crash.Go(func() {
			defer close(d.consistent.done)
			defer crash.Reported(&d.consistent.err)
			d.consistent.err = d.judge()
		})
	})
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-d.consistent.done:
	}
	switch c := &d.consistent; {
	case c.err != nil:
		return "", c.err
	case c.all != "":
		return c.all, nil
	default:
		for _, u := range d.catalog.ownUnits(t.id) {
			if c.units[u.id] {
				return doubtRows, nil
			}
		}
		if c.altered[t.id] {
			return doubtAltered, nil
		}
		if t.staged {
			return doubtStaged, nil
		}
		return t.leftRows(ctx)
	}
}

type change struct {
	page pageID
	unit uint64
}

type changes struct {
	last  LSN
	pages map[change]LSN
	// maps are the last changes of the pages that say which pages are in use.
	maps  map[pageID]LSN
	open  map[uint64]map[uint64]bool
	units map[uint64]bool
	// reached is the last record read, and size its block's.
	reached LSN
	size    int
	undone  *undone
}

func (d *Database) judge() error {
	c := &d.consistent
	c.units = map[uint64]bool{}
	seen := &changes{pages: map[change]LSN{}, maps: map[pageID]LSN{}, units: c.units}
	for _, b := range d.layers {
		// A transaction that had not ended by the end of the full backup is in the differential one's log, or ended
		// before it, which changed its pages.
		seen.last, seen.reached, seen.size, seen.open = b.last, LSN{}, 0, map[uint64]map[uint64]bool{}
		// The last backup's checkpoint has all that don't count.
		seen.undone = newUndone()
		if err := d.readLog(b, seen); err != nil {
			if errors.Is(err, errClosed) || d.closed.Load() {
				return errClosed
			}
			c.all = doubtLog
			return nil
		}
		if !seen.whole() {
			c.all = doubtLog
			return nil
		}
	}
	if d.versioned {
		if c.all = seen.undone.settle(); c.all != "" {
			return nil
		}
	}
	// Where accelerated recovery was turned off a moment before, the rows are still to be put back.
	c.left = seen.undone.left
	for _, units := range seen.open {
		for unit := range units {
			c.units[unit] = true
		}
	}
	// In the order of the database, which is mostly the file's.
	order := slices.SortedFunc(maps.Keys(seen.pages), func(a, b change) int {
		return cmp.Or(cmp.Compare(a.page.file, b.page.file), cmp.Compare(a.page.page, b.page.page))
	})
	for _, at := range order {
		if c.units[at.unit] {
			continue
		}
		lsn := seen.pages[at]
		if d.closed.Load() {
			return errClosed
		}
		p, err := d.store.read(at.page)
		if (err != nil || p.lsn().less(lsn)) && !d.freed(seen, at.page) {
			c.units[at.unit] = true
		}
	}
	for _, unit := range []uint64{unitObjects, unitTypes, unitColumns, unitRowsets, unitAllocation} {
		if c.units[unit] {
			c.all = doubtTables
		}
	}
	if c.all == "" && len(c.left) > 0 {
		var err error
		c.all, c.altered, err = d.systemLeft(context.Background())
		return err
	}
	return nil
}

// freed is a page that no table has at the end of the backup either: the maps that say so are not older than the last
// that the log has of them.
func (d *Database) freed(c *changes, id pageID) bool {
	if len(c.maps) == changesMost {
		return false
	}
	for _, at := range []pageID{{id.file, max(id.page/pfsPages*pfsPages, 1)}, {id.file, max(id.page/gamPages*gamPages, 2)}} {
		if last, ok := c.maps[at]; ok {
			if p, err := d.store.read(at); err != nil || p.lsn().less(last) {
				return false
			}
		}
	}
	live, err := d.store.live(id)
	return err == nil && !live
}

// whole is a log that ends right before the first record that is not the backup's.
func (c *changes) whole() bool {
	switch {
	case c.last.zero() || c.reached.zero():
		return false
	case c.last.Slot > 1:
		return c.reached.File == c.last.File && c.reached.Block == c.last.Block && c.reached.Slot+1 == c.last.Slot
	case c.reached.File != c.last.File:
		return c.reached.File+1 == c.last.File
	}
	return c.reached.Block+uint32(c.size/logSector) == c.last.Block
}

// logRange is a run of the log, and where each file of a striped backup has its share.
type logRange struct {
	size, unit int64
	parts      []span
	readers    []io.ReaderAt
}

func (r *logRange) ReadAt(p []byte, off int64) (n int, err error) {
	for n < len(p) {
		at := off + int64(n)
		if at >= r.size {
			return n, io.EOF
		}
		size := int(min(int64(len(p)-n), r.size-at))
		file, from := 0, at
		if len(r.parts) > 1 {
			unit := at / r.unit
			file = int(unit % int64(len(r.parts)))
			from = unit/int64(len(r.parts))*r.unit + at%r.unit
			size = int(min(int64(size), r.unit-at%r.unit))
		}
		if from+int64(size) > r.parts[file].size {
			return n, io.ErrUnexpectedEOF
		}
		if _, err := r.readers[file].ReadAt(p[n:n+size], r.parts[file].at+from); err != nil {
			return n, err
		}
		n += size
	}
	return n, nil
}

var errLog = damaged("its log can't be read")

func (d *Database) readLog(b *backup, seen *changes) (err error) {
	defer guard(&err, func() string { return "its log" })
	var ranges []*logRange
	for i, stripe := range b.stripes {
		n := 0
		for k := range stripe.part.tape.blocks {
			block := &stripe.part.tape.blocks[k]
			if block.kind != "MSTL" || len(block.header) < 112 || u32(block.header, 92) == 0 {
				continue
			}
			if i == 0 {
				ranges = append(ranges, &logRange{size: i64(block.header, 68) - i64(block.header, 60), unit: int64(u32(block.header, 56))})
			}
			if n == len(ranges) {
				return errLog
			}
			r := ranges[n]
			if n++; r.size < 0 || len(b.stripes) > 1 && r.unit != logUnit {
				return errLog
			}
			held := span{}
			if len(block.log) > 1 {
				return errLog
			} else if len(block.log) == 1 {
				held = block.log[0]
			}
			r.parts, r.readers = append(r.parts, held), append(r.readers, stripe.part.reader)
		}
		if n != len(ranges) {
			return errLog
		}
	}
	if len(ranges) == 0 {
		return errLog
	}
	header := 72
	if d.version < 904 {
		header = 48
	}
	for _, r := range ranges {
		buffer := make([]byte, 0, chainRead)
		for at := int64(0); at < r.size; {
			if d.closed.Load() {
				return errClosed
			}
			buffer = buffer[:min(int64(cap(buffer)), r.size-at)]
			if _, err := r.ReadAt(buffer, at); err != nil {
				return err
			}
			read := 0
			for len(buffer)-read >= logSector {
				size := u16(buffer, read+6)
				if size == 0 || size%logSector != 0 {
					return errLog
				}
				if read+size > len(buffer) {
					break
				}
				if err := seen.block(buffer[read:read+size], header, d.store.deks); err != nil {
					return err
				}
				read += size
			}
			if read == 0 {
				return errLog
			}
			at += int64(read)
		}
	}
	return nil
}

func (c *changes) block(b []byte, header int, keys []*blockKey) error {
	// A sector's first byte tells whether it was written whole, and what stood there is kept at the block's end. An
	// encrypted block was encrypted before that.
	for k := 1; k < len(b)/logSector; k++ {
		b[logSector*k] = b[len(b)-1-k]
	}
	if u16(b, 8)&logEncrypted != 0 {
		// Nothing tells which of two keys a block is under.
		if len(keys) != 1 {
			return errLog
		}
		key := keys[0]
		iv := make([]byte, 16)
		copy(iv, b[12:24])
		size := key.block.BlockSize()
		if err := key.open(b[header:header+(len(b)-header)/size*size], iv); err != nil {
			return err
		}
	}
	count, end := u16(b, 2), u16(b, 4)
	if end < header+2*count || end > len(b) {
		return errLog
	}
	at := LSN{File: u32(b, 12), Block: u32(b, 16)}
	for i := range count {
		r := b[u16(b, end-2*(i+1)):end]
		at.Slot = uint16(i + 1)
		if !at.less(c.last) {
			return nil
		}
		c.reached, c.size = at, len(b)
		c.record(r, at)
	}
	return nil
}

func (c *changes) record(r []byte, at LSN) {
	if u16(r, 2) >= 30 && len(c.maps) < changesMost {
		// Whatever names a map's page is taken to change it.
		if id := pageIDAt(r, 24); id.page == 1 || id.page == 2 || id.page != 0 && (id.page%pfsPages == 0 || id.page%gamPages == 0) {
			c.maps[id] = at
		}
	}
	transaction := uint64(u32(r, 16)) | uint64(u16(r, 20))<<32
	c.undone.record(r[22], r[23], transaction, r)
	if transaction == 0 {
		return
	}
	switch op, where := r[22], r[23]; op {
	case logCommit, logAbort:
		delete(c.open, transaction)
		return
	case logInsert, logDelete, logModify, logModifyAll, logSplit, logFormat:
	case logSetBits:
		if where != logInIAM {
			return
		}
	default:
		return
	}
	if u16(r, 2) < 48 {
		return
	}
	unit := uint64(u16(r, 46))<<48 | uint64(u32(r, 32))<<16
	if c.open[transaction] == nil {
		c.open[transaction] = map[uint64]bool{}
	}
	c.open[transaction][unit] = true
	if c.units[unit] {
		return
	}
	if len(c.pages) == changesMost {
		c.units[unit] = true
		return
	}
	c.pages[change{pageIDAt(r, 24), unit}] = at
}
