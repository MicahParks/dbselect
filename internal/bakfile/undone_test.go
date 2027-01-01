package bakfile

import (
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
)

// TestWriter finds which transaction wrote a record, of each kind there is, as SQL Server 2025 left them on its pages.
func TestWriter(t *testing.T) {
	text := strings.Repeat("79", 20)
	for name, c := range map[string]struct {
		held string
		want uint64
	}{
		"a row with no tag": {"30000c006a0000006a0000000300000100270079797979", 0},
		"a row added":       {"70000c000200000002000000030000010027" + "00" + text + "010000000300fcffad2900000000", 0x29AD},
		"a row deleted":     {"7c000c000100000001000000030000010027" + "00" + text + "030000000100fcff672c00000000", 0x2C67},
		"a row changed, with what it was beside it":  {"70000c00070000004d000000030000010027" + "00" + text + "01000000a202fcff342f00000000" + "01000000010000000100000008000800e0c8bf0507", 0x2F34},
		"a compressed row":                           {"03032213828212320100" + "00000300fcff443e00000000", 0x3E44},
		"a compressed row deleted":                   {"0f03221c818100030000000100fcff094200000000", 0x4209},
		"a compressed row, its old one in the store": {"0303221c837f00af0900800100040009420000" + "0000", 0x4209},
		"a pointer to a row that moved":              {"04692200000100400000", 0},
		"a piece of a long value":                    {"4800100001000000000000000300" + "6d6d" + "010000000300fcff0942000000" + "00", 0x4209},
	} {
		b, err := hex.DecodeString(c.held)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, ok := writer(b)
		if got != c.want || ok != (c.want != 0) {
			t.Errorf("%s was written by %X, %v, not %X", name, got, ok, c.want)
		}
	}
}

// logRecord is a record of the log as far as it is read.
func logRecord(op, where byte, transaction uint32, rest ...byte) []byte {
	r := make([]byte, 24, 24+len(rest))
	r[2], r[22], r[23] = 24, op, where
	binary.LittleEndian.PutUint32(r[16:], transaction)
	return append(r, rest...)
}

// listed is what a checkpoint's record lists, in parts of some transactions each.
func listed(parts ...[]uint32) []byte {
	out := []byte{byte(len(parts)), 0}
	for _, part := range parts {
		out = binary.LittleEndian.AppendUint16(out, uint16(checkpointEntry*len(part)))
	}
	for len(out)%4 != 0 {
		out = append(out, 0)
	}
	for _, part := range parts {
		for _, transaction := range part {
			entry := make([]byte, checkpointEntry)
			binary.LittleEndian.PutUint32(entry, transaction)
			out = append(out, entry...)
		}
	}
	return out
}

