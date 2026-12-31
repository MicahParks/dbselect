package csvfile

import (
	"bytes"
	"context"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Summary is what a column holds, over every row.
type Summary struct {
	Rows int64
	// Null are the rows with no value, and Empty those with empty text. Neither is in what follows.
	Null, Empty int64
	// Distinct is how many values there are, two that are written otherwise being two.
	Distinct int64
	// Least and Greatest are the first and the last value in the order a sort puts them, nil where there is none.
	Least, Greatest *string
	// Sum is of a column of numbers, in decimals, and nil of any other. It is Rounded where a value has an exponent.
	Sum     *string
	Rounded bool
}

// longestShown is how much of a long text a Summary gives.
const longestShown = 200

// Summarize reads the whole file for each.
func (f *File) Summarize(ctx context.Context, column int) (Summary, error) {
	if err := f.Wait(ctx); err != nil {
		return Summary{}, err
	}
	columns := f.Columns()
	numeric := column < len(columns) && (columns[column].Kind == Integer || columns[column].Kind == Number)
	order := f.orderKey([]Order{{Column: column}})
	type part struct {
		null, empty int64
		// low and high are the keys of least and greatest.
		low, high, key  []byte
		least, greatest []byte
		sum             total
	}
	parts := make([]part, f.options.Workers)
	err := f.parallel(ctx, func(_ context.Context, worker, segment int, b *buffer) error {
		p := &parts[worker]
		return f.each(b, f.segments[segment], f.segments[segment+1], func(r *Row) error {
			v := r.Value(column)
			if len(v) == 0 {
				if v == nil {
					p.null++
				} else {
					p.empty++
				}
				return nil
			}
			var err error
			if p.key, err = order(p.key[:0], r); err != nil {
				return err
			}
			if p.low == nil || bytes.Compare(p.key, p.low) < 0 {
				p.low, p.least = append(p.low[:0], p.key...), append(p.least[:0], v...)
			}
			if p.high == nil || bytes.Compare(p.key, p.high) > 0 {
				p.high, p.greatest = append(p.high[:0], p.key...), append(p.greatest[:0], v...)
			}
			if numeric {
				p.sum.add(v)
			}
			return nil
		})
	})
	if err != nil {
		return Summary{}, err
	}
	out := Summary{Rows: f.index.rows}
	var low, high []byte
	var sum total
	for _, p := range parts {
		out.Null += p.null
		out.Empty += p.empty
		sum.join(&p.sum)
		if p.low != nil && (low == nil || bytes.Compare(p.low, low) < 0) {
			low, out.Least = p.low, shown(p.least)
		}
		if p.high != nil && (high == nil || bytes.Compare(p.high, high) > 0) {
			high, out.Greatest = p.high, shown(p.greatest)
		}
	}
	if out.Least == nil {
		return out, f.unchanged()
	}
	if numeric {
		var text string
		text, out.Rounded = sum.text()
		out.Sum = &text
	}
	_, values, err := f.Distinct(ctx, column, 1)
	if err != nil {
		return Summary{}, err
	}
	for _, n := range []int64{out.Null, out.Empty} {
		if n > 0 {
			values--
		}
	}
	out.Distinct = values
	return out, nil
}

func shown(v []byte) *string {
	text := string(v)
	if len(text) > longestShown {
		text = strings.ToValidUTF8(text[:longestShown], "") + "…"
	}
	return &text
}

// places is one more than the most decimals a value summed exactly has.
const places = 19

// total sums numbers as they are written: a float of 0.1 is not a tenth.
type total struct {
	// small are the sums of the values of each number of decimals, in the unit of the last, and large what small
	// could not hold.
	small [places]int64
	large [places]*big.Int
	// rounded is the sum of the others.
	rounded float64
	rounds  bool
}

func (t *total) add(v []byte) {
	n, decimals, ok := decimal(v)
	if !ok {
		f, _ := strconv.ParseFloat(string(v), 64)
		t.rounded, t.rounds = t.rounded+f, true
		return
	}
	if sum := t.small[decimals]; sum > 0 && n > math.MaxInt64-sum || sum < 0 && n < math.MinInt64-sum {
		t.spill(decimals)
	}
	t.small[decimals] += n
}

func (t *total) spill(decimals int) {
	if t.large[decimals] == nil {
		t.large[decimals] = new(big.Int)
	}
	t.large[decimals].Add(t.large[decimals], big.NewInt(t.small[decimals]))
	t.small[decimals] = 0
}

func (t *total) join(other *total) {
	for i := range t.small {
		if other.small[i] == 0 && other.large[i] == nil {
			continue
		}
		t.spill(i)
		other.spill(i)
		t.large[i].Add(t.large[i], other.large[i])
	}
	t.rounded, t.rounds = t.rounded+other.rounded, t.rounds || other.rounds
}

// text is the sum with as many decimals as the value with the most, and whether it is rounded.
func (t *total) text() (string, bool) {
	sum, decimals := new(big.Int), 0
	for i := range t.small {
		if t.small[i] == 0 && t.large[i] == nil {
			continue
		}
		t.spill(i)
		sum.Mul(sum, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(i-decimals)), nil))
		sum.Add(sum, t.large[i])
		decimals = i
	}
	out := new(big.Rat).SetFrac(sum, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil))
	if t.rounds {
		f, _ := out.Float64()
		return strconv.FormatFloat(f+t.rounded, 'g', 15, 64), true
	}
	return out.FloatString(decimals), false
}

// decimal is a number's digits as an integer and how many of them are decimals. It is not ok where they do not fit,
// or the number has an exponent.
func decimal(v []byte) (n int64, decimals int, ok bool) {
	negative := v[0] == '-'
	if negative {
		v = v[1:]
	}
	if len(v) > places {
		return 0, 0, false
	}
	point := -1
	for i, c := range v {
		switch {
		case c == '.' && point < 0:
			point = i
		case c < '0' || c > '9':
			return 0, 0, false
		case n > (math.MaxInt64-9)/10:
			return 0, 0, false
		default:
			n = n*10 + int64(c-'0')
		}
	}
	if point >= 0 {
		decimals = len(v) - point - 1
	}
	if negative {
		n = -n
	}
	return n, decimals, true
}
