package bookfile

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"path"
	"strings"

	"github.com/MicahParks/dbselect/internal/inflate"
)

// ErrNotBook is a zip file of something else.
var ErrNotBook = errors.New("it is a zip file, and no workbook is in it")

var errZipLocked = errors.New("it is protected by a password. Save a copy without one, and open that")

// Parts are a workbook's, of a format that is a zip file, by their names, which Excel takes in any case of their
// letters.
type Parts struct {
	files map[string]*zip.File
	left  int64
}

// OpenParts lists a zip file's parts.
func OpenParts(file io.ReaderAt, size int64) (*Parts, error) {
	z, err := zip.NewReader(file, size)
	if err != nil {
		return nil, fmt.Errorf("it is damaged: %w", err)
	}
	p := &Parts{files: make(map[string]*zip.File, len(z.File)), left: Most.Parts}
	for _, f := range z.File {
		if f.Flags&1 != 0 {
			return nil, errZipLocked
		}
		if name := partName(f.Name); p.files[name] == nil {
			p.files[name] = f
		}
	}
	return p, nil
}

// Find is a part by its name, nil where there is none.
func (p *Parts) Find(name string) *zip.File {
	return p.files[partName(name)]
}

// Under are the names of the parts in a folder, in small letters.
func (p *Parts) Under(folder string) (names []string) {
	for name := range p.files {
		if strings.HasPrefix(name, partName(folder)) {
			names = append(names, name)
		}
	}
	return names
}

