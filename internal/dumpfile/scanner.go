package dumpfile

import (
	"bytes"
	"errors"
	"io"
)

// firstWindow is what a scanner holds of the file to begin with. It holds more only for a row or a statement that is
// longer, up to its limit.
const firstWindow = 256 << 10

// scanner reads a stream through a window, whose bytes from keep on stay where the caller can name them.
type scanner struct {
	r   io.Reader
	buf []byte
	// base is the place in the stream of buf[0], and buf[pos:end] is not read yet.
	base     int64
	pos, end int
	// keep is the first byte that must stay, below zero where none must.
	keep int
	// line is the line buf[counted] is on, from 1.
	line    int64
	counted int
	err     error
	// limit is the most the window grows to. What is longer is let go of, keep with it, and long says so.
	limit int
	long  bool
}

func newScanner(r io.Reader, base int64, limit int) *scanner {
	return &scanner{r: r, buf: make([]byte, firstWindow), base: base, keep: -1, line: 1, limit: limit}
}

// overText scans bytes in memory.
func overText(text []byte) *scanner {
	return &scanner{buf: text, end: len(text), keep: -1, line: 1, err: io.EOF, limit: len(text)}
}

func (s *scanner) offset() int64 { return s.base + int64(s.pos) }

// lineHere is the line of the next byte.
func (s *scanner) lineHere() int64 {
	s.count(s.pos)
	return s.line
}

func (s *scanner) count(to int) {
	if to > s.counted {
		s.line += int64(bytes.Count(s.buf[s.counted:to], newline))
		s.counted = to
	}
}

var newline = []byte{'\n'}

// fill reads more of the stream after what is unread. It is false at the stream's end and on its error, both in err.
func (s *scanner) fill() bool {
	if s.err != nil {
		return false
	}
	from := s.pos
	if s.keep >= 0 {
		from = s.keep
	}
	if from == 0 && s.end == len(s.buf) && len(s.buf) >= s.limit {
		s.keep, s.long = -1, true
		from = s.pos
	}
	if s.end == len(s.buf) || from > len(s.buf)/2 {
		s.count(from)
		held := s.buf[from:s.end]
		into := s.buf
		switch {
		case len(held) == len(s.buf):
			into = make([]byte, min(2*len(s.buf), max(s.limit, 2*firstWindow)))
		case len(s.buf) > 4*firstWindow && len(held) < firstWindow/2:
			// A long row's room is not kept for the short ones after it.
			into = make([]byte, firstWindow)
		}
		copy(into, held)
		s.buf = into
		s.base += int64(from)
		s.pos -= from
		s.end -= from
		s.counted -= from
		if s.keep >= 0 {
			s.keep = 0
		}
	}
	for range 100 {
		n, err := s.r.Read(s.buf[s.end:])
		s.end += n
		if err != nil {
			s.err = err
		}
		if n > 0 {
			return true
		}
		if err != nil {
			return false
		}
	}
	s.err = io.ErrNoProgress
	return false
}

// failed is why the stream ended before its end, nil where it did not.
func (s *scanner) failed() error {
	if s.err == nil || errors.Is(s.err, io.EOF) {
		return nil
	}
	return s.err
}

// peek is the byte n after the next, and false past the end.
func (s *scanner) peek(n int) (byte, bool) {
	for s.pos+n >= s.end {
		if !s.fill() {
			return 0, false
		}
	}
	return s.buf[s.pos+n], true
}

// at reports text next.
func (s *scanner) at(text string) bool {
	for s.pos+len(text) > s.end {
		if !s.fill() {
			return false
		}
	}
	return string(s.buf[s.pos:s.pos+len(text)]) == text
}

// skipLine reads to the next line, and is false where the stream ends first. Nothing is held but from keep on.
func (s *scanner) skipLine() bool {
	for {
		if i := bytes.IndexByte(s.buf[s.pos:s.end], '\n'); i >= 0 {
			s.pos += i + 1
			return true
		}
		s.pos = s.end
		if !s.fill() {
			return false
		}
	}
}

// restOfLine reads a line of at most a few thousand bytes that are kept, without its end, and all of a longer one.
func (s *scanner) restOfLine() (string, bool) {
	var out []byte
	for {
		i := bytes.IndexByte(s.buf[s.pos:s.end], '\n')
		part := s.buf[s.pos:s.end]
		if i >= 0 {
			part = part[:i]
		}
		if room := shownText - len(out); room > 0 {
			out = append(out, part[:min(len(part), room)]...)
		}
		s.pos += len(part)
		if i >= 0 {
			s.pos++
			return string(bytes.TrimSuffix(out, []byte{'\r'})), true
		}
		if !s.fill() {
			return string(out), false
		}
	}
}

// skipTo passes over bytes up to a place in the stream.
func (s *scanner) skipTo(offset int64) bool {
	s.keep = -1
	for s.offset() < offset {
		if s.pos == s.end && !s.fill() {
			return false
		}
		s.pos += int(min(int64(s.end-s.pos), offset-s.offset()))
	}
	return true
}
