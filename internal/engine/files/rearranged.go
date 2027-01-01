package files

import (
	"context"
	"hash/maphash"
	"math"
	"slices"

	"github.com/MicahParks/dbselect/internal/editbook"
)

// Excel sorts, shifts, and pastes cells apart from the rest of their rows. A row's key and number then stand beside the
// values of another, each of which reads as an edit of the wrong row. What follows tells such cells from typed ones.
const (
	// leastMoved is how many cells of one column are more than a swap made by hand.
	leastMoved = 3
	// mostShifted is how many cells deleted or inserted at once are looked for.
	mostShifted = 4
)

// typedCell is an edited cell of a row that is known. from is the one exported row that had its value, zero for none and
// for several, and left reports that the row no longer has it. now is zero for an empty cell.
type typedCell struct {
	row, from int32
	left      bool
	now       uint64
	// by is how far a number moved, not a number where it is none.
	by float64
}

var looseSeed = maphash.MakeSeed()

// looseSum stands for what Loose and LooseCell say, and is zero for nothing.
func looseSum(loose string) uint64 {
	if loose == "" {
		return 0
	}
	return max(maphash.String(looseSeed, loose), 1)
}

// even reports edits by one rule: the same value in each, or each number moved as far.
func even(cells []typedCell) bool {
	same, by := true, true
	for _, c := range cells[1:] {
		same = same && c.now == cells[0].now
		by = by && math.Abs(c.by-cells[0].by) <= 1e-9*max(1, math.Abs(c.by))
	}
	return same || by && cells[0].by == cells[0].by
}

func (e *edits) sumOf(mark, column int) uint64 {
	return looseSum(editbook.Loose(e.holds[column].Kind, &e.was.Row(mark)[e.at[column]]))
}

// rearranged finds the edits that may be another row's values, and leaves their rows unproven.
func (e *edits) rearranged(ctx context.Context) error {
	moved, found := make([]bool, e.compared), false
	// more are the rows with an edit in more than one column.
	more, once := map[int32]bool{}, map[int32]bool{}
	for _, cells := range e.typed {
		for _, c := range cells {
			if once[c.row] {
				more[c.row] = true
			}
			once[c.row] = true
		}
	}
	for i, cells := range e.typed {
		e.pasted(cells)
		if len(cells) < leastMoved && !slices.ContainsFunc(cells, func(c typedCell) bool { return more[c.row] }) {
			continue
		}
		if err := e.whence(ctx, i, cells); err != nil {
			return err
		}
		filled, from := 0, 0
		for _, c := range cells {
			if c.now != 0 {
				filled++
			}
			if c.from != 0 && c.left {
				from++
			}
		}
		if filled >= leastMoved && !even(cells) && (from >= leastMoved && 2*from >= filled || e.reordered(i, cells, filled)) {
			moved[i], found = true, true
		}
	}
	if !e.taken(moved, more) && !found {
		return ctx.Err()
	}
	for i, cells := range e.typed {
		if moved[i] {
			for _, c := range cells {
				edit := e.rows[c.row].Edit
				edit.Unproven, edit.Moved = true, moved
			}
		}
	}
	return ctx.Err()
}

// whence finds the exported row that each cell's value was of.
func (e *edits) whence(ctx context.Context, column int, cells []typedCell) error {
	had := make(map[uint64]int32, e.was.Len())
	for mark := 1; mark <= e.was.Len(); mark++ {
		if mark%4096 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		sum := e.sumOf(mark, column)
		if _, again := had[sum]; again {
			had[sum] = 0
		} else {
			had[sum] = int32(mark)
		}
	}
	edited := make(map[int]bool, len(cells))
	for _, c := range cells {
		edited[e.rows[c.row].known] = true
	}
	for i := range cells {
		if c := &cells[i]; c.now != 0 {
			c.from = had[c.now]
			c.left = edited[int(c.from)]
		}
	}
	return nil
}

