package across

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"
)

// functions are those a statement has beside SQLite's own, and in place of them: its sum adds floats, whose digits are
// not those of the numbers they stand for.
func functions(conn *zombiezen.Conn) error {
	scalar := func(name string, of func(v value) (zombiezen.Value, error)) error {
		return conn.CreateFunction(name, &zombiezen.FunctionImpl{NArgs: 1, Deterministic: true, Scalar: func(_ zombiezen.Context, args []zombiezen.Value) (zombiezen.Value, error) {
			return of(argument(args[0]))
		}})
	}
	aggregate := func(name string, answer func(t *tally) (zombiezen.Value, error)) error {
		return conn.CreateFunction(name, &zombiezen.FunctionImpl{NArgs: 1, Deterministic: true, MakeAggregate: func(zombiezen.Context) (zombiezen.AggregateFunction, error) {
			return &tally{answer: answer}, nil
		}})
	}
	return errors.Join(
		aggregate("sum", (*tally).sum),
		aggregate("total", (*tally).total),
		aggregate("avg", (*tally).average),
		aggregate("decimal_sum", (*tally).digits),
		scalar("uuid_str", func(v value) (zombiezen.Value, error) {
			id, ok := uuidOf(v)
			if !ok {
				return zombiezen.Value{}, nil
			}
			return zombiezen.TextValue(string(appendUUID(nil, id))), nil
		}),
		scalar("uuid_blob", func(v value) (zombiezen.Value, error) {
			id, ok := uuidOf(v)
			if !ok {
				return zombiezen.Value{}, nil
			}
			return zombiezen.BlobValue(id[:]), nil
		}),
	)
}

// uuidOf is a UUID of its text or of its 16 bytes.
func uuidOf(v value) (id [16]byte, ok bool) {
	if v.kind == blob {
		return id, copy(id[:], v.text) == len(id) && len(v.text) == len(id)
	}
	if v.kind != text {
		return id, false
	}
	return parseUUID(v.text)
}

// tally adds numbers by their digits.
type tally struct {
	answer func(t *tally) (zombiezen.Value, error)
	n      int64
	// floats and texts are how many of them were no integers.
	floats, texts int64
	// parts are sums of numbers by the power of ten they are multiples of.
	parts map[int]*big.Int
	// up and down are how many infinities there were.
	up, down int64
	// last is the part added to last, one the number to add, and written its digits.
	last      *big.Int
	lastPower int
	one       big.Int
	written   [32]byte
	// failed is the first value that is no number, which SQLite passes over where a step says it.
	failed error
}

func (t *tally) Step(_ zombiezen.Context, args []zombiezen.Value) error {
	t.add(argument(args[0]), 1)
	return t.failed
}

func (t *tally) WindowInverse(_ zombiezen.Context, args []zombiezen.Value) error {
	t.add(argument(args[0]), -1)
	return t.failed
}

func (t *tally) WindowValue(zombiezen.Context) (zombiezen.Value, error) {
	if t.failed != nil {
		return zombiezen.Value{}, t.failed
	}
	return t.answer(t)
}

func (*tally) Finalize(zombiezen.Context) {}

func (t *tally) add(v value, by int64) {
	switch v.kind {
	case null:
		return
	case integer:
		t.n += by
		t.one.SetInt64(v.n)
		t.put(0, by)
		return
	case float:
		t.n, t.floats = t.n+by, t.floats+by
		t.float(v.float(), by)
		return
	}
	t.n, t.texts = t.n+by, t.texts+by
	s := strings.Trim(string(v.text), " \t\n\v\f\r")
	if !numeral(s) {
		switch strings.ToLower(s) {
		case "infinity", "-infinity", "inf", "-inf":
			f, _ := strconv.ParseFloat(s, 64)
			t.float(f, by)
			return
		}
		// SQLite's own sum would add the 1 that 1,234.50 begins with, and nothing for $20.
		if t.failed == nil {
			t.failed = fmt.Errorf("'%s' is no number to add: leave it out with a condition, or make a number of it", shownText(v.text))
		}
		return
	}
	digits, exponent, has := cutExponent(s)
	power := 0
	if has {
		n, err := strconv.Atoi(exponent)
		if err != nil || n > 400 || n < -400 {
			f, _ := strconv.ParseFloat(s, 64)
			t.float(f, by)
			return
		}
		power = n
	}
	whole, fraction, _ := strings.Cut(strings.TrimPrefix(digits, "+"), ".")
	t.one.SetString(whole+fraction, 10)
	t.put(power-len(fraction), by)
}

