package xlsfile

import (
	"encoding/binary"
	"io"

	"golang.org/x/text/encoding"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/codepage"
)

// The records that are read, by their numbers in [MS-XLS].
const (
	formulaCell  = 0x06
	endOf        = 0x0A
	outerSheets  = 0x17
	definedName  = 0x18
	dates1904    = 0x22
	filePass     = 0x2F
	continued    = 0x3C
	bookView     = 0x3D
	codePage     = 0x42
	listedSheet  = 0x85
	multipleRK   = 0xBD
	multipleVoid = 0xBE
	macros       = 0xD3
	richCell     = 0xD6
	cellStyle    = 0xE0
	frameBegins  = 0xE1
	mergedCells  = 0xE5
	sharedTexts  = 0xFC
	sharedCell   = 0xFD
	sheetCount   = 0x138
	userExcludes = 0x194
	fileLock     = 0x195
	revision     = 0x196
	outerBook    = 0x1AE
	voidCell     = 0x201
	numberCell   = 0x203
	textCell     = 0x204
	boolCell     = 0x205
	formulaText  = 0x207
	rowFacts     = 0x208
	arrayFormula = 0x221
	tableFormula = 0x236
	// The formulas of Excel 3 and 4 are as the later ones, by whose programs they are still written.
	formulaCell3 = 0x206
	formulaCell4 = 0x406
	rkCell       = 0x27E
	numberFormat = 0x41E
	sameFormula  = 0x4BC
	beginning    = 0x809
)

// What a part of a workbook is, by its first record.
const (
	version5 = 0x500
	version8 = 0x600

	globals   = 0x05
	worksheet = 0x10
)

const headSize = 4

// key decrypts a workbook.
type key interface {
	// over decrypts b in its place, which is at off in the stream, and of a record whose body of length bytes is at
	// body.
	over(b []byte, off, body int64, length int)
	// fresh is the key for another goroutine.
	fresh() key
}

// inClear is how many of the first bytes of a record are not encrypted in a workbook that is.
func inClear(kind, size int) int {
	switch kind {
	case beginning, filePass, userExcludes, fileLock, frameBegins, revision, sheetCount:
		return size
	case listedSheet:
		return min(4, size)
	}
	return 0
}

// scan reads records one after another, from a place on.
type scan struct {
	src  io.ReaderAt
	size int64
	// key is nil where the records are not encrypted.
	key key

	// window holds the stream from a place, and plain the record last decrypted.
	window []byte
	from   int64
	plain  []byte

	// at is where the next record is, and kind, off, and length are the last one's, off its body's place.
	at     int64
	kind   int
	off    int64
	length int
}

const windowSize = 256 << 10

// next moves to the next record. It is io.EOF where the stream ends.
func (s *scan) next() error {
	if s.at >= s.size {
		return io.EOF
	}
	head, err := s.bytes(s.at, headSize)
	if err != nil {
		return err
	}
	s.kind, s.length = int(binary.LittleEndian.Uint16(head)), int(binary.LittleEndian.Uint16(head[2:]))
	s.off = s.at + headSize
	if s.at = s.off + int64(s.length); s.at > s.size {
		return bookfile.ErrCut
	}
	return nil
}

func (s *scan) bytes(at int64, n int) ([]byte, error) {
	if at < s.from || at+int64(n) > s.from+int64(len(s.window)) {
		if at+int64(n) > s.size {
			return nil, bookfile.ErrCut
		}
		if s.window == nil {
			s.window = make([]byte, 0, windowSize)
		}
		s.window, s.from = s.window[:min(windowSize, s.size-at)], at
		if got, err := s.src.ReadAt(s.window, at); got < len(s.window) {
			s.window = s.window[:0]
			if err == nil || err == io.EOF {
				err = bookfile.ErrCut
			}
			return nil, err
		}
	}
	return s.window[at-s.from:][:n], nil
}