// reordered reports a column whose values are many rows' each, and that was sorted or shifted by itself: every value's
// rows lie together as they did not before, or each row has what one a few lines off had.
func (e *edits) reordered(column int, cells []typedCell, filled int) bool {
	gone := make(map[uint64]int, len(cells))
	for _, c := range cells {
		gone[e.sumOf(e.rows[c.row].known, column)]++
	}
	same := 0
	for _, c := range cells {
		if c.now != 0 && gone[c.now] > 0 {
			gone[c.now]--
			same++
		}
	}
	// What moved is all still there, but for the cells deleted and a few typed since.
	if same < leastMoved || 2*same < filled || filled-same > mostShifted+filled/10 {
		return false
	}
	// was and now are the column from mostShifted rows before the first edit to as many after the last.
	var was, now []uint64
	var typed []bool
	at, first, last := 0, 0, 0
	for row := max(int(cells[0].row)-mostShifted, 0); row < len(e.rows) && row <= int(cells[len(cells)-1].row)+mostShifted; row++ {
		r := &e.rows[row]
		edited := at < len(cells) && int(cells[at].row) == row
		if r.known == 0 || r.apart {
			continue
		}
		old := e.sumOf(r.known, column)
		was, now, typed = append(was, old), append(now, old), append(typed, edited)
		if edited {
			if at == 0 {
				first = len(now) - 1
			}
			last = len(now) - 1
			now[last] = cells[at].now
			at++
		}
	}
	changes := func(of []uint64) (n int) {
		for i := 1; i < len(of); i++ {
			if of[i] != of[i-1] {
				n++
			}
		}
		return n
	}
	kinds := map[uint64]bool{}
	for _, v := range now[first : last+1] {
		kinds[v] = true
	}
	before, after := changes(was[first:last+1]), changes(now[first:last+1])
	if after <= len(kinds)-1+len(cells)/20 && before >= after+2 {
		return true
	}
	for by := -mostShifted; by <= mostShifted; by++ {
		if by != 0 && shifted(was, now, typed, first, last, by) {
			return true
		}
	}
	return false
}

// shifted reports rows that have what the one by lines on had. Few values of few kinds may do so by chance.
func shifted(was, now []uint64, typed []bool, first, last, by int) bool {
	hit, missed := 0, 0
	kinds := map[uint64]bool{}
	for i := first; i <= last; i++ {
		switch on := i + by; {
		case on < 0 || on >= len(was) || now[i] == 0:
		case now[i] != was[on]:
			missed++
		case typed[i]:
			hit++
			kinds[now[i]] = true
		}
	}
	return hit >= leastMoved && 4*missed <= hit && (len(kinds) >= leastMoved || hit >= 4*leastMoved)
}

// taken finds the rows whose edits, two or more, are all of them one other row's, which lost them: two such rows are
// more than a correction. A row that took leastMoved values only that one had, or that is now the whole of it but for its
// key, is one by itself. It adds the columns of both to moved. more are the rows with two edits.
func (e *edits) taken(moved []bool, more map[int32]bool) bool {
	type cell struct {
		column int
		typedCell
	}
	rows := map[int32][]cell{}
	for i, cells := range e.typed {
		for _, c := range cells {
			if c.now != 0 && more[c.row] {
				rows[c.row] = append(rows[c.row], cell{i, c})
			}
		}
	}
	// wide are the columns beside the key, by which a row is known for a copy where there are enough.
	var wide []int
	for i, c := range e.columns[:e.compared] {
		if !c.Key && e.at[i] >= 0 {
			wide = append(wide, i)
		}
	}
	var others [][]cell
	whole := false
	for at, cells := range rows {
		if len(cells) < 2 {
			continue
		}
		known := e.rows[at].known
		for _, c := range cells {
			from := int(c.from)
			if from == 0 || from == known {
				continue
			}
			own, all := 0, true
			now := map[int]uint64{}
			for _, other := range cells {
				now[other.column] = other.now
				all = all && e.sumOf(from, other.column) == other.now
				if int(other.from) == from {
					own++
				}
			}
			if !all {
				continue
			}
			for _, column := range wide {
				v, edited := now[column]
				if !edited {
					v = e.sumOf(known, column)
				}
				all = all && e.sumOf(from, column) == v
			}
			if own >= leastMoved || all && len(wide) >= leastMoved {
				others, whole = append(others, cells), true
			} else if c.left {
				others = append(others, cells)
			}
			break
		}
	}
	if len(others) < 2 && !whole {
		return false
	}
	for _, cells := range others {
		for _, c := range cells {
			moved[c.column] = true
		}
	}
	return true
}

// pasted finds a run of edited cells of which the sheet shows some and hides others: what is pasted over rows that a
// filter left goes into the hidden ones between them too, and the rest of it beside the wrong rows.
func (e *edits) pasted(cells []typedCell) {
	for from := 0; from < len(cells); {
		to, hidden := from, 0
		for ; to < len(cells) && e.rows[cells[to].row].Number == e.rows[cells[from].row].Number+uint64(to-from); to++ {
			if e.rows[cells[to].row].Edit.Hidden {
				hidden++
			}
		}
		if to-from >= leastMoved && hidden > 0 && hidden < to-from && !even(cells[from:to]) {
			for _, c := range cells[from:to] {
				edit := e.rows[c.row].Edit
				edit.Unproven, edit.Covered = true, true
			}
		}
		from = to
	}
}
