package testdata

import (
	"fmt"
	"math"
	"math/bits"
	"regexp/syntax"
	"slices"
	"unicode"
	"unicode/utf8"
)

const (
	// endless is a size too large to count: no fill reaches its end.
	endless = math.MaxInt64
	// mostRepeats is how often what may repeat without end does.
	mostRepeats = 8
	// patternLength is the longest pattern read, and patternNodes the most parts one has.
	patternLength = 1000
	patternNodes  = 10_000
)

// pattern writes the texts a regular expression matches, each by a number of its own.
type pattern struct {
	size uint64
	// longest is the most characters one has.
	longest int
	write   func(buf []byte, k uint64) []byte
	// draw writes one at random, each of its parts drawn alone: a number this side of endless would leave the first
	// parts of a long one alike.
	draw func(buf []byte, d *draws) []byte
}

func literal(text string, length int) pattern {
	return pattern{
		size: 1, longest: length,
		write: func(buf []byte, _ uint64) []byte { return append(buf, text...) },
		draw:  func(buf []byte, _ *draws) []byte { return append(buf, text...) },
	}
}

func times(a, b uint64) uint64 {
	high, low := bits.Mul64(a, b)
	if high > 0 || low > endless {
		return endless
	}
	return low
}

func plus(a, b uint64) uint64 {
	if a+b > endless {
		return endless
	}
	return a + b
}

func readPattern(text string) (pattern, error) {
	if len(text) > patternLength {
		return pattern{}, fmt.Errorf("it is longer than %d characters", patternLength)
	}
	re, err := syntax.Parse(text, syntax.Perl)
	if err != nil {
		return pattern{}, err
	}
	nodes := 0
	return patternOf(re, &nodes)
}

func patternOf(re *syntax.Regexp, nodes *int) (pattern, error) {
	if *nodes++; *nodes > patternNodes {
		return pattern{}, fmt.Errorf("it is too long to write out")
	}
	switch re.Op {
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText, syntax.OpWordBoundary:
		return literal("", 0), nil
	case syntax.OpLiteral:
		if slices.Contains(re.Rune, 0) {
			return pattern{}, fmt.Errorf("a text holds no zero character")
		}
		return literal(string(re.Rune), len(re.Rune)), nil
	case syntax.OpCharClass, syntax.OpAnyChar, syntax.OpAnyCharNotNL:
		return classOf(re)
	case syntax.OpCapture:
		return patternOf(re.Sub[0], nodes)
	case syntax.OpConcat:
		parts := make([]pattern, len(re.Sub))
		for i, sub := range re.Sub {
			var err error
			if parts[i], err = patternOf(sub, nodes); err != nil {
				return pattern{}, err
			}
		}
		return joined(parts), nil
	case syntax.OpAlternate:
		parts := make([]pattern, len(re.Sub))
		for i, sub := range re.Sub {
			var err error
			if parts[i], err = patternOf(sub, nodes); err != nil {
				return pattern{}, err
			}
		}
		return oneOf(parts), nil
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		least, most := re.Min, re.Max
		switch re.Op {
		case syntax.OpStar:
			least, most = 0, mostRepeats
		case syntax.OpPlus:
			least, most = 1, mostRepeats
		case syntax.OpQuest:
			least, most = 0, 1
		}
		if most < 0 {
			most = least + mostRepeats
		}
		sub, err := patternOf(re.Sub[0], nodes)
		if err != nil {
			return pattern{}, err
		}
		if *nodes += most * (most + 1) / 2; *nodes > patternNodes {
			return pattern{}, fmt.Errorf("it repeats too often")
		}
		var counts []pattern
		for n := least; n <= most; n++ {
			parts := make([]pattern, n)
			for i := range parts {
				parts[i] = sub
			}
			counts = append(counts, joined(parts))
		}
		if len(counts) == 1 {
			return counts[0], nil
		}
		return oneOf(counts), nil
	}
	return pattern{}, fmt.Errorf("%s has no text to write", re)
}

// classOf is one character of a class: its printable ASCII, or where it has none its first characters.
func classOf(re *syntax.Regexp) (pattern, error) {
	var from []rune
	ranges := re.Rune
	if re.Op != syntax.OpCharClass {
		ranges = []rune{' ', '~'}
	}
	for i := 0; i < len(ranges); i += 2 {
		for r := max(ranges[i], ' '); r <= min(ranges[i+1], '~'); r++ {
			from = append(from, r)
		}
	}
	for i := 0; i < len(ranges) && len(from) == 0; i += 2 {
		for r := ranges[i]; r <= ranges[i+1] && len(from) < 1000; r++ {
			if unicode.IsPrint(r) {
				from = append(from, r)
			}
		}
	}
	if len(from) == 0 {
		return pattern{}, fmt.Errorf("%s matches no character that prints", re)
	}
	return pattern{
		size: uint64(len(from)), longest: 1,
		write: func(buf []byte, k uint64) []byte { return utf8.AppendRune(buf, from[k%uint64(len(from))]) },
		draw:  func(buf []byte, d *draws) []byte { return utf8.AppendRune(buf, from[d.below(uint64(len(from)))]) },
	}, nil
}

func joined(parts []pattern) pattern {
	out := pattern{size: 1}
	for _, p := range parts {
		out.size, out.longest = times(out.size, p.size), out.longest+p.longest
	}
	out.write = func(buf []byte, k uint64) []byte {
		// The last part turns the fastest, as a counter's last digit does.
		var small [8]uint64
		at := small[:0]
		for i := len(parts) - 1; i >= 0; i-- {
			at = append(at, k%parts[i].size)
			k /= parts[i].size
		}
		for i, p := range parts {
			buf = p.write(buf, at[len(parts)-1-i])
		}
		return buf
	}
	out.draw = func(buf []byte, d *draws) []byte {
		for _, p := range parts {
			buf = p.draw(buf, d)
		}
		return buf
	}
	return out
}

func oneOf(parts []pattern) pattern {
	out := pattern{}
	for _, p := range parts {
		out.size, out.longest = plus(out.size, p.size), max(out.longest, p.longest)
	}
	out.write = func(buf []byte, k uint64) []byte {
		for i, p := range parts {
			if k < p.size || i == len(parts)-1 {
				return p.write(buf, k)
			}
			k -= p.size
		}
		return buf
	}
	out.draw = func(buf []byte, d *draws) []byte {
		k := d.below(out.size)
		for i, p := range parts {
			if k < p.size || i == len(parts)-1 {
				return p.draw(buf, d)
			}
			k -= p.size
		}
		return buf
	}
	return out
}