// body is the first bytes of the record, as many as it has up to most.
func (s *scan) body(most int) ([]byte, error) {
	b, err := s.bytes(s.off, min(s.length, most))
	if err != nil || s.key == nil {
		return b, err
	}
	s.plain = append(s.plain[:0], b...)
	if from := min(inClear(s.kind, s.length), len(b)); from < len(b) {
		s.key.over(s.plain[from:], s.off+int64(from), s.off, s.length)
	}
	return s.plain, nil
}

const whole = 1 << 16

// fields reads what a record holds, and the records that continue it where more is set. What lies past the end is
// zero, and sets short.
type fields struct {
	b     []byte
	more  func() ([]byte, bool)
	short bool
	// wide is scratch.
	wide []byte
}

func (f *fields) skip(n int64) {
	for n > int64(len(f.b)) {
		n -= int64(len(f.b))
		if !f.on() {
			return
		}
	}
	f.b = f.b[n:]
}

// on goes on in the next record.
func (f *fields) on() (ok bool) {
	if f.b = nil; f.more != nil {
		f.b, ok = f.more()
	}
	f.short = f.short || !ok
	return ok
}

func (f *fields) uint(n int) (out uint64) {
	for i := range n {
		for len(f.b) == 0 {
			if !f.on() {
				return 0
			}
		}
		out |= uint64(f.b[0]) << (8 * i)
		f.b = f.b[1:]
	}
	return out
}

func (f *fields) u8() int     { return int(f.uint(1)) }
func (f *fields) u16() int    { return int(f.uint(2)) }
func (f *fields) u32() uint32 { return uint32(f.uint(4)) }

// letters appends a text of so many characters, which its flags come ahead of. Each record that continues one begins
// with flags of its own.
func (f *fields) letters(out []byte, count int) []byte {
	return f.flagged(out, count, f.u8())
}

func (f *fields) flagged(out []byte, count, flags int) []byte {
	const wide = 1
	f.wide = f.wide[:0]
	for {
		each := 1 + flags&wide
		n := min(count, len(f.b)/each)
		part := f.b[:n*each]
		f.b = f.b[n*each:]
		if count -= n; count == 0 && len(f.wide) == 0 {
			if each == 2 {
				return codepage.AppendWide(out, part)
			}
			return appendNarrow(out, part)
		}
		if each == 2 {
			f.wide = append(f.wide, part...)
		} else {
			for _, c := range part {
				f.wide = append(f.wide, c, 0)
			}
		}
		if count == 0 {
			return codepage.AppendWide(out, f.wide)
		}
		if !f.on() {
			return out
		}
		flags = f.u8()
	}
}

// appendNarrow appends the lower halves of UTF-16, where every upper one is zero.
func appendNarrow(out, b []byte) []byte {
	for _, c := range b {
		if c < 0x80 {
			out = append(out, c)
		} else {
			out = append(out, 0xC0|c>>6, 0x80|c&0x3F)
		}
	}
	return out
}

// old is what tells a workbook of Excel 5 or 95, whose texts are in a code page: nil is a newer one.
type old struct{ encoding.Encoding }

// text appends a text whose length is in two bytes ahead of it.
func (f *fields) text(out []byte, old *old) []byte {
	count := f.u16()
	if old == nil {
		return f.letters(out, count)
	}
	f.wide = f.wide[:0]
	for {
		n := min(count, len(f.b))
		f.wide = append(f.wide, f.b[:n]...)
		f.b = f.b[n:]
		if count -= n; count == 0 || !f.on() {
			out, _ = codepage.Append(out, f.wide, old.Encoding)
			return out
		}
	}
}

// name is a text whose length is in one byte.
func (f *fields) name(old *old) string {
	return f.named(f.u8(), old)
}

func (f *fields) named(count int, old *old) string {
	if old == nil {
		return string(f.letters(nil, count))
	}
	if count > len(f.b) {
		f.short = true
		return ""
	}
	out, _ := codepage.Append(nil, f.b[:count], old.Encoding)
	f.b = f.b[count:]
	return string(out)
}
