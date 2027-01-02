package bakfile

import (
	"bytes"
	"errors"
	"io"
	"time"
	"unicode/utf16"
)

// A backup is written as Microsoft's tape format has it: descriptor blocks, each with streams behind it. The database's
// pages are the MSDA blocks' MQDA streams, first every allocated extent and then those written to meanwhile, and the
// tail of the log is the MSTL blocks' MQTL streams.
const (
	tapeHeader   = 52
	streamHeader = 22
	// tapeBlocks is far more descriptor blocks than a set has, which is some tens.
	tapeBlocks = 100_000
	// headerStream is the most that is read of a stream that describes the backup.
	headerStream = 16 << 20
)

// errCutEarly is a file that ends before its catalog could be read.
var errCutEarly = &CutError{"the file ends early, before the backup's own description of its tables: it is cut short, or still being written"}

func tapeSum(b []byte) uint16 {
	var sum uint16
	for i := 0; i+1 < len(b); i += 2 {
		sum ^= uint16(u16(b, i))
	}
	return sum
}

func isTapeType(b []byte) bool {
	for _, c := range b[:4] {
		if c < '0' || c > 'Z' {
			return false
		}
	}
	return true
}

func isTape(head []byte) bool {
	return len(head) >= tapeHeader && bytes.HasPrefix(head, []byte("TAPE")) && tapeSum(head[:50]) == uint16(u16(head, 50))
}

// span is a run of bytes of a set.
type span struct{ at, size int64 }

type tapeBlock struct {
	kind   string
	at     int64
	header []byte
	// info and media are the streams that describe the backup, and data and log those that hold it, each without the
	// two bytes it begins with.
	info, media []byte
	data, log   []span
}

// tapeSet is the blocks of one backup set.
type tapeSet struct {
	blocks []tapeBlock
	// cut is a set the file ends in the middle of.
	cut bool
	// end is where the walk ended.
	end int64
}

func (s *tapeSet) find(kind string) *tapeBlock {
	for i := range s.blocks {
		if s.blocks[i].kind == kind {
			return &s.blocks[i]
		}
	}
	return nil
}

// walkTape reads the blocks from a place to the filemark or the label that ends the set, or to the end of what there
// is. Nothing of the streams that hold pages is read. Beside an error are the blocks before it.
func walkTape(r io.ReaderAt, at, size int64) (set *tapeSet, err error) {
	set = &tapeSet{}
	defer guard(&err, func() string { return "a block that describes it" })
	read := func(at int64, n int) ([]byte, error) {
		if n > headerStream {
			return nil, damaged("a stream that describes it is of %d bytes", n)
		}
		if at+int64(n) > size {
			return nil, io.ErrUnexpectedEOF
		}
		b := make([]byte, n)
		_, err := r.ReadAt(b, at)
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return b, err
	}
	for {
		set.end = at
		if at >= size {
			return set, nil
		}
		if len(set.blocks) == tapeBlocks {
			return set, damaged("it has more blocks than a backup has")
		}
		head, err := read(at, tapeHeader)
		if errors.Is(err, io.ErrUnexpectedEOF) {
			set.cut = true
			return set, nil
		} else if err != nil {
			return set, err
		}
		if !isTapeType(head) || tapeSum(head[:50]) != uint16(u16(head, 50)) {
			if len(set.blocks) > 0 && !hasBytes(head) {
				// A file whose rest was never written is zeros, or was given its size first.
				set.cut = true
				return set, nil
			}
			return set, damaged("no block begins at byte %d, where one should", at)
		}
		block := tapeBlock{kind: string(head[:4]), at: at, header: head}
		if block.kind == "SFMB" || block.kind == "TAPE" && len(set.blocks) > 0 {
			return set, nil
		}
		if block.kind == "PH6S" {
			next, err := walkFolder(read, at, size)
			if errors.Is(err, io.ErrUnexpectedEOF) {
				set.cut = true
				return set, nil
			} else if err != nil {
				return set, err
			}
			set.blocks = append(set.blocks, block)
			at = next
			continue
		}
		first := u16(head, 8)
		if first < tapeHeader {
			return set, damaged("the block at byte %d has no streams", at)
		}
		if block.header, err = read(at, first); err != nil {
			if errors.Is(err, io.ErrUnexpectedEOF) {
				set.cut = true
				return set, nil
			}
			return set, err
		}
		next := at + int64(first)
		for ended := false; !ended; {
			head, err := read(next, streamHeader)
			if errors.Is(err, io.ErrUnexpectedEOF) {
				set.cut = true
				break
			} else if err != nil {
				return set, err
			}
			if !isTapeType(head) || tapeSum(head[:20]) != uint16(u16(head, 20)) {
				if !hasBytes(head) {
					set.cut = true
					break
				}
				return set, damaged("no stream begins at byte %d, where one should", next)
			}
			id, length, from := string(head[:4]), u64(head, 8), next+streamHeader
			there := size - from
			cut := length > uint64(there)
			if !cut {
				there = int64(length)
			}
			switch id {
			case "MQDA", "MQTL":
				if there > 2 {
					held := span{from + 2, there - 2}
					if id == "MQDA" {
						block.data = append(block.data, held)
					} else {
						block.log = append(block.log, held)
					}
				}
			case "MQCI", "RAID":
				if cut {
					break
				}
				b, err := read(from, int(min(length, headerStream+1)))
				if err != nil {
					return set, err
				}
				if id == "MQCI" {
					block.info = b
				} else {
					block.media = b
				}
			}
			if cut {
				set.cut = true
				break
			}
			next = (from + there + 3) &^ 3
			ended = id == "SPAD"
		}
		set.blocks = append(set.blocks, block)
		if set.cut {
			return set, nil
		}
		at = next
	}
}

