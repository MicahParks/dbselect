package dumpfile

import (
	"cmp"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"slices"
	"sort"
	"sync"
	"unsafe"

	"github.com/klauspost/compress/zstd"
)

// A compressed stream is read from its start alone, unless what its reader held at a place is kept: then another
// reader goes on from there. Such places are kept as the read through a dump passes them.
var (
	// pointEvery is how much text is between two points at least, and windowsEvery how many times what a point holds,
	// so that keeping them costs the read nothing that is felt. xz is read so slowly that its may be nearer.
	pointEvery     int64 = 4 << 20
	windowsEvery   int64 = 16
	xzWindowsEvery int64 = 4
	// proofSize is how much of the text after a point is held against its sum when it is read from there.
	proofSize int64 = 64 << 10
)

// pointCost is about what a point takes beside its window.
const pointCost = 1 << 10

// mostPoints is how much memory the points of a dump may take, all its tables' together. Past it, every second is let
// go of.
var mostPoints int64 = 64 << 20

// room is the memory that the points of a dump share.
type room struct {
	mu      sync.Mutex
	held    int64
	scale   int64
	streams []*points
}

func newRoom() *room { return &room{scale: 1} }

// point is a place in a stream that a read can begin at.
type point struct {
	// out is the place in the text, and in in what is compressed.
	out, in int64
	// window is the text before it that what follows may repeat, by zstd once packed says so.
	window []byte
	packed bool
	// also is the place before it of alsoSize bytes that a reader needs too, zero for none.
	also, alsoSize int64
	// state is what else a reader of the compression needs there.
	state any
	// sum is of the proofSize bytes after it.
	sum uint32
}

func (p *point) cost() int64 {
	if s, ok := p.state.(xzPoint); ok && s.inside != nil {
		return int64(len(p.window)) + pointCost + int64(unsafe.Sizeof(lzma2{}))
	}
	return int64(len(p.window)) + pointCost
}

// packedWindow is how long a window is worth packing.
const packedWindow = 1 << 20

var windowPacker = sync.OnceValues(func() (*zstd.Encoder, *zstd.Decoder) {
	w, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderConcurrency(1), zstd.WithWindowSize(1<<20))
	if err != nil {
		panic(err)
	}
	r, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(0))
	if err != nil {
		panic(err)
	}
	return w, r
})

// pack makes a point's window smaller, beside the read.
func (p *points) pack(pt *point) {
	w, _ := windowPacker()
	packed := slices.Clip(w.EncodeAll(pt.window, nil))
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	if slices.Contains(p.list, pt) {
		p.room.held -= int64(len(pt.window) - len(packed))
	}
	pt.window, pt.packed = packed, true
}

// whole is a point with its window as it was.
func (p *points) whole(pt *point) (*point, error) {
	p.room.mu.Lock()
	out := *pt
	p.room.mu.Unlock()
	if !out.packed {
		return &out, nil
	}
	_, r := windowPacker()
	var err error
	out.window, err = r.DecodeAll(out.window, nil)
	return &out, err
}

// points are those kept of one stream.
type points struct {
	room *room
	how  packing
	// raw reads what is compressed, from a place in it on.
	raw  func(ctx *live, in int64) (io.ReadCloser, error)
	list []*point
}

func (m *room) points(how packing, raw func(ctx *live, in int64) (io.ReadCloser, error)) *points {
	return &points{room: m, how: how, raw: raw}
}

// before is the last point at a place or before it, nil where the stream's start is.
func (p *points) before(at int64) *point {
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	i := sort.Search(len(p.list), func(i int) bool { return p.list[i].out > at })
	if i == 0 {
		return nil
	}
	return p.list[i-1]
}

// base is the place that a read of one begins at. Those that are nil are of text that is not compressed.
func (p *points) base(at int64) int64 {
	if p == nil {
		return at
	}
	if pt := p.before(at); pt != nil {
		return pt.out
	}
	return 0
}

// many reports that few reads begin at the start.
func (p *points) many() bool {
	if p == nil {
		return true
	}
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	return len(p.list) > 3
}

// spans reports that one read keeps one processor busy, and not as many as there are.
func (p *points) spans() bool {
	if p == nil {
		return true
	}
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	if p.how != bzipped && p.how != xzed {
		return true
	}
	return slices.ContainsFunc(p.list, func(pt *point) bool {
		s, ok := pt.state.(xzPoint)
		return ok && s.inside != nil
	})
}

func (p *points) marker() *marker {
	if p == nil {
		return nil
	}
	return &marker{points: p}
}

// wants reports that a place is far enough from the last point to be one that holds a window of some size.
func (p *points) wants(out int64, window int) bool {
	p.room.mu.Lock()
	defer p.room.mu.Unlock()
	last := int64(0)
	if n := len(p.list); n > 0 {
		last = p.list[n-1].out
	}
	every := windowsEvery
	if p.how == xzed {
		every = xzWindowsEvery
	}
	return out-last >= p.room.scale*max(pointEvery, every*int64(window))
}

