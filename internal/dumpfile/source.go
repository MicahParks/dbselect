package dumpfile

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync/atomic"

	"github.com/MicahParks/dbselect/internal/infile"
)

const (
	// maxWindow is the most memory one zstd stream may ask for: what its command line asks for at most.
	maxWindow = 128 << 20
	// maxRatio is how many times what has been read of a file it may unpack to, past freeUnpacked.
	maxRatio = 2000
)

var freeUnpacked int64 = 4 << 30

// ChangedError is a file that is not as it was when it was opened: nothing read from it since can be trusted.
type ChangedError struct{ Path, How string }

func (e *ChangedError) Error() string { return e.Path + " " + e.How + " since it was opened" }

var (
	errClosed   = errors.New("the dump was closed")
	errUnpacked = errors.New("it unpacks to more than dbSelect will read from a file of its size")
)

// source is the file a dump is in.
type source struct {
	path string
	file *os.File
	info fs.FileInfo
	size int64
}

func openSource(path string) (*source, error) {
	f, info, err := infile.Open(path)
	if err != nil {
		return nil, err
	}
	return &source{path: path, file: f, info: info, size: info.Size()}, nil
}

// changed is a ChangedError where the file is no longer what was opened.
func (s *source) changed() error { return changedSince(s.info, s.path, os.Stat) }

// changedSince is a ChangedError where the file that stat finds at a path is not as it was.
func changedSince(was fs.FileInfo, path string, stat func(path string) (fs.FileInfo, error)) error {
	now, err := stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &ChangedError{path, "was deleted"}
	case err != nil:
		return err
	case !os.SameFile(now, was):
		return &ChangedError{path, "was replaced"}
	case now.Size() != was.Size(), !now.ModTime().Equal(was.ModTime()):
		return &ChangedError{path, "was changed"}
	}
	return nil
}

// section is the file from a place on. read counts what is read of it, where it is not nil.
func (s *source) section(from int64, read *atomic.Int64) io.Reader {
	return &counted{Reader: io.NewSectionReader(s.file, from, s.size-from), n: read}
}

type counted struct {
	io.Reader
	n *atomic.Int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.Reader.Read(p)
	if c.n != nil {
		c.n.Add(int64(n))
	}
	return n, err
}

// packing is how text is compressed.
type packing string

const (
	unpacked packing = "none"
	gzipped  packing = "gzip"
	// zlibbed is gzip's stream without gzip's header, as an archive holds it.
	zlibbed packing = "zlib"
	zstded  packing = "zstd"
	lz4ed   packing = "lz4"
	bzipped packing = "bzip2"
	xzed    packing = "xz"
)

func packingOf(start []byte) packing {
	for len(start) >= 8 && binary.LittleEndian.Uint32(start)>>4 == skippable {
		n := binary.LittleEndian.Uint32(start[4:])
		if int64(n) > int64(len(start)-8) {
			break
		}
		start = start[8+n:]
	}
	switch {
	case bytes.HasPrefix(start, []byte{0x1f, 0x8b}):
		return gzipped
	case bytes.HasPrefix(start, []byte("BZh")):
		return bzipped
	case bytes.HasPrefix(start, []byte(xzMagic)):
		return xzed
	case len(start) < 4:
	case binary.LittleEndian.Uint32(start) == zstdMagic:
		return zstded
	case binary.LittleEndian.Uint32(start) == lz4Magic:
		return lz4ed
	}
	return unpacked
}

// unpack reads what raw holds compressed, from a point on where there is one, and makes points by m where it is not
// nil.
func unpack(raw io.Reader, how packing, pt *point, m *marker) (io.ReadCloser, error) {
	var out unpacker
	var err error
	switch how {
	case gzipped, zlibbed:
		out, err = newDeflated(raw, how, pt, m)
	case zstded:
		out, err = newZstd(raw, pt, m)
	case lz4ed:
		out = newLZ4(raw, pt, m)
	case bzipped:
		out, err = newBzip2(raw, pt, m)
	case xzed:
		out, err = newXZ(raw, pt, m)
	default:
		return io.NopCloser(raw), nil
	}
	if err != nil {
		return nil, packed(how, err)
	}
	u := &unpacking{unpacker: out, how: how}
	if pt != nil {
		u.out = pt.out
	}
	return u, nil
}

type unpacker interface {
	io.ReadCloser
	// here is the place in what is compressed that it is read to.
	here() int64
}

// unpacking tells an error by the compression's name, and stops one that gives too much for its size. out is the place in
// the text, for a read from a point to be stopped only where one from the start is.
type unpacking struct {
	unpacker
	how packing
	out int64
}

func (u *unpacking) Read(p []byte) (int, error) {
	n, err := u.unpacker.Read(p)
	u.out += int64(n)
	if u.out > freeUnpacked && u.out/maxRatio > u.here() {
		return 0, errUnpacked
	}
	return n, packed(u.how, err)
}

func packed(how packing, err error) error {
	switch {
	case err == nil || err == io.EOF || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, io.ErrUnexpectedEOF):
		return errUnfinished
	case how == zlibbed:
		how = gzipped
	}
	return fmt.Errorf("%s: %w", how, err)
}

// stream is text that rows are read from more than once.
type stream interface {
	// open reads it from a place on, or from base, a place before that.
	open(ctx *live, at int64) (r io.ReadCloser, base int64, err error)
	// base is where open would begin.
	base(at int64) int64
	// seeks reports that open reads from any place at once, apart that it does from many, and spans that several reads
	// of long parts end sooner than one of all.
	seeks() bool
	apart() bool
	spans() bool
}

// whole is all of a file.
type whole struct {
	*source
	how    packing
	points *points
	// read counts what the read through the file has read of it.
	read *atomic.Int64
}

func newWhole(s *source, how packing, m *room, read *atomic.Int64) *whole {
	w := &whole{source: s, how: how, read: read}
	if how != unpacked {
		w.points = m.points(how, func(ctx *live, in int64) (io.ReadCloser, error) {
			return io.NopCloser(&until{ctx, s.section(in, nil)}), nil
		})
	}
	return w
}

func (w *whole) seeks() bool { return w.points == nil }

func (w *whole) apart() bool { return w.points.many() }

func (w *whole) spans() bool { return w.points.spans() }

func (w *whole) base(at int64) int64 { return w.points.base(at) }

func (w *whole) open(ctx *live, at int64) (io.ReadCloser, int64, error) {
	if w.points != nil {
		return w.points.open(ctx, at)
	}
	return io.NopCloser(&until{ctx, w.section(at, nil)}), at, nil
}

// through reads the file from its first byte to its last.
func (w *whole) through(ctx *live) (io.ReadCloser, error) {
	return unpack(&until{ctx, w.section(0, w.read)}, w.how, nil, w.points.marker())
}
