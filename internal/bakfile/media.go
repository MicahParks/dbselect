package bakfile

import (
	"bytes"
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/MicahParks/dbselect/internal/infile"
)

// ChangedError is a file that is not as it was when it was opened: nothing read from it since can be trusted.
type ChangedError struct{ Path, How string }

func (e *ChangedError) Error() string { return e.Path + " " + e.How + " since it was opened" }

// mediaFile is one file of a backup.
type mediaFile struct {
	path string
	file *os.File
	info fs.FileInfo
	size int64
}

func openMedia(path string) (*mediaFile, error) {
	f, info, err := infile.Open(path)
	if err != nil {
		return nil, err
	}
	return &mediaFile{path: path, file: f, info: info, size: info.Size()}, nil
}

func (f *mediaFile) ReadAt(p []byte, off int64) (int, error) {
	n, err := f.file.ReadAt(p, off)
	switch {
	case n == len(p):
		return n, nil
	case errors.Is(err, os.ErrClosed):
		return n, errClosed
	case errors.Is(err, io.EOF):
		if off+int64(len(p)) <= f.size {
			return n, &ChangedError{f.path, "was changed"}
		}
		return n, io.ErrUnexpectedEOF
	}
	return n, err
}

// changed is a ChangedError where the file is no longer what was opened.
func (f *mediaFile) changed() error {
	now, err := os.Stat(f.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &ChangedError{f.path, "was deleted"}
	case err != nil:
		return err
	case !os.SameFile(now, f.info):
		return &ChangedError{f.path, "was replaced"}
	case now.Size() != f.size, !now.ModTime().Equal(f.info.ModTime()):
		return &ChangedError{f.path, "was changed"}
	}
	return nil
}

// Is reports a file that begins as SQL Server's backups do, though Open may refuse it by name.
func Is(path string) bool {
	f, _, err := infile.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 1024)
	n, _ := io.ReadFull(f, head)
	if head = head[:n]; isContainer(head) {
		return true
	}
	// Other programs write tapes too: Backup Exec, and Windows' own backup.
	return isTape(head) && bytes.Contains(head, []byte("M\x00i\x00c\x00r\x00o\x00s\x00o\x00f\x00t\x00 \x00S\x00Q\x00L\x00"))
}

// GUID is as SQL Server stores one.
type GUID [16]byte

func (g GUID) String() string {
	b := [16]byte{g[3], g[2], g[1], g[0], g[5], g[4], g[7], g[6], g[8], g[9], g[10], g[11], g[12], g[13], g[14], g[15]}
	h := hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[:8], h[8:12], h[12:16], h[16:20], h[20:])
}

func guidAt(b []byte, at int) GUID { return GUID(b[at : at+16]) }

// LSN is a place in a database's log.
type LSN struct {
	File, Block uint32
	Slot        uint16
}

func lsnAt(b []byte, at int) LSN { return LSN{u32(b, at), u32(b, at+4), uint16(u16(b, at+8))} }

func (l LSN) compare(other LSN) int {
	return cmp.Or(cmp.Compare(l.File, other.File), cmp.Compare(l.Block, other.Block), cmp.Compare(l.Slot, other.Slot))
}

func (l LSN) less(other LSN) bool { return l.compare(other) < 0 }

func (l LSN) zero() bool { return l == LSN{} }

func (l LSN) String() string { return fmt.Sprintf("%d%010d%05d", l.File, l.Block, l.Slot) }

// Kind is what a backup set holds.
type Kind int

const (
	Full Kind = iota
	Differential
	Log
)

func (k Kind) String() string { return [...]string{"full", "differential", "log"}[k] }

// Set is a backup set, as its file describes it.
type Set struct {
	Path string
	// Position is its place in the file, from 1.
	Position int
	Kind     Kind
	CopyOnly bool
	// Partial is one of some of the database's files alone.
	Partial                          bool
	Name, Description, User, Machine string
	Database, Server                 string
	ServerVersion                    string
	// DatabaseVersion is the internal version of the database's format, and Compatibility its level.
	DatabaseVersion, Compatibility int
	Started, Finished              time.Time
	Compression                    string
	Encrypted                      bool
	// Family is which of the Families files of a striped backup the file is.
	Family, Families int
	// Cut is a set its file ends in the middle of, and Damaged one that can't be read whole, though its end may be there.
	Cut, Damaged bool

	// broken is why a set is not read, of which may be known no more than where it is.
	broken               error
	media, id, base, own GUID
	checkpoint           LSN
	first, last          LSN
	files                []setFile
	part                 *part
}