// The records of a folder's files, each after the one before it.
const (
	folderRecord = 64
	folderFile   = 1
	folderFolder = 2
	folderGap    = 4
	folderEnd    = 8
	// folderOpened is a file that was decrypted as it was backed up.
	folderOpened = 0x10
)

// walkFolder steps over the files of a folder, which hold the rows of memory-optimized tables and FILESTREAM data, and
// is where the next block begins.
func walkFolder(read func(at int64, n int) ([]byte, error), at, size int64) (int64, error) {
	head, err := read(at, folderRecord)
	if err != nil {
		return 0, err
	}
	first := int64(u32(head, 60))
	if first < folderRecord {
		return 0, damaged("the block at byte %d has no files", at)
	}
	for at += first; ; {
		b, err := read(at, folderRecord)
		if err != nil {
			return 0, err
		}
		if b[0] != 1 || b[1] != 0x64 {
			return 0, damaged("no file begins at byte %d, where one should", at)
		}
		step, kind := int64(u32(b, 56)), u16(b, 2)&^folderOpened
		switch kind {
		case folderFile, folderFolder:
			if step < folderRecord {
				return 0, damaged("the file at byte %d has no beginning", at)
			}
			step += int64(u32(b, 52))
		case folderGap:
		case folderEnd:
			step = int64(u32(b, 4))
		default:
			return 0, damaged("the file at byte %d is of no kind there is", at)
		}
		if step < folderRecord {
			return 0, damaged("the file at byte %d ends before it begins", at)
		}
		if at += step; at > size {
			return 0, io.ErrUnexpectedEOF
		}
		if kind == folderEnd {
			return at, nil
		}
	}
}

func hasBytes(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return true
		}
	}
	return false
}

// tapeDate is the format's date, in the clock of the server that wrote it.
func tapeDate(b []byte, at int) time.Time {
	v := uint64(b[at])<<32 | uint64(b[at+1])<<24 | uint64(b[at+2])<<16 | uint64(b[at+3])<<8 | uint64(b[at+4])
	if v == 0 {
		return time.Time{}
	}
	return time.Date(int(v>>26), time.Month(v>>22&15), int(v>>17&31), int(v>>12&31), int(v>>6&63), int(v&63), 0, time.UTC)
}

// tapeText is a string that a length and a place name.
func tapeText(b []byte, at int) string {
	size, from := u16(b, at), u16(b, at+2)
	return wide(b[from : from+size])
}

// wide is UTF-16 as text, and U+FFFD for half a pair.
func wide(b []byte) string {
	units := make([]uint16, len(b)/2)
	for i := range units {
		units[i] = uint16(u16(b, 2*i))
	}
	for len(units) > 0 && units[len(units)-1] == 0 {
		units = units[:len(units)-1]
	}
	return string(utf16.Decode(units))
}
