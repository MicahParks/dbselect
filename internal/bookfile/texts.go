package bookfile

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/MicahParks/dbselect/internal/crash"
)

// Most is what a workbook may take in memory: the texts its cells share, and what the parts that say what it is unpack
// to, all together.
var Most = struct{ Texts, Parts int64 }{Texts: 512 << 20, Parts: 256 << 20}

var errClosed = errors.New("the workbook was closed")

// LongestText is far more than the 32,767 characters a cell holds.
const LongestText = 1 << 20

// ErrLongText is a text of more.
var ErrLongText = fmt.Errorf("a text in it is longer than %d MB", LongestText>>20)

// Texts are the texts that a workbook's cells share, read one after another behind whoever asks for one.
type Texts struct {
	stop atomic.Bool
	done atomic.Bool
	wait chan struct{}

	mu    sync.RWMutex
	grown *sync.Cond
	// places are where each text is, in the blocks. A text is in one block.
	blocks [][]byte
	places []textPlace
	err    error

	// some are texts read and not yet in the blocks, and held is what those that are take.
	some []byte
	ends []int
	held int64
}

type textPlace struct{ block, from, to uint32 }

const (
	textBlock = 1 << 20
	// textsAtOnce are put in the blocks together.
	textsAtOnce = 4096
)

// ReadTexts begins to read a workbook's texts. read adds each, in their order, and asks Stopped between them.
func ReadTexts(read func(t *Texts) error) *Texts {
	t := &Texts{wait: make(chan struct{})}
	t.grown = sync.NewCond(t.mu.RLocker())
	crash.Go(func() {
		defer close(t.wait)
		err := func() (err error) {
			defer crash.Reported(&err)
			if err = read(t); err == nil {
				err = t.flush()
			}
			return err
		}()
		t.mu.Lock()
		t.err = err
		// Under the lock, or one who found it false could begin to wait after the last call to go on.
		t.done.Store(true)
		t.mu.Unlock()
		t.grown.Broadcast()
	})
	return t
}

func (t *Texts) close() {
	t.stop.Store(true)
	<-t.wait
}

// Stopped is an error once the workbook is closed.
func (t *Texts) Stopped() error {
	if t.stop.Load() {
		return errClosed
	}
	return nil
}

// Add adds a text, of which it keeps a copy.
func (t *Texts) Add(text []byte) error {
	if len(text) > LongestText {
		return ErrLongText
	}
	t.some = append(t.some, text...)
	if t.ends = append(t.ends, len(t.some)); len(t.ends) < textsAtOnce && len(t.some) < textBlock {
		return nil
	}
	return t.flush()
}

func (t *Texts) flush() error {
	t.mu.Lock()
	from := 0
	for _, to := range t.ends {
		text, last := t.some[from:to], len(t.blocks)-1
		if last < 0 || len(t.blocks[last])+len(text) > cap(t.blocks[last]) {
			t.blocks = append(t.blocks, make([]byte, 0, max(textBlock, len(text))))
			last++
		}
		at := len(t.blocks[last])
		t.blocks[last] = append(t.blocks[last], text...)
		t.places = append(t.places, textPlace{block: uint32(last), from: uint32(at), to: uint32(at + len(text))})
		t.held += int64(len(text)) + 12
		from = to
	}
	t.mu.Unlock()
	t.grown.Broadcast()
	t.some, t.ends = t.some[:0], t.ends[:0]
	if t.held > Most.Texts {
		return fmt.Errorf("the texts its cells share take more than %d MB of memory", Most.Texts>>20)
	}
	return t.Stopped()
}

// At is a text by its place. It waits until it is read, and holds until the workbook is closed.
func (t *Texts) At(i int) ([]byte, error) {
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
