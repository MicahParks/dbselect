package testdata

import (
	"math/bits"
	"strconv"
)

// Every value is made from a hash of the seed, the table, the column, and the row's number, by the whole numbers of this
// file alone: no value depends on the one before it, on how many threads make them, or on the machine.

const golden = 0x9e3779b97f4a7c15

// mix spreads a number over 64 bits. No two numbers come to one.
func mix(x uint64) uint64 {
	x = (x ^ x>>30) * 0xbf58476d1ce4e5b9
	x = (x ^ x>>27) * 0x94d049bb133111eb
	return x ^ x>>31
}

// streamOf is the stream a name has under a seed. A name is taken without its case, so a recipe gives the same rows on an
// engine that keeps names in upper case.
func streamOf(parts ...string) uint64 {
	h := uint64(0xcbf29ce484222325)
	for _, part := range parts {
		for i := range len(part) {
			c := part[i]
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			h = (h ^ uint64(c)) * 0x100000001b3
		}
		h = (h ^ 0xff) * 0x100000001b3
	}
	return mix(h)
}

// draws are the numbers one row draws from a stream.
type draws struct{ state uint64 }

func drawsOf(stream, row uint64) draws { return draws{state: mix(stream ^ mix(row+golden))} }

func (d *draws) next() uint64 {
	d.state += golden
	return mix(d.state)
}

// below is a number from 0 to n-1, each as likely as another.
func (d *draws) below(n uint64) uint64 {
	high, _ := bits.Mul64(d.next(), n)
	return high
}

// skewed is a number from 0 to n-1, the first tenth of which come up nearly half of the time.
func (d *draws) skewed(n uint64) uint64 {
	u := d.next()
	square, _ := bits.Mul64(u, u)
	cube, _ := bits.Mul64(square, u)
	high, _ := bits.Mul64(cube, n)
	return high
}

func (d *draws) pick(n uint64, skew bool) uint64 {
	if skew {
		return d.skewed(n)
	}
	return d.below(n)
}

func pickOf(d *draws, list []string) string { return list[d.below(uint64(len(list)))] }

// shuffle puts the numbers from 0 to n-1 in another order: at gives each of them for exactly one i, and nothing is
// held.
type shuffle struct {
	n, stream uint64
	half      uint
}

func shuffleOf(stream, n uint64) shuffle {
	half := uint(bits.Len64(max(n, 2)-1)+1) / 2
	return shuffle{n: n, stream: stream, half: max(half, 1)}
}

func (s shuffle) at(i uint64) uint64 {
	if s.n <= 1 {
		return 0
	}
	mask := uint64(1)<<s.half - 1
	for {
		// A Feistel network orders a power of four, and what falls outside of n goes round again.
		left, right := i>>s.half, i&mask
		for round := range uint64(4) {
			left, right = right, left^mix(right+s.stream+round*golden)&mask
		}
		if i = left<<s.half | right; i < s.n {
			return i
		}
	}
}

// counter gives each i a number of its own, mixed among those of as many digits: a longer run changes none given
// before.
type counter struct{ decades [17]shuffle }

func counterOf(stream uint64) *counter {
	c := &counter{}
	n := uint64(firstDecade)
	c.decades[0] = shuffleOf(stream, n)
	for i := 1; i < len(c.decades); i++ {
		c.decades[i] = shuffleOf(stream+uint64(i), n*9)
		n *= 10
	}
	return c
}

const firstDecade = 1000

func (c *counter) at(i uint64) uint64 {
	if i < firstDecade {
		return c.decades[0].at(i)
	}
	from := uint64(firstDecade)
	for _, d := range c.decades[1:] {
		if i < from*10 {
			return from + d.at(i-from)
		}
		from *= 10
	}
	return i
}

// digits is how many a number has.
func digits(n uint64) int { return len(strconv.AppendUint(nil, n, 10)) }