// add keeps a point, unless another read has kept one there since.
func (p *points) add(pt *point) {
	m := p.room
	m.mu.Lock()
	defer m.mu.Unlock()
	if n := len(p.list); n > 0 && p.list[n-1].out >= pt.out {
		return
	}
	if len(p.list) == 0 {
		m.streams = append(m.streams, p)
	}
	p.list = append(p.list, pt)
	m.held += pt.cost()
	if len(pt.window) >= packedWindow {
		go p.pack(pt)
	}
	for m.held > mostPoints && len(m.streams) > 0 {
		m.scale *= 2
		m.held = 0
		for _, s := range m.streams {
			kept := s.list[:0]
			for i, pt := range s.list {
				if i%2 == 1 {
					kept = append(kept, pt)
					m.held += pt.cost()
				}
			}
			clear(s.list[len(kept):])
			s.list = kept
		}
		m.streams = slices.DeleteFunc(m.streams, func(s *points) bool { return len(s.list) == 0 })
	}
}

// drop lets go of a point that the text can't be read from.
func (p *points) drop(pt *point) {
	m := p.room
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.Index(p.list, pt); i >= 0 {
		p.list = slices.Delete(p.list, i, i+1)
		m.held -= pt.cost()
	}
}

// errPoint is a point that is none.
var errPoint = errors.New("the text can't be read from there")

// triedPoints is how many points a read tries before it begins at the stream's start.
const triedPoints = 4

// open reads the text from a place on, or from base, a place before that.
func (p *points) open(ctx *live, at int64) (r io.ReadCloser, base int64, err error) {
	for range triedPoints {
		pt := p.before(at)
		if pt == nil {
			break
		}
		r, err := p.from(ctx, pt)
		if err == nil {
			return r, pt.out, nil
		}
		if ctx.Err() != nil || !errors.Is(err, errPoint) {
			return nil, 0, cmp.Or(ctx.Err(), err)
		}
		p.drop(pt)
	}
	r, err = p.from(ctx, nil)
	return r, 0, err
}

// from reads the text from a point on, or from its start, and keeps points where there are none yet.
func (p *points) from(ctx *live, pt *point) (io.ReadCloser, error) {
	in := int64(0)
	if pt != nil {
		var err error
		if pt, err = p.whole(pt); err != nil {
			return nil, errors.Join(errPoint, err)
		}
		in = pt.in
	}
	raw, err := p.raw(ctx, in)
	if err != nil {
		return nil, err
	}
	if pt != nil && pt.also > 0 {
		also, err := p.raw(ctx, pt.also)
		if err != nil {
			_ = raw.Close()
			return nil, err
		}
		defer func() { _ = also.Close() }()
		raw = &section{io.MultiReader(io.LimitReader(also, pt.alsoSize), raw), raw}
	}
	out, err := unpack(raw, p.how, pt, p.marker())
	if err != nil {
		_ = raw.Close()
		return nil, err
	}
	r := &pointed{ReadCloser: out, raw: raw}
	if pt == nil {
		return r, nil
	}
	proof := make([]byte, proofSize)
	if _, err := io.ReadFull(out, proof); err != nil || crc32.Checksum(proof, castagnoli) != pt.sum {
		_ = r.Close()
		return nil, errors.Join(errPoint, err)
	}
	r.held = proof
	return r, nil
}

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// pointed is a read from a point, whose first bytes were read to prove it.
type pointed struct {
	io.ReadCloser
	raw  io.Closer
	held []byte
}

func (r *pointed) Read(p []byte) (int, error) {
	if len(r.held) > 0 {
		n := copy(p, r.held)
		r.held = r.held[n:]
		return n, nil
	}
	return r.ReadCloser.Read(p)
}

func (r *pointed) Close() error { return errors.Join(r.ReadCloser.Close(), r.raw.Close()) }

// marker makes points of the places a reader passes. One that is nil makes none.
type marker struct {
	points *points
	// next is a place that is a point once the text after it is read, and sum of what is.
	next *point
	sum  uint32
}

// wants reports that a place should be marked.
func (m *marker) wants(out int64, window int) bool {
	return m != nil && m.next == nil && m.points.wants(out, window)
}

func (m *marker) mark(pt *point) { m.next, m.sum = pt, 0 }

// read takes in what was unpacked at a place.
func (m *marker) read(out int64, text []byte) {
	if m == nil || m.next == nil {
		return
	}
	from, to := m.next.out-out, m.next.out+proofSize-out
	if from >= int64(len(text)) {
		return
	}
	m.sum = crc32.Update(m.sum, castagnoli, text[max(from, 0):min(to, int64(len(text)))])
	if to <= int64(len(text)) {
		m.next.sum = m.sum
		m.points.add(m.next)
		m.next = nil
	}
}

// live is the context of whoever reads a stream now. One kept between two pages has the next one's.
type live struct {
	context.Context
	// cut is that a read ended with it, which what is between may not have told of yet: it is not to be read on from.
	cut bool
}

// until ends a read once its context does.
type until struct {
	ctx *live
	io.Reader
}

func (u *until) Read(p []byte) (int, error) {
	if err := u.ctx.Err(); err != nil {
		u.ctx.cut = true
		return 0, err
	}
	return u.Reader.Read(p)
}
