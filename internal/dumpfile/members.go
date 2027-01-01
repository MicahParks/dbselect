package dumpfile

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// listName is the file that lists what is in a pg_dump folder or tar, and memberName one of a table's rows. A list
// that names another is refused, so that no file but the dump's own is read.
const listName = "toc.dat"

var (
	memberName   = regexp.MustCompile(`^[0-9]{1,10}\.dat$`)
	packedMember = regexp.MustCompile(`^[0-9]{1,10}\.dat(\.gz|\.lz4|\.zst)?$`)
)

// suffixes are what pg_dump adds to a member's name, in the order pg_restore looks for them.
var suffixes = []struct {
	text string
	how  packing
}{{"", unpacked}, {".gz", gzipped}, {".lz4", lz4ed}, {".zst", zstded}}

// member is the file a table's rows are in, in a folder or a tar.
type member struct {
	name string
	how  packing
	// path and info are a folder's file, and tar and at the place of one in a tar.
	path string
	info fs.FileInfo
	tar  *source
	at   int64
	size int64
	// inserts is one of INSERT statements, whose end no COPY marks.
	inserts bool
	points  *points
}

// members are the files of a folder or a tar.
type members struct {
	format string
	folder string
	tar    *source
	inTar  map[string]member
	// end is why a tar can't be read to its end.
	end error
	// named are those the list has given a table.
	named map[string]bool
}

// find is the file of a name that the list gives, nil where it is not there.
func (m *members) find(name string) (*member, error) {
	if !memberName.MatchString(name) {
		return nil, refuse("is a pg_dump archive whose list of tables is damaged: it names %.60q as a table's file", valid([]byte(name)))
	}
	if m.named[name] {
		return nil, refuse("is a pg_dump archive whose list of tables is damaged: it names the file %s twice", name)
	}
	m.named[name] = true
	for _, s := range suffixes {
		full := name + s.text
		if m.tar != nil {
			if out, ok := m.inTar[full]; ok {
				out.how = s.how
				return &out, nil
			}
			continue
		}
		path := filepath.Join(m.folder, full)
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, refuse("holds %s, which is a link or no file: dbSelect reads only the files pg_dump wrote there", full)
		}
		return &member{name: full, how: s.how, path: path, info: info, size: info.Size()}, nil
	}
	return nil, nil
}

// changed is a ChangedError where a folder's file is no longer what was opened.
func (m *member) changed() error {
	if m.tar != nil {
		return nil
	}
	now, err := os.Lstat(m.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &ChangedError{m.path, "was deleted"}
	case err != nil:
		return err
	case !os.SameFile(now, m.info):
		return &ChangedError{m.path, "was replaced"}
	case now.Size() != m.size, !now.ModTime().Equal(m.info.ModTime()):
		return &ChangedError{m.path, "was changed"}
	}
	return nil
}

// keeps has points kept of a member that is compressed.
func (m *member) keeps(room *room) {
	if m.how != unpacked {
		m.points = room.points(m.how, m.raw)
	}
}

func (m *member) seeks() bool { return m.points == nil }

func (m *member) apart() bool { return m.points.many() }

func (m *member) spans() bool { return m.points.spans() }

func (m *member) base(at int64) int64 { return m.points.base(at) }

func (m *member) open(ctx *live, at int64) (io.ReadCloser, int64, error) {
	var r io.ReadCloser
	var err error
	if m.points != nil {
		if r, at, err = m.points.open(ctx, at); errors.Is(err, io.EOF) {
			err = errUnfinished
		}
	} else {
		r, err = m.raw(ctx, at)
	}
	if err != nil {
		return nil, 0, err
	}
	return &memberRead{ReadCloser: r, inserts: m.inserts}, at, nil
}

// raw reads the file as it is, from a place in it on.
func (m *member) raw(ctx *live, at int64) (io.ReadCloser, error) {
	if m.tar != nil {
		return io.NopCloser(&until{ctx, io.NewSectionReader(m.tar.file, m.at+at, m.size-at)}), nil
	}
	if err := m.changed(); err != nil {
		return nil, err
	}
	f, err := os.Open(m.path)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err != nil || !os.SameFile(info, m.info) {
		_ = f.Close()
		return nil, cmp.Or(err, error(&ChangedError{m.path, "was replaced"}))
	}
	return &section{&until{ctx, io.NewSectionReader(f, at, m.size-at)}, f}, nil
}

// section is a part of a file that is open for it alone.
type section struct {
	io.Reader
	io.Closer
}

// memberRead reads a member. One of INSERT statements ends with two empty lines, by which it is known to be whole.
type memberRead struct {
	io.ReadCloser
	inserts bool
	last    [2]byte
}

