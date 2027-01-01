package bakfile

import (
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"sync"
)

// appendRoundTrip writes a number as the server's .NET Framework does in a shape's text: in 15 digits where it reads them
// back as the same number, and else in 17. It does not read them back exactly, so for some numbers it writes two digits
// more than it has to. The C runtime under it finds them exactly, and rounds half up, from SQL Server 2025. Before, it did
// not, and a number that ends in 5 after the last digit, as most that were 32 bits do, comes out one lower there.
func appendRoundTrip(out []byte, v float64, exact bool) []byte {
	if v == 0 {
		return append(out, '0')
	}
	if v < 0 {
		out, v = append(out, '-'), -v
	}
	find := runtimeDigits
	if exact {
		find = exactDigits
	}
	most := 15
	digits, point := find(v, most)
	if frameworkParse(digits, point) != v {
		most = 17
		digits, point = find(v, most)
	}
	for len(digits) > 1 && digits[len(digits)-1] == '0' {
		digits = digits[:len(digits)-1]
	}
	switch {
	case point > most || point < -3:
		out = append(out, digits[0])
		if len(digits) > 1 {
			out = append(append(out, '.'), digits[1:]...)
		}
		sign, exponent := byte('+'), point-1
		if exponent < 0 {
			sign, exponent = '-', -exponent
		}
		out = append(out, 'E', sign)
		if exponent < 10 {
			out = append(out, '0')
		}
		return strconv.AppendInt(out, int64(exponent), 10)
	case point <= 0:
		out = append(out, "0."...)
		for range -point {
			out = append(out, '0')
		}
		return append(out, digits...)
	case point >= len(digits):
		out = append(out, digits...)
		for range point - len(digits) {
			out = append(out, '0')
		}
		return out
	default:
		out = append(append(out, digits[:point]...), '.')
		return append(out, digits[point:]...)
	}
}

// rounded is the digits of a number to n of them, half up, and where its point is from their start.
func rounded(all []byte, n, point int) ([]byte, int) {
	digits := all[:n]
	if all[n] < '5' {
		return digits, point
	}
	for i := n - 1; i >= 0; i-- {
		if digits[i] != '9' {
			digits[i]++
			return digits, point
		}
		digits[i] = '0'
	}
	digits[0] = '1'
	return digits, point + 1
}

// exactDigits are the first n digits of a number above zero, and where the point is from their start.
func exactDigits(v float64, n int) (digits []byte, point int) {
	// One digit more than is asked for is rounded itself, so a 5 there may be less than one.
	digits, exponent := splitExponent(strconv.AppendFloat(nil, v, 'e', n, 64))
	if digits[n] == '5' {
		digits, exponent = splitExponent(strconv.AppendFloat(nil, v, 'e', 2*n, 64))
	}
	return rounded(digits, n, exponent+1)
}

// splitExponent takes 1.25e-07 apart into its digits, 125, and its exponent.
func splitExponent(text []byte) (digits []byte, exponent int) {
	for i, c := range text {
		if c == 'e' {
			exponent, _ = strconv.Atoi(string(text[i+1:]))
			return digits, exponent
		}
		if c != '.' {
			digits = append(digits, c)
		}
	}
	return digits, 0
}

// extended is a number as 80 bits, the highest of them set, and the exponent of two that makes them less than one.
type extended struct {
	high     uint64
	low      uint16
	exponent int
}

// times multiplies as the C runtime under the framework does: of the two numbers' words of 16 bits it leaves out the
// products that are too low to count alone, and rounds to 80 bits.
func (x extended) times(y extended) extended {
	words := func(v extended) [5]uint64 {
		return [5]uint64{uint64(v.low), v.high & 0xFFFF, v.high >> 16 & 0xFFFF, v.high >> 32 & 0xFFFF, v.high >> 48}
	}
	a, b := words(x), words(y)
	// The sum is 96 bits: 64 and under them 32.
	var high, low uint64
	for i := range a {
		for j := range b {
			if at := i + j - 4; at >= 0 {
				product := a[i] * b[j]
				// at is which word of the six the product begins at.
				if at < 2 {
					low += product << (16 * at)
				} else {
					high += product << (16 * (at - 2))
				}
			}
		}
	}
	high += low >> 32
	low &= math.MaxUint32
	exponent := x.exponent + y.exponent
	for high>>63 == 0 {
		high = high<<1 | low>>31
		low = low << 1 & math.MaxUint32
		exponent--
	}
	if low&0xFFFF > 0x8000 || low&0x1FFFF == 0x18000 {
		low += 0x10000
		if low>>32 != 0 {
			low &= math.MaxUint32
			if high++; high == 0 {
				high = 1 << 63
				exponent++
			}
		}
	}
	return extended{high, uint16(low >> 16), exponent}
}

