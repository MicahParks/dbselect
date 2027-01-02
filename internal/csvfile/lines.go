package csvfile

import (
	"bytes"
	"context"
	"sync"
	"sync/atomic"

	"github.com/MicahParks/dbselect/internal/crash"
)

// linesBlock is how much of a file one count of its lines is of.
const linesBlock = 1 << 20

// lineCounts are the line breaks before each block of the file, as far as they were asked for.
type lineCounts struct {
	mu     sync.Mutex
	before []int64
}

// Lines are the lines, counted from 1, that the bytes at offsets are on. It reads the file up to the last of them once,
// and what it counted is kept.
func (f *File) Lines(ctx context.Context, offsets []int64) ([]int64, error) {
	f.lines.mu.Lock()
	defer f.lines.mu.Unlock()
	last := int64(0)
	for _, off := range offsets {
		last = max(last, off/linesBlock)
	}
	if err := f.countLines(ctx, last); err != nil {
		return nil, err
	}
	out := make([]int64, len(offsets))
	var raw []byte
	at := int64(-1)
	for i, off := range offsets {
		block := off / linesBlock
		if block != at {
			var err error
			if raw, err = f.lineBlock(raw, block); err != nil {
				return nil, err
			}
			at = block
		}
		out[i] = 1 + f.lines.before[block] + f.breaks(raw, int(off-block*linesBlock))
	}
	return out, f.unchanged()
}

// countLines counts the line breaks before each block, the last given among them.
func (f *File) countLines(ctx context.Context, last int64) error {
	if len(f.lines.before) == 0 {
		f.lines.before = []int64{0}
	}
	have := int64(len(f.lines.before)) - 1
	if last <= have {
		return nil
	}
	counts := make([]int64, last-have)
	errs := make([]error, f.options.Workers)
	var next atomic.Int64
	var wg crash.WaitGroup
	for w := range errs {
		wg.Go(func() {
			var raw []byte
			for {
				i := next.Add(1) - 1
				if i >= int64(len(counts)) || errs[w] != nil {
					return
				}
				if errs[w] = ctx.Err(); errs[w] == nil {
					if raw, errs[w] = f.lineBlock(raw, have+i); errs[w] == nil {
						counts[i] = f.breaks(raw, linesBlock)
					}
				}
			}
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	for _, n := range counts {
		f.lines.before = append(f.lines.before, f.lines.before[len(f.lines.before)-1]+n)
	}
	return nil
}

// lineBlock reads a block and the character after it.
func (f *File) lineBlock(raw []byte, block int64) ([]byte, error) {
	from := block * linesBlock
	raw = append(raw[:0], make([]byte, max(0, min(linesBlock+2, f.stat.Size()-from)))...)
	return raw, f.readAt(raw, from)
}

// breaks counts the lines that end in the first n bytes of a block: at a line feed, or at a carriage return with none
// after it.
func (f *File) breaks(raw []byte, n int) int64 {
	n = min(n, len(raw))
	if codec := codecs[f.layout.Encoding]; f.content == nil && codec.unit == 2 {
		out := int64(0)
		char := func(i int) uint16 {
			if i+1 >= len(raw) {
				return 0
			}
			return codec.order.Uint16(raw[i:])
		}
		for i := 0; i+1 < n; i += 2 {
			if c := char(i); c == '\n' || c == '\r' && char(i+2) != '\n' {
				out++
			}
		}
		return out
	}
	out := int64(bytes.Count(raw[:n], []byte{'\n'}))
	if returns := bytes.Count(raw[:n], []byte{'\r'}); returns > 0 {
		out += int64(returns - bytes.Count(raw[:min(n+1, len(raw))], []byte("\r\n")))
	}
	return out
}