// partName is a part's name as it is looked up. Some programs write \ between its folders.
func partName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.ReplaceAll(name, `\`, "/"), "/"))
}

// Read hands fn a part's reader, bounded by what the parts that say what a workbook is may unpack to. An error of the
// reader's is said of the part, and one of fn's own is returned as it is.
func (p *Parts) Read(f *zip.File, fn func(r io.Reader) error) error {
	if f == nil {
		return ErrNotBook
	}
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("its part %s can't be read: %w", f.Name, err)
	}
	defer func() { _ = r.Close() }()
	bounded := &io.LimitedReader{R: r, N: p.left}
	defer func() { p.left = bounded.N }()
	if err = fn(bounded); err == nil {
		return nil
	}
	if own, ok := errors.AsType[*ownError](err); ok {
		return own.error
	}
	if bounded.N <= 0 {
		return fmt.Errorf("the parts that say what it holds unpack to more than %d MB", Most.Parts>>20)
	}
	return fmt.Errorf("its part %s can't be read: %w", f.Name, err)
}

// ownError is one of what a part says, not of reading it.
type ownError struct{ error }

// Tokens hands fn each element's start and end of a part of XML, with the text between them, until the part ends or fn
// is io.EOF.
func (p *Parts) Tokens(f *zip.File, fn func(t xml.Token) error) error {
	return p.Read(f, func(r io.Reader) error {
		d := xml.NewDecoder(r)
		for {
			t, err := d.RawToken()
			if err == io.EOF && p.whole(r) {
				return nil
			}
			if err != nil {
				return err
			}
			if err := fn(t); err == io.EOF {
				return nil
			} else if err != nil {
				return &ownError{err}
			}
		}
	})
}

func (p *Parts) whole(r io.Reader) bool { return r.(*io.LimitedReader).N > 0 }

// Attr is an element's attribute by its name, whatever its prefix, empty where it has none.
func Attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// Relation is a part's with another: the last word of its kind, and the part it leads to.
type Relation struct{ Kind, Target string }

// Relations are a part's, by their IDs, and the file's own for no part.
func (p *Parts) Relations(of string) (map[string]Relation, error) {
	folder, name := path.Split(of)
	out := map[string]Relation{}
	f := p.Find(folder + "_rels/" + name + ".rels")
	if f == nil {
		return out, nil
	}
	return out, p.Tokens(f, func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "Relationship" || Attr(e, "TargetMode") == "External" {
			return nil
		}
		target := Attr(e, "Target")
		if !strings.HasPrefix(target, "/") {
			target = folder + target
		}
		if len(out) < Listed {
			out[Attr(e, "Id")] = Relation{Kind: path.Base(Attr(e, "Type")), Target: strings.TrimPrefix(path.Clean(target), "/")}
		}
		return nil
	})
}

const (
	// pointEvery is about how much is unpacked between two points at least, and mostPoints how many the sheets of a
	// workbook keep, all together.
	pointEvery = 1 << 20
	mostPoints = 2048
	// idleReaders are kept by the sheets of a workbook, one each at least, to go on from where they are.
	idleReaders = 48
)

// Content is what a part of a zip file unpacks to, read from any place.
type Content struct {
	io.ReaderAt
	Size   int64
	packed *inflate.Stream
	sum    uint32
}

// Packed says how a part is in its file.
type Packed struct {
	Method uint16
	// Size is what it unpacks to, and Sum its checksum, zero where the file states none.
	Size int64
	Sum  uint32
}

// ErrMethod is a part packed in a way that is not read.
var ErrMethod = errors.New("is packed in a way that is not read")

// ContentOf is a part's by a handle on its zip file. The parts read like it unpack to total, and are many.
func ContentOf(f *zip.File, file io.ReaderAt, total int64, many int) (*Content, error) {
	at, err := f.DataOffset()
	if err != nil {
		return nil, err
	}
	src := io.NewSectionReader(file, at, int64(f.CompressedSize64))
	return Packed{Method: f.Method, Size: int64(f.UncompressedSize64), Sum: f.CRC32}.Content(src, src.Size(), total, many)
}

// Content is what packed bytes of src unpack to.
func (p Packed) Content(src io.ReaderAt, packed, total int64, many int) (*Content, error) {
	out := &Content{ReaderAt: src, Size: packed, sum: p.Sum}
	switch p.Method {
	case zip.Store:
	case zip.Deflate:
		if out.Size = p.Size; out.Size < 0 {
			return nil, inflate.ErrCorrupt
		}
		out.packed = inflate.New(src, packed, p.Size, max(pointEvery, total/mostPoints), max(1, idleReaders/max(many, 1)))
		out.ReaderAt = out.packed
	default:
		return nil, ErrMethod
	}
	return out, nil
}

// Prepare reads the whole once, so that it is read from any place after, and holds it to its checksum. seen is given
// all of it, a run at a time.
func (c *Content) Prepare(ctx context.Context, seen func(off int64, p []byte) error) error {
	if c.packed != nil {
		ctx, stop := context.WithCancel(ctx)
		defer stop()
		var refused error
		err := c.packed.Prepare(ctx, c.sum, func(off int64, p []byte) {
			if refused == nil {
				if refused = seen(off, p); refused != nil {
					stop()
				}
			}
		})
		if refused != nil {
			return refused
		}
		return err
	}
	sum, b := crc32.NewIEEE(), make([]byte, 1<<20)
	for off := int64(0); off < c.Size; off += int64(len(b)) {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		n := min(int64(len(b)), c.Size-off)
		if got, err := c.ReadAt(b[:n], off); int64(got) < n {
			if err == io.EOF {
				err = inflate.ErrCorrupt
			}
			return err
		}
		_, _ = sum.Write(b[:n])
		if err := seen(off, b[:n]); err != nil {
			return err
		}
	}
	if c.sum != 0 && sum.Sum32() != c.sum {
		return inflate.ErrCorrupt
	}
	return nil
}

// Held is how many points and readers are kept of it.
func (c *Content) Held() (points, readers int) {
	if c.packed == nil {
		return 0, 0
	}
	return c.packed.Held()
}

// Unpacked is what parts say they unpack to, all together.
func Unpacked(files []*zip.File) int64 {
	total := int64(0)
	for _, f := range files {
		total += int64(min(f.UncompressedSize64, uint64(math.MaxInt64/max(len(files), 1))))
	}
	return total
}

// Progress tells ready of what is read, a few times a second at most.
func Progress(ready func(n int64)) func(off int64, p []byte) error {
	return func(off int64, p []byte) error {
		if off>>22 != (off+int64(len(p)))>>22 {
			ready(off)
		}
		return nil
	}
}

// Perhaps is a part's text that is short, empty where the part is not there or is long.
func (p *Parts) Perhaps(name string) string {
	f := p.Find(name)
	if f == nil || f.UncompressedSize64 > 4096 {
		return ""
	}
	var out bytes.Buffer
	_ = p.Read(f, func(r io.Reader) error {
		_, err := io.Copy(&out, io.LimitReader(r, 4096))
		return err
	})
	return out.String()
}