func (t *tally) float(f float64, by int64) {
	switch {
	case math.IsInf(f, 1):
		t.up += by
		return
	case math.IsInf(f, -1):
		t.down += by
		return
	}
	// The digits that read back as the float, and no others: 0.1 is a tenth.
	b := strconv.AppendFloat(t.written[:0], f, 'e', -1, 64)
	mantissa, power, places := int64(0), 0, 0
	point := false
	for i, c := range b {
		if c == 'e' {
			power, _ = strconv.Atoi(string(b[i+1:]))
			break
		}
		switch {
		case c == '.':
			point = true
		case c != '-':
			mantissa = mantissa*10 + int64(c-'0')
			if point {
				places++
			}
		}
	}
	if b[0] == '-' {
		mantissa = -mantissa
	}
	t.one.SetInt64(mantissa)
	t.put(power-places, by)
}

// put adds one, by times ten to a power.
func (t *tally) put(power int, by int64) {
	if t.last == nil || t.lastPower != power {
		if t.parts == nil {
			t.parts = map[int]*big.Int{}
		}
		if t.parts[power] == nil {
			t.parts[power] = new(big.Int)
		}
		t.last, t.lastPower = t.parts[power], power
	}
	if by < 0 {
		t.last.Sub(t.last, &t.one)
		return
	}
	t.last.Add(t.last, &t.one)
}

// all is the sum: a whole number of ten to a power.
func (t *tally) all() (sum *big.Int, power int) {
	sum = new(big.Int)
	first := true
	for p, part := range t.parts {
		if part.Sign() != 0 && (first || p < power) {
			power, first = p, false
		}
	}
	for p, part := range t.parts {
		if part.Sign() != 0 {
			sum.Add(sum, new(big.Int).Mul(part, tens(p-power)))
		}
	}
	return sum, power
}

func tens(power int) *big.Int { return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(power)), nil) }

// plain writes a whole number of ten to a power in digits.
func plain(sum *big.Int, power int) string {
	s := new(big.Int).Abs(sum).String()
	switch {
	case sum.Sign() == 0:
		return "0"
	case power >= 0:
		s += strings.Repeat("0", power)
	default:
		if places := -power; len(s) <= places {
			s = strings.Repeat("0", places-len(s)+1) + s
		}
		s = s[:len(s)+power] + "." + s[len(s)+power:]
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if sum.Sign() < 0 {
		return "-" + s
	}
	return s
}

func (t *tally) infinite() (float64, bool) {
	switch {
	case t.up > 0 && t.down > 0:
		return math.NaN(), true
	case t.up > 0:
		return math.Inf(1), true
	case t.down > 0:
		return math.Inf(-1), true
	}
	return 0, false
}

var errTooLong = errors.New("the sum has more digits than a number in SQLite: decimal_sum() writes them all, as text")

func (t *tally) sum() (zombiezen.Value, error) {
	if t.n == 0 {
		return zombiezen.Value{}, nil
	}
	if f, ok := t.infinite(); ok {
		return zombiezen.FloatValue(f), nil
	}
	sum, power := t.all()
	s := plain(sum, power)
	if t.floats == 0 && t.texts == 0 {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return zombiezen.Value{}, errTooLong
		}
		return zombiezen.IntegerValue(n), nil
	}
	if t.floats == 0 {
		// The digits of a column's own text, every one of which the statement asked for.
		v, ok := numberOf([]byte(s), false)
		if !ok {
			return zombiezen.Value{}, errTooLong
		}
		return zombiezen.FloatValue(asFloat(v)), nil
	}
	f, _ := strconv.ParseFloat(s, 64)
	return zombiezen.FloatValue(f), nil
}

func asFloat(v value) float64 {
	if v.kind == integer {
		return float64(v.n)
	}
	return v.float()
}

func (t *tally) total() (zombiezen.Value, error) {
	if f, ok := t.infinite(); ok {
		return zombiezen.FloatValue(f), nil
	}
	sum, power := t.all()
	f, _ := strconv.ParseFloat(plain(sum, power), 64)
	return zombiezen.FloatValue(f), nil
}

func (t *tally) average() (zombiezen.Value, error) {
	if t.n == 0 {
		return zombiezen.Value{}, nil
	}
	if f, ok := t.infinite(); ok {
		return zombiezen.FloatValue(f), nil
	}
	sum, power := t.all()
	of := new(big.Rat).SetInt(sum)
	if power >= 0 {
		of.Mul(of, new(big.Rat).SetInt(tens(power)))
	} else {
		of.Quo(of, new(big.Rat).SetInt(tens(-power)))
	}
	f, _ := of.Quo(of, new(big.Rat).SetInt64(t.n)).Float64()
	return zombiezen.FloatValue(f), nil
}

func (t *tally) digits() (zombiezen.Value, error) {
	if t.n == 0 {
		return zombiezen.Value{}, nil
	}
	if f, ok := t.infinite(); ok {
		if math.IsNaN(f) {
			return zombiezen.TextValue("NaN"), nil
		}
		return zombiezen.TextValue(strings.TrimPrefix(strconv.FormatFloat(f, 'g', -1, 64), "+") + "inity"), nil
	}
	return zombiezen.TextValue(plain(t.all())), nil
}