var releases = map[string]string{"13": "2016", "14": "2017", "15": "2019", "16": "2022", "17": "2025"}

// Product is the server that took the backup: "SQL Server 2022 (16.0.4135)".
func (s *Set) Product() string {
	major, _, _ := strings.Cut(s.ServerVersion, ".")
	if release := releases[major]; release != "" {
		return "SQL Server " + release + " (" + s.ServerVersion + ")"
	}
	return strings.TrimSpace("SQL Server " + s.ServerVersion)
}

// Refused is why the set is not opened whatever else is there, and empty where it may be.
func (s *Set) Refused() string {
	switch {
	case s.broken != nil:
		return s.broken.Error()
	case s.Kind == Log:
		return "it is a backup of the transaction log, which holds no table. Open a full backup"
	case s.Partial:
		return "it is a backup of some of the database's files, and dbSelect reads one of all of them"
	}
	return ""
}

// setFile is a file of the database's.
type setFile struct {
	id      int
	name    string
	kind    uint32
	present bool
	group   int
}

// part is one file's share of a backup set.
type part struct {
	reader    io.ReaderAt
	size      int64
	container *container
	chain     *chain
	hints     []hint
	tape      *tapeSet
}

// media is a file and the backup sets in it.
type media struct {
	*mediaFile
	container *container
	sets      []*Set
}

// readMedia finds a file's sets. It unpacks none, but where a set can't be described otherwise.
func readMedia(ctx context.Context, f *mediaFile, certificates []*Certificate) (m *media, err error) {
	defer guard(&err, func() string { return "its header" })
	head := make([]byte, min(containerHeader, f.size))
	if _, err := f.ReadAt(head, 0); err != nil {
		return nil, err
	}
	m = &media{mediaFile: f}
	var label []byte
	if isContainer(head) {
		if len(head) < containerHeader {
			return nil, errCutEarly
		}
		if m.container, err = readContainer(head); err != nil {
			return nil, err
		}
		if w := m.container.wrapped; w != nil {
			if m.container.keys.backup, err = w.unwrap(certificates, false); err != nil {
				return nil, err
			}
		}
		if w := m.container.dek; w != nil {
			if m.container.keys.dek, err = w.unwrap(certificates, true); err != nil {
				return nil, err
			}
		}
		if label, err = m.container.label(f); err != nil {
			return nil, err
		}
	} else {
		label = head
	}
	if !isTape(label) {
		return nil, errors.New("it does not begin as a backup of SQL Server's does")
	}
	var whole io.ReaderAt = f
	size := f.size
	if m.container != nil {
		whole, size = bytes.NewReader(label), int64(len(label))
	}
	tape, err := walkTape(whole, 0, size)
	if err != nil || len(tape.blocks) == 0 {
		return nil, damaged("its label can't be read")
	}
	about := &tape.blocks[0]
	blockSize := int64(u16(about.header, 64)) * 512
	if blockSize < 512 || blockSize > 64<<10 || blockSize&(blockSize-1) != 0 {
		return nil, damaged("its label gives blocks of %d bytes", blockSize)
	}
	var stripe Set
	if len(about.media) >= 26 {
		stripe.media, stripe.Families, stripe.Family = guidAt(about.media, 0), u16(about.media, 20), u16(about.media, 24)
	}
	if stripe.Families, stripe.Family = max(stripe.Families, 1), max(stripe.Family, 1); stripe.Family > stripe.Families {
		return nil, damaged("its label says it is file %d of %d", stripe.Family, stripe.Families)
	}
	if marks := filemarks(f, blockSize); len(marks)%2 == 1 {
		for i := 0; i+2 < len(marks); i += 2 {
			set, err := m.read(ctx, stripe, marks[i]+blockSize, marks[i+1], nil)
			if err != nil {
				if ctx.Err() != nil || !ofSet(err) {
					return nil, err
				}
				set = m.begun(stripe, marks[i]+blockSize, marks[i+1], err)
			}
			m.sets = append(m.sets, set)
		}
		if len(m.sets) > 0 && !slices.ContainsFunc(m.sets, func(s *Set) bool { return s.broken == nil }) {
			return nil, m.sets[0].broken
		}
		return m, nil
	}
	// The file has no end of a backup's, by which its sets are found: each is where the one before it ends.
	at := tape.end
	if m.container != nil {
		if at = m.filemark(blockSize, blockSize, 3072); at < 0 {
			return nil, errCutEarly
		}
	}
	for {
		closed := int64(-1)
		set, err := m.read(ctx, stripe, at+blockSize, f.size, func(end int64) bool {
			if mark := m.filemark(end, blockSize, closing); mark >= 0 {
				closed = m.filemark(mark+blockSize, blockSize, closing)
			}
			return closed >= 0
		})
		if err != nil {
			if len(m.sets) == 0 || ctx.Err() != nil {
				return nil, err
			}
			// A file may be filled up with zeros. Anything else is a backup that is named, and not read.
			if m.anythingFrom(at + blockSize) {
				set := m.lost(stripe, err)
				set.Cut = true
				m.sets = append(m.sets, set)
			}
			return m, nil
		}
		if m.sets = append(m.sets, set); closed < 0 || closed+blockSize >= f.size {
			return m, nil
		}
		at = closed
	}
}

