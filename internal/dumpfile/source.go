package dumpfile

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sync/atomic"

	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/zlib"
	"github.com/klauspost/compress/zstd"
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
	// Opening a pipe waits for its writer.
	info, err := os.Stat(path)
	if err == nil && !info.Mode().IsRegular() {
		err = errors.New("it is not a file")
	}
	if err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if info, err = f.Stat(); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &source{path: path, file: f, info: info, size: info.Size()}, nil
}

// changed is a ChangedError where the file is no longer what was opened.
func (s *source) changed() error {
	now, err := os.Stat(s.path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return &ChangedError{s.path, "was deleted"}
	case err != nil:
		return err
	case !os.SameFile(now, s.info):
		return &ChangedError{s.path, "was replaced"}
	case now.Size() != s.size, !now.ModTime().Equal(s.info.ModTime()):
		return &ChangedError{s.path, "was changed"}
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

// until ends a read once its context does.
type until struct {
	ctx context.Context
	io.Reader
}

func (u *until) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		return 0, err
	}
	return u.Reader.Read(p)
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
)

func packingOf(start []byte) packing {
	switch {
	case bytes.HasPrefix(start, []byte{0x1f, 0x8b}):
		return gzipped
	case bytes.HasPrefix(start, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		return zstded
	case len(start) >= 4 && binary.LittleEndian.Uint32(start) == lz4Magic:
		return lz4ed
	}
	return unpacked
}

// unpack reads what r holds, compressed.
func unpack(r io.Reader, how packing) (io.ReadCloser, error) {
	in := &counted{Reader: r, n: new(atomic.Int64)}
	var out io.ReadCloser
	switch how {
	case gzipped:
		z, err := gzip.NewReader(bufio.NewReaderSize(in, 64<<10))
		if err != nil {
			return nil, packed(how, err)
		}
		out = z
	case zlibbed:
		z, err := zlib.NewReader(bufio.NewReaderSize(in, 64<<10))
		if err != nil {
			return nil, packed(how, err)
		}
		out = z
	case zstded:
		z, err := zstd.NewReader(in, zstd.WithDecoderConcurrency(1), zstd.WithDecoderLowmem(true), zstd.WithDecoderMaxWindow(maxWindow))
		if err != nil {
			return nil, packed(how, err)
		}
		out = z.IOReadCloser()
	case lz4ed:
		out = io.NopCloser(newLZ4(in))
	default:
		return io.NopCloser(r), nil
	}
	return &unpacking{ReadCloser: out, how: how, in: in.n}, nil
}

// unpacking tells an error by the compression's name, and stops one that gives too much for its size.
type unpacking struct {
	io.ReadCloser
	how packing
	in  *atomic.Int64
	out int64
}

func (u *unpacking) Read(p []byte) (int, error) {
	n, err := u.ReadCloser.Read(p)
	u.out += int64(n)
	if u.out > freeUnpacked && u.out/maxRatio > u.in.Load() {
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
	open(ctx context.Context, at int64) (r io.ReadCloser, base int64, err error)
	// seeks reports that open reads from any place at once.
	seeks() bool
}

// whole is all of a file.
type whole struct {
	*source
	how packing
}

func (w *whole) seeks() bool { return w.how == unpacked }

func (w *whole) open(ctx context.Context, at int64) (io.ReadCloser, int64, error) {
	return w.counting(ctx, at, nil)
}

func (w *whole) counting(ctx context.Context, at int64, read *atomic.Int64) (io.ReadCloser, int64, error) {
	if w.how == unpacked {
		return io.NopCloser(&until{ctx, w.section(at, read)}), at, nil
	}
	r, err := unpack(&until{ctx, w.section(0, read)}, w.how)
	return r, 0, err
}