// runtimePowers are 10 to the 1 to 7, to the 8 to 56 by 8, and to the 64 to 448 by 64, and the same below zero.
var runtimePowers = sync.OnceValue(func() (out struct{ above, below [3][8]extended }) {
	of := func(exponent int) extended {
		f := new(big.Float).SetPrec(4000).SetInt(new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(max(exponent, -exponent))), nil))
		if exponent < 0 {
			f.Quo(new(big.Float).SetPrec(4000).SetInt64(1), f)
		}
		m := new(big.Float)
		e := f.MantExp(m)
		m.SetMantExp(m, 80)
		whole, _ := m.Add(m, big.NewFloat(0.5)).Int(nil)
		return extended{new(big.Int).Rsh(whole, 16).Uint64(), uint16(whole.Uint64()), e}
	}
	for i, each := range []int{1, 8, 64} {
		for n := 1; n < 8; n++ {
			out.above[i][n], out.below[i][n] = of(n*each), of(-n*each)
		}
	}
	return out
})

// runtimeTenth is a tenth, cut short at 80 bits.
var runtimeTenth = extended{0xCCCCCCCCCCCCCCCC, 0xCCCC, -3}

// runtimeDigits are the first n digits of a number above zero, and where the point is from their start, as the C runtime
// under the framework found them: 17, and fewer from those.
func runtimeDigits(v float64, n int) (digits []byte, point int) {
	fraction, exponent := math.Frexp(v)
	x := extended{uint64(fraction*(1<<53)) << 11, 0, exponent}
	// An estimate of the point that is right or one too low.
	point = (0x4D10*(exponent+0x3FFE) + 0x4D*((exponent+0x3FFE)>>8) + 0x9A*int(x.high>>56) - 0x134312F4) >> 16
	runtime := runtimePowers()
	powers, by := runtime.below, point
	if by < 0 {
		powers, by = runtime.above, -by
	}
	for i := 0; by > 0; i, by = i+1, by>>3 {
		if by&7 != 0 {
			x = x.times(powers[i][by&7])
		}
	}
	if x.exponent > 0 {
		point++
		x = x.times(runtimeTenth)
	}
	// What is under one, in 88 bits: 64, and 24 in the lower word.
	high, low := x.high, uint64(x.low)<<8
	for range -x.exponent {
		low = low>>1 | high&1<<23
		high >>= 1
	}
	next := func() byte {
		low *= 10
		over, rest := bits.Mul64(high, 10)
		rest, carry := bits.Add64(rest, low>>24, 0)
		high, low = rest, low&(1<<24-1)
		return byte(over+carry) + '0'
	}
	digits = make([]byte, 18)
	for i := range digits {
		digits[i] = next()
	}
	digits, point = rounded(digits, 17, point)
	if n < len(digits) {
		digits, point = rounded(digits, n, point)
	}
	return digits, point
}

// power is a power of ten as 64 bits, the highest of them set, and the exponent of two that makes them less than one.
type power struct {
	bits     uint64
	exponent int
}

// frameworkPowers are 10 to the 1 to 15, and to the 16 to 336 by 16, and the same below zero. Each is the one before it
// multiplied in 64 bits and rounded, as the framework's own were made, so they are off by as much as those.
var frameworkPowers = sync.OnceValue(func() (out struct{ small, large, smallBelow, largeBelow []power }) {
	of := func(first power, n int) []power {
		powers := []power{first}
		for len(powers) < n {
			last := powers[len(powers)-1]
			high, low := bits.Mul64(last.bits, first.bits)
			exponent := last.exponent + first.exponent
			high += low >> 63
			if high>>63 == 0 {
				high <<= 1
				exponent--
			}
			powers = append(powers, power{high, exponent})
		}
		return powers
	}
	out.small, out.smallBelow = of(power{0xA000000000000000, 4}, 15), of(power{0xCCCCCCCCCCCCCCCD, -3}, 15)
	out.large, out.largeBelow = of(power{0x8E1BC9BF04000000, 54}, 21), of(power{0xE69594BEC44DE160, -53}, 21)
	return out
})

// frameworkParse reads digits with the point that far from their start as the framework does, in 64 bits and not exactly.
func frameworkParse(digits []byte, point int) float64 {
	var v uint64
	for _, c := range digits {
		v = 10*v + uint64(c-'0')
	}
	scale := point - len(digits)
	e := 64 - bits.LeadingZeros64(v)
	v <<= 64 - e
	times := func(p power) {
		e += p.exponent
		high := (v>>32)*(p.bits>>32) + (v>>32)*(p.bits&math.MaxUint32)>>32 + (v&math.MaxUint32)*(p.bits>>32)>>32
		if high>>63 == 0 {
			high <<= 1
			e--
		}
		v = high
	}
	powers := frameworkPowers()
	small, large := powers.small, powers.large
	if scale < 0 {
		scale, small, large = -scale, powers.smallBelow, powers.largeBelow
	}
	if scale >= 22*16 {
		return 0
	}
	if i := scale & 15; i > 0 {
		times(small[i-1])
	}
	if i := scale >> 4; i > 0 {
		times(large[i-1])
	}
	if v>>10&1 != 0 {
		rounded := v + 1<<10 - 1 + v>>11&1
		if rounded < v {
			rounded = rounded>>1 | 1<<63
			e++
		}
		v = rounded
	}
	out := uint64(0)
	switch e += 0x3FE; {
	case e <= -52:
		if e == -52 && v >= 0x8000000000000058 {
			out = 1
		}
	case e <= 0:
		out = v >> (-e + 12)
	case e >= 0x7FF:
		return math.Inf(1)
	default:
		out = uint64(e)<<52 + v>>11&(1<<52-1)
	}
	return math.Float64frombits(out)
}