// closing is more than there is from the end of a set's blocks to either of its filemarks.
const closing = 1 << 20

// filemark is the place of the first filemark from one on that is at most so many bytes behind it, or below zero.
func (m *media) filemark(from, blockSize, within int64) int64 {
	from = (from + blockSize - 1) / blockSize * blockSize
	b := make([]byte, tapeHeader)
	for at := from; at <= from+max(within, blockSize); at += blockSize {
		if _, err := m.ReadAt(b, at); err != nil {
			return -1
		}
		if isFilemark(b) {
			return at
		}
	}
	return -1
}

// anythingFrom reports bytes that are not zero near a place or near the file's end.
func (m *media) anythingFrom(at int64) bool {
	for _, from := range []int64{at, max(at, m.size-closing)} {
		b := make([]byte, max(min(closing, m.size-from), 0))
		if _, err := m.ReadAt(b, from); err == nil && hasBytes(b) {
			return true
		}
	}
	return false
}

// ofSet reports an error of one backup set, which says nothing of the others in its file.
func ofSet(err error) bool {
	return errors.As(err, new(*DamageError)) || errors.As(err, new(*CutError)) || errors.As(err, new(*fs.PathError))
}

// lost is a set of which nothing is known but where it is.
func (m *media) lost(of Set, err error) *Set {
	of.Path, of.Position, of.broken, of.Damaged = m.path, len(m.sets)+1, err, true
	if len(m.sets) > 0 {
		of.Started = m.sets[len(m.sets)-1].Started
	}
	return &of
}

// begun is a set that can't be read whole, by what it says of itself before the damage.
func (m *media) begun(of Set, from, until int64, why error) *Set {
	lost := m.lost(of, why)
	p := &part{reader: m.mediaFile, container: m.container}
	if m.container != nil {
		start := m.container.start(m.mediaFile, from, until)
		p.reader, from, until = bytes.NewReader(start), 0, int64(len(start))
	}
	if p.tape, _ = walkTape(p.reader, from, until); p.tape == nil {
		return lost
	}
	set := *lost
	set.part, set.Cut = p, true
	if err := set.describe(); err != nil {
		return lost
	}
	set.part, set.Cut = nil, false
	return &set
}

