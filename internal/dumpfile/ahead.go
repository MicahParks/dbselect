package dumpfile

import (
	"errors"
	"io"
	"runtime"

	"github.com/MicahParks/dbselect/internal/crash"
)

// errLetGo ends the unpacking of a part whose read has ended.
var errLetGo = errors.New("the read has ended")

// part is one of a stream's that is unpacked by itself.
type part struct {
	// in is its place in what is compressed, and state what a point there holds.
	in    int64
	state any
	// unpack gives its text in pieces, in a goroutine of its own, and holds what it needs for that.
	unpack func(give func(text []byte) error) error
	// along reads it where unpack is nil, as a part too long to hold is: the next part is asked for after its end.
	along func(place int64) io.Reader
	// size is about what it takes of memory.
	size int64

	pieces chan []byte
	err    error
}

// splitter finds a stream's parts.
type splitter interface {
	// next is io.EOF after the last part.
	next() (*part, error)
	here() int64
}

const (
	// heldAhead is how much memory the parts unpacked at once take at most, where there are two or more.
	heldAhead  = 256 << 20
	mostAhead  = 16
	heldPieces = 8
)

// ahead reads a stream's parts one after another, and unpacks those that follow while it does: more of them the longer
// the read goes on, so that a read of a few rows costs little.
type ahead struct {
	splitter
	m     *marker
	place int64
	width int
	parts []*part
	// reading is the first of the parts where it is read along.
	reading io.Reader
	text    []byte
	// err is what follows the last of the parts, and failed what the read ended with.
	err, failed error
	stop        chan struct{}
}

func newAhead(s splitter, pt *point, m *marker) *ahead {
	a := &ahead{splitter: s, m: m, width: 1, stop: make(chan struct{})}
	if pt != nil {
		a.place = pt.out
	}
	return a
}

func (a *ahead) Read(p []byte) (int, error) {
	for len(a.text) == 0 {
		if a.failed != nil {
			return 0, a.failed
		}
		if a.reading != nil {
			n, err := a.reading.Read(p)
			a.place += int64(n)
			if err == io.EOF {
				a.reading, a.parts = nil, nil
			} else if err != nil {
				a.failed = err
			}
			if n > 0 {
				return n, nil
			}
			continue
		}
		a.more()
		if len(a.parts) == 0 {
			a.failed = a.err
			continue
		}
		first := a.parts[0]
		if first.in > 0 && a.m.wants(a.place, 0) {
			a.m.mark(&point{out: a.place, in: first.in, state: first.state})
		}
		if first.unpack == nil {
			a.reading = first.along(a.place)
			continue
		}
		text, ok := <-first.pieces
		if !ok {
			if a.failed = first.err; a.failed == nil {
				a.parts = a.parts[1:]
				a.width = min(2*a.width, mostAhead, max(1, (runtime.GOMAXPROCS(0)+1)/2))
			}
			continue
		}
		a.text, first.in = text, 0
	}
	n := copy(p, a.text)
	a.m.read(a.place, a.text[:n])
	a.text = a.text[n:]
	a.place += int64(n)
	return n, nil
}

// more begins the unpacking of parts up to the width.
func (a *ahead) more() {
	for a.err == nil && len(a.parts) < a.width {
		held := int64(0)
		for _, p := range a.parts {
			if p.unpack == nil {
				return
			}
			held += p.size
		}
		if n := int64(len(a.parts)); n > 0 && held+held/n > heldAhead {
			return
		}
		p, err := a.next()
		if err != nil {
			a.err = err
			return
		}
		a.parts = append(a.parts, p)
		if p.unpack == nil {
			return
		}
		p.pieces = make(chan []byte, heldPieces)
		stop := a.stop
		crash.Go(func() {
			defer close(p.pieces)
			defer crash.Reported(&p.err)
			p.err = p.unpack(func(text []byte) error {
				select {
				case p.pieces <- text:
					return nil
				case <-stop:
					return errLetGo
				}
			})
		})
	}
}

func (a *ahead) here() int64 { return a.splitter.here() }

func (a *ahead) Close() error {
	if a.failed = errClosed; a.stop != nil {
		close(a.stop)
		a.stop = nil
	}
	a.parts, a.reading, a.text = nil, nil, nil
	return nil
}