// TestUndone holds which transactions of a log RESTORE would take back.
func TestUndone(t *testing.T) {
	begins, ends := logRecord(logCheckpointBegin, 0, 0), logRecord(logCheckpointEnd, 0, 0)
	for name, c := range map[string]struct {
		records [][]byte
		left    []uint64
		doubt   string
	}{
		"nothing": {[][]byte{begins, ends}, nil, ""},
		"left before, and a part": {
			[][]byte{begins, logRecord(logCheckpointList, logLeft, 0, listed([]uint32{5, 6})...), logRecord(logCheckpointList, logLeftPart, 0, listed([]uint32{7}, []uint32{8})...), logRecord(logCheckpointList, logBootPage, 0), ends},
			[]uint64{5, 6, 7, 8}, "",
		},
		"after the checkpoint": {
			[][]byte{
				begins, ends, logRecord(logBegin, 0, 1), logRecord(logCommit, 0, 1), logRecord(logBegin, 0, 2), logRecord(logAbort, logLeft, 2), logRecord(logBegin, 0, 3), logRecord(logAbort, 0, 3),
				logRecord(logBegin, 0, 4), logRecord(logAbortPart, 0, 4), logRecord(logCommit, 0, 4), logRecord(logBegin, 0, 5),
			},
			[]uint64{2, 4, 5}, "",
		},
		"running at the checkpoint, and ended": {
			[][]byte{begins, logRecord(logCommit, 0, 8), logRecord(logCheckpointList, logRunning, 0, listed([]uint32{8, 9})...), ends, logRecord(logCommit, 0, 9)}, nil, "",
		},
		"running at the checkpoint, and aborted": {
			[][]byte{begins, logRecord(logCheckpointList, logRunning, 0, listed([]uint32{9})...), ends, logRecord(logAbort, logLeft, 9)}, []uint64{9}, "",
		},
		"begun before, and running": {
			[][]byte{logRecord(logBegin, 0, 9), begins, logRecord(logCheckpointList, logRunning, 0, listed([]uint32{9})...), ends}, []uint64{9}, "",
		},
		"running all the while": {[][]byte{begins, logRecord(logCheckpointList, logRunning, 0, listed([]uint32{9})...), ends}, []uint64{9}, ""},
		"no whole checkpoint":   {[][]byte{ends, begins, logRecord(logBegin, 0, 9), logRecord(logCommit, 0, 9)}, nil, doubtOld},
		"a list of another sort": {
			[][]byte{begins, logRecord(logCheckpointList, 0x55, 0, listed([]uint32{9})...), ends}, nil, doubtOld,
		},
		"an end of another sort":    {[][]byte{begins, ends, logRecord(logBegin, 0, 9), logRecord(logAbort, 0x55, 9)}, nil, doubtOld},
		"entries of another length": {[][]byte{begins, logRecord(logCheckpointList, logLeft, 0, 1, 0, 30, 0), ends}, nil, doubtOld},
	} {
		u := newUndone()
		for _, r := range c.records {
			u.record(r[22], r[23], uint64(u32(r, 16)), r)
		}
		if got := u.settle(); got != c.doubt {
			t.Errorf("%s: it is %q, not %q", name, got, c.doubt)
			continue
		}
		if c.doubt != "" {
			continue
		}
		if len(u.left) != len(c.left) {
			t.Errorf("%s: %v are left, not %v", name, u.left, c.left)
		}
		for _, transaction := range c.left {
			if !u.left[transaction] {
				t.Errorf("%s: %d is not left, of %v", name, transaction, u.left)
			}
		}
	}
}

// TestStanding tells rows from what deleted ones, and ones that moved, leave on a page.
func TestStanding(t *testing.T) {
	for name, c := range map[string]struct {
		held string
		want bool
	}{
		"a row":                            {"70000c0001000000", true},
		"a row that moved here":            {"72000c00ce0d0000", true},
		"a row that moved here, deleted":   {"6201040001001280", false},
		"a pointer to where a row is":      {"04bc320000010005", false},
		"a row deleted":                    {"7c000c0001000000", false},
		"a deleted row's tag for versions": {"4e00", false},
	} {
		b, err := hex.DecodeString(c.held)
		if err != nil {
			t.Fatal(err)
		}
		if got := standing(b); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// FuzzUndone reads damaged records of the log, and looks through damaged pages, as what accelerated recovery left.
func FuzzUndone(f *testing.F) {
	empty := make([]byte, pageSize)
	f.Add(logRecord(logCheckpointList, logLeft, 0, listed([]uint32{5, 6}, []uint32{7})...), empty)
	f.Add(logRecord(logAbort, logLeft, 7), empty)
	for _, held := range []string{"70000c000200000002000000030000010027", "03032213828212320100", "4800100001000000"} {
		row, err := hex.DecodeString(held)
		if err != nil {
			f.Fatal(err)
		}
		filled := slices.Clone(empty)
		copy(filled[pageHeader:], row)
		binary.LittleEndian.PutUint16(filled[22:], 1)
		binary.LittleEndian.PutUint16(filled[pageSize-2:], pageHeader)
		f.Add(logRecord(logBegin, 0, 7), filled)
	}
	f.Fuzz(func(t *testing.T, r, held []byte) {
		if len(r) >= 24 {
			u := newUndone()
			var err error
			func() {
				defer guard(&err, func() string { return "its log" })
				u.record(r[22], r[23], uint64(u32(r, 16)), r)
			}()
			if n := len(u.left) + len(u.running); n > len(r)/checkpointEntry+1 {
				t.Errorf("%d transactions are in a record of %d bytes", n, len(r))
			}
		}
		if len(held) >= pageHeader {
			p := make(page, pageSize)
			copy(p, held)
			_, _ = p.holds(map[uint64]bool{7: true})
		}
	})
}