// read finds the blocks of the set between two places, and what it says of itself. whole tells by where its blocks end
// if the file holds all of it, where the file does not say so.
func (m *media) read(ctx context.Context, of Set, from, until int64, whole func(end int64) bool) (set *Set, err error) {
	set = &of
	set.Path, set.Position = m.path, len(m.sets)+1
	p := &part{reader: m.mediaFile, size: until, container: m.container}
	if m.container != nil {
		if p.chain, p.hints, err = readChain(ctx, m.mediaFile, m.container, from, until); err != nil {
			return nil, err
		}
		p.reader, p.size, from = p.chain, p.chain.size(), 0
	}
	if p.tape, err = walkTape(p.reader, from, p.size); err != nil {
		return nil, err
	}
	end := p.tape.end
	if p.chain != nil {
		end = p.chain.at[len(p.chain.at)-1]
	}
	set.Cut = p.tape.cut || p.chain != nil && p.chain.cut || whole != nil && !whole(end)
	set.part = p
	return set, set.describe()
}

// describe reads what the set says of itself: at its end, where it is whole, and as it began where it is cut short.
func (s *Set) describe() (err error) {
	defer guard(&err, func() string { return "its description" })
	head := s.part.tape.find("SSET")
	if head == nil {
		if s.Cut {
			return errCutEarly
		}
		return damaged("a backup set has no beginning")
	}
	s.Compression = "none"
	if c := s.part.container; c != nil {
		s.Encrypted = c.wrapped != nil
		s.Compression = [...]string{"none", "MS_XPRESS", "ZSTD"}[c.packing]
	}
	attributes := u32(head.header, 52)
	s.CopyOnly = attributes&2 != 0
	s.Kind = Full
	switch {
	case attributes&8 != 0:
		s.Kind = Differential
	case s.part.tape.find("MSDA") == nil && s.part.tape.find("MSTL") != nil:
		s.Kind = Log
	}
	s.Name, s.Description, s.User = tapeText(head.header, 64), tapeText(head.header, 68), tapeText(head.header, 76)
	s.Started = tapeDate(head.header, 88)
	s.id = guidAt(head.header, 100)
	if b := s.part.tape.find("VOLB"); b != nil {
		s.Machine = tapeText(b.header, 64)
	}
	if b := s.part.tape.find("MSCI"); b != nil && b.info != nil {
		s.information(b.info)
	}
	if b := s.part.tape.find("MSLS"); b != nil && b.info != nil {
		s.files = nil
		s.information(b.info)
	} else if !s.Cut {
		return damaged("a backup set has no end")
	}
	return nil
}

func (s *Set) information(b []byte) {
	for at := 0; at+8 <= len(b); {
		size := int(u32(b, at+4))
		if size < 8 {
			return
		}
		r := b[at : at+size]
		switch string(r[:4]) {
		case "SCIN":
			if len(r) < 288 {
				break
			}
			switch r[87] {
			case 'D', 'F', 'P':
				s.Kind = Full
			case 'I', 'G', 'Q':
				s.Kind = Differential
			case 'L':
				s.Kind = Log
			}
			s.Partial = bytes.IndexByte([]byte("FPGQ"), r[87]) >= 0
			if v := u32(r, 24); v != 0 {
				s.ServerVersion = fmt.Sprintf("%d.%d.%d", v>>24, v>>16&255, v&0xFFFF)
			}
			s.Compatibility, s.DatabaseVersion = int(r[91]), u16(r, 94)
			s.Database, s.Server = tapeText(r, 104), tapeText(r, 108)
			s.first, s.last, s.checkpoint = lsnAt(r, 32), lsnAt(r, 42), lsnAt(r, 52)
			if started := tapeDate(r, 77); !started.IsZero() {
				s.Started = started
			}
			s.Finished = tapeDate(r, 82)
			s.own = guidAt(r, 224)
			if s.Kind == Differential && len(r) >= 288 {
				s.base = guidAt(r, 272)
			}
		case "SFIN":
			if len(r) < 202 {
				break
			}
			s.files = append(s.files, setFile{
				id: int(u32(r, 20)), kind: u32(r, 28), group: int(u32(r, 36)), name: tapeText(r, 48),
				present: u32(r, 8)&4 != 0 || u32(r, 8)&0x20 != 0,
			})
		}
		at += size
	}
}
