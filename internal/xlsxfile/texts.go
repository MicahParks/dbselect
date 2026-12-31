package xlsxfile

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// textBytes is what a workbook's shared texts may take in memory.
var textBytes = int64(512 << 20)

var errClosed = errors.New("the workbook was closed")

// texts are the texts that a workbook's cells share, read one after another behind whoever asks for one.
type texts struct {
	stop atomic.Bool
	done atomic.Bool
	wait chan struct{}

	mu    sync.RWMutex
	grown *sync.Cond
	// ends are where each text ends, in the blocks in order. A text is in one block.
	blocks [][]byte
	places []textPlace
	err    error
}

type textPlace struct{ block, from, to uint32 }

const textBlock = 1 << 20

func newTexts(f *zip.File) *texts {
	t := &texts{wait: make(chan struct{})}
	t.grown = sync.NewCond(t.mu.RLocker())
	go func() {
		defer close(t.wait)
		err := t.load(f)
		t.mu.Lock()
		t.err = err
		// Under the lock, or one who found it false could begin to wait after the last call to go on.
		t.done.Store(true)
		t.mu.Unlock()
		t.grown.Broadcast()
	}()
	return t
}

func (t *texts) close() {
	t.stop.Store(true)
	<-t.wait
}

func (t *texts) load(f *zip.File) error {
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("its texts can't be read: %w", err)
	}
	defer func() { _ = r.Close() }()
	bounded := &perToken{Reader: r}
	d := xml.NewDecoder(bounded)
	var held int64
	var some [][]byte
	var buf []byte
	flush := func() error {
		t.mu.Lock()
		for _, text := range some {
			last := len(t.blocks) - 1
			if last < 0 || len(t.blocks[last])+len(text) > cap(t.blocks[last]) {
				t.blocks = append(t.blocks, make([]byte, 0, max(textBlock, len(text))))
				last++
			}
			from := len(t.blocks[last])
			t.blocks[last] = append(t.blocks[last], text...)
			t.places = append(t.places, textPlace{block: uint32(last), from: uint32(from), to: uint32(from + len(text))})
			held += int64(len(text)) + 12
		}
		t.mu.Unlock()
		t.grown.Broadcast()
		some, buf = some[:0], buf[:0]
		if held > textBytes {
			return fmt.Errorf("the texts its cells share take more than %d MB of memory", textBytes>>20)
		}
		return nil
	}
	var in rich
	for {
		if t.stop.Load() {
			return errClosed
		}
		bounded.left = longestToken
		token, err := d.RawToken()
		if err == io.EOF {
			return flush()
		}
		if errors.Is(err, errLongText) {
			return errLongText
		}
		if err != nil {
			return fmt.Errorf("its texts can't be read: %w", err)
		}
		switch e := token.(type) {
		case xml.StartElement:
			if e.Name.Local == "si" {
				in = rich{from: len(buf)}
			}
			in.start(e.Name.Local)
		case xml.CharData:
			if in.reads() {
				if buf = append(buf, e...); len(buf)-in.from > longestText {
					return errLongText
				}
			}
		case xml.EndElement:
			in.end(e.Name.Local)
			if e.Name.Local == "si" {
				buf = unescape(buf, in.from)
				if some = append(some, buf[in.from:len(buf):len(buf)]); len(some) == 4096 || len(buf) > textBlock {
					if err := flush(); err != nil {
						return err
					}
				}
			}
		}
	}
}

const (
	// longestText is far more than the 32,767 characters a cell holds.
	longestText = 1 << 20
	// longestToken is one with every character of it escaped.
	longestToken = 10 * longestText
)

// perToken bounds what is read for one token: a decoder holds all of a text before it hands it on.
type perToken struct {
	io.Reader
	left int
}

func (p *perToken) Read(b []byte) (int, error) {
	if p.left <= 0 {
		return 0, errLongText
	}
	n, err := p.Reader.Read(b[:min(len(b), p.left)])
	p.left -= n
	return n, err
}

var errLongText = fmt.Errorf("a text in it is longer than %d MB", longestText>>20)

// rich is a place in a text that may be in runs of several fonts, with their reading beside it, which is no part of it.
type rich struct {
	from     int
	text     bool
	phonetic int
}

func (r *rich) start(name string) {
	switch name {
	case "rPh":
		r.phonetic++
	case "t":
		r.text = true
	}
}

func (r *rich) end(name string) {
	switch name {
	case "rPh":
		r.phonetic--
	case "t":
		r.text = false
	}
}

func (r *rich) reads() bool { return r.text && r.phonetic == 0 }

// unescape reads _x000D_, the way a workbook writes a character that XML has no place for, in the text from a place on.
func unescape(buf []byte, from int) []byte {
	out := from
	for i := from; i < len(buf); i++ {
		if buf[i] == '_' && i+6 < len(buf) && buf[i+1] == 'x' && buf[i+6] == '_' {
			if r, ok := hex4(buf[i+2 : i+6]); ok {
				// What replaces it is shorter.
				out += len(appendRune(buf[out:out], r))
				i += 6
				continue
			}
		}
		buf[out] = buf[i]
		out++
	}
	return buf[:out]
}

func hex4(v []byte) (rune, bool) {
	r := rune(0)
	for _, c := range v {
		switch {
		case '0' <= c && c <= '9':
			r = r<<4 | rune(c-'0')
		case 'a' <= c|0x20 && c|0x20 <= 'f':
			r = r<<4 | rune(c|0x20-'a'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

func appendRune(out []byte, r rune) []byte { return append(out, string(r)...) }

// at is a text by its place. It waits until it is read, and holds until the workbook is closed.
func (t *texts) at(i int) ([]byte, error) {
	if t == nil {
		return nil, errNoText(i)
	}
	if !t.done.Load() {
		t.mu.RLock()
		defer t.mu.RUnlock()
		for i >= len(t.places) && !t.done.Load() {
			t.grown.Wait()
		}
	}
	if i >= len(t.places) {
		if t.err != nil {
			return nil, t.err
		}
		return nil, errNoText(i)
	}
	p := t.places[i]
	return t.blocks[p.block][p.from:p.to:p.to], nil
}

func errNoText(i int) error {
	return fmt.Errorf("a cell is the text number %d, which the workbook does not hold", i)
}