func (r *memberRead) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	switch {
	case n >= 2:
		r.last = [2]byte(p[n-2 : n])
	case n == 1:
		r.last = [2]byte{r.last[1], p[0]}
	}
	if err == io.EOF && r.inserts && r.last != [2]byte{'\n', '\n'} {
		err = errUnfinished
	}
	return n, err
}

const tarBlock = 512

// openTar finds the files of a tar as pg_dump writes one: files alone, by short names.
func openTar(s *source) (*members, error) {
	m := &members{format: "tar archive", tar: s, inTar: map[string]member{}, named: map[string]bool{}}
	var head [tarBlock]byte
	for at, n := int64(0), 0; ; n++ {
		if n > maxEntries {
			return nil, refuse("is a tar archive of more than %d files", maxEntries)
		}
		if at+tarBlock > s.size {
			m.end = errUnfinished
			break
		}
		if _, err := s.file.ReadAt(head[:], at); err != nil {
			return nil, err
		}
		if head == [tarBlock]byte{} {
			break
		}
		size, ok := tarSize(head[124:136])
		if !ok || !tarSum(head) {
			m.end = fmt.Errorf("the tar is damaged at byte %d", at)
			break
		}
		name, _, _ := bytes.Cut(head[:100], []byte{0})
		at += tarBlock
		if known := string(name); known == listName || packedMember.MatchString(known) {
			if kind := head[156]; kind != '0' && kind != 0 {
				return nil, refuse("holds %s, which is a link or no file: dbSelect reads only the files pg_dump wrote there", known)
			}
			if _, twice := m.inTar[known]; twice {
				return nil, refuse("is a tar archive that holds %s twice", known)
			}
			m.inTar[known] = member{name: known, tar: s, at: at, size: min(size, s.size-at)}
		}
		if size > s.size-at {
			m.end = errUnfinished
			break
		}
		at += (size + tarBlock - 1) / tarBlock * tarBlock
	}
	return m, nil
}

// tarSize is a size in octal, or in binary after a byte of 0x80, as pg_dump writes one of 8 GB or more.
func tarSize(field []byte) (int64, bool) {
	if field[0] == 0x80 {
		n := int64(0)
		for i, b := range field[1:] {
			if i < 3 && b != 0 || i == 3 && b > 0x7f {
				return 0, false
			}
			n = n<<8 | int64(b)
		}
		return n, true
	}
	n, err := strconv.ParseUint(strings.Trim(string(field), " \x00"), 8, 63)
	return int64(n), err == nil
}

// tarSum reports a header whose sum is the one it names, its own field counted as spaces.
func tarSum(head [tarBlock]byte) bool {
	want, err := strconv.ParseInt(strings.Trim(string(head[148:156]), " \x00"), 8, 32)
	sum := int64(8 * ' ')
	for i, b := range head {
		if i < 148 || i >= 156 {
			sum += int64(b)
		}
	}
	return err == nil && sum == want
}

// memberReaders is how many files of a folder or a tar are read at once.
const memberReaders = 4

// readMembers reads each table's file through, a few at once, which alone says whether the dump is whole. A table asked
// for meanwhile does not wait for those before it.
func (d *Dump) readMembers(tables []*Table) error {
	lists := d.done.Load()
	at, next, still := lists, 0, false
	var under []*Table
	err := d.wait(d.ctx, func() (bool, error) {
		goes := d.goesOn(&still)
		under = slices.DeleteFunc(under, func(t *Table) bool {
			read := t.settled || t.finished
			if read {
				at += t.member.size
			}
			return read
		})
		for ; goes && len(under) < memberReaders && next < len(tables); next++ {
			if t := tables[next]; t.member != nil {
				d.index(t)
				under = append(under, t)
			}
		}
		if len(under) > 0 {
			d.current = under[0]
		}
		d.done.Store(at)
		return goes && len(under) == 0 && next == len(tables), nil
	})
	if err != nil {
		return err
	}
	var failed error
	failedAt, cut := int64(0), false
	d.mu.Lock()
	at = lists
	for _, t := range tables {
		cut = cut || t.short || t.missing
		if t.err != nil && failed == nil {
			failed, failedAt = t.err, at
		}
		if t.member != nil {
			at += t.member.size
		}
	}
	d.current, d.ended = nil, true
	d.mu.Unlock()
	switch end := d.members.end; {
	case failed != nil:
		d.done.Store(failedAt)
		return failed
	case end != nil:
		return end
	case cut:
		return errUnfinished
	}
	return nil
}
