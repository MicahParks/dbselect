package csvfile

import (
	"bytes"
	"context"
	"strconv"
	"strings"
	"time"
)

// AnyColumn is a filter's column where any of a row's values may match.
const AnyColumn = -1

// Filter keeps the rows whose value in a column matches. Exactly one of its matches is set. A row with no value
// matches a Null alone.
type Filter struct {
	// Column is the column's place, or AnyColumn, which takes Contains alone.
	Column int
	// Contains is text the value holds, in any case of its letters.
	Contains string
	// In are the values it may be, and Null says that none is one of them. A number is found by its value.
	In   []string
	Null bool
	// Min and Max bound a number, From and To a date by its day. An empty one is open.
	Min, Max string
	From, To string
	// Test is any other match.
	Test func(r *Row) bool
}

// matcher tells the rows a query keeps. It is one reader's.
type matcher struct {
	tests []func(r *Row) bool
	// needle is text every kept row has among its bytes as they are in the file, nil where nothing is.
	needle *needle
}

func (f *File) matcher(filters []Filter) *matcher {
	m := &matcher{}
	for _, filter := range filters {
		column := filter.Column
		switch {
		case filter.Test != nil:
			m.tests = append(m.tests, filter.Test)
		case filter.Contains != "":
			n := newNeedle(filter.Contains)
			// A quote in a value may be doubled in the file, and only ASCII is written alike in every encoding.
			raw := f.content == nil && n.exact && codecs[f.layout.Encoding].unit == 1 && (f.layout.Quote == 0 || !strings.ContainsRune(filter.Contains, rune(f.layout.Quote)))
			if raw && m.needle == nil {
				m.needle = n
			}
			if column == AnyColumn {
				m.tests = append(m.tests, func(r *Row) bool {
					if raw && !n.in(r.raw()) {
						return false
					}
					for i := range r.Len() {
						if n.in(r.Value(i)) {
							return true
						}
					}
					return false
				})
				continue
			}
			m.tests = append(m.tests, func(r *Row) bool { return n.in(r.Value(column)) })
		case filter.Min != "" || filter.Max != "":
			least, hasLeast := number(filter.Min)
			most, hasMost := number(filter.Max)
			m.tests = append(m.tests, func(r *Row) bool {
				v := r.Value(column)
				if v == nil {
					return false
				}
				n, ok := number(string(v))
				return ok && (!hasLeast || n.compare(least) >= 0) && (!hasMost || n.compare(most) <= 0)
			})
		case filter.From != "" || filter.To != "":
			from, after := filter.From, ""
			if to, err := time.Parse(time.DateOnly, filter.To); err == nil {
				after = to.AddDate(0, 0, 1).Format(time.DateOnly)
			}
			m.tests = append(m.tests, func(r *Row) bool {
				v := r.Value(column)
				return len(v) > 0 && string(v) >= from && (after == "" || string(v) < after)
			})
		default:
			texts, numbers := map[string]bool{}, []numeral{}
			for _, v := range filter.In {
				texts[v] = true
				if n, ok := number(v); ok {
					numbers = append(numbers, n)
				}
			}
			kind := Text
			if columns := f.Columns(); column < len(columns) {
				kind = columns[column].Kind
			}
			numeric := kind == Integer || kind == Number
			m.tests = append(m.tests, func(r *Row) bool {
				v := r.Value(column)
				switch {
				case v == nil:
					return filter.Null
				case texts[string(v)]:
					return true
				case numeric:
					if n, ok := number(string(v)); ok {
						for _, wanted := range numbers {
							if n.compare(wanted) == 0 {
								return true
							}
						}
					}
				}
				return false
			})
		}
	}
	return m
}

// none reports a run of the file no row of which can match.
func (m *matcher) none(raw []byte) bool {
	return m.needle != nil && !m.needle.in(raw)
}

func (m *matcher) match(r *Row) bool {
	for _, test := range m.tests {
		if !test(r) {
			return false
		}
	}
	return true
}

// needle is text looked for in any case of its letters.
type needle struct {
	lower []byte
	// exact is ASCII, in which one letter has two bytes to be.
	exact bool
	// at is the place of the byte looked for first, the one least likely, a and b its two cases.
	at   int
	a, b byte
}

func newNeedle(text string) *needle {
	n := &needle{lower: lower([]byte(text)), exact: ascii([]byte(text))}
	if !n.exact {
		n.lower = []byte(strings.ToLower(text))
		return n
	}
	// The commonest letters, spaces, and digits come last in the choice.
	const common = "0123456789 etaoinsrhldcum"
	rank := func(c byte) int {
		if i := strings.IndexByte(common, c); i >= 0 {
			return i - len(common)
		}
		return 0
	}
	for i, c := range n.lower {
		if rank(c) > rank(n.lower[n.at]) || i == 0 {
			n.at = i
		}
	}
	n.a, n.b = n.lower[n.at], n.lower[n.at]
	if 'a' <= n.a && n.a <= 'z' {
		n.b -= 'a' - 'A'
	}
	return n
}

func (n *needle) in(v []byte) bool {
	if len(v) == 0 {
		return false
	}
	if !n.exact {
		return bytes.Contains(bytes.ToLower(v), n.lower)
	}
	for from := n.at; from <= len(v)-(len(n.lower)-n.at); {
		i := bytes.IndexByte(v[from:], n.a)
		if n.b != n.a {
			window := v[from:]
			if i >= 0 {
				window = window[:i]
			}
			if j := bytes.IndexByte(window, n.b); j >= 0 {
				i = j
			}
		}
		if i < 0 {
			return false
		}
		start := from + i - n.at
		if start+len(n.lower) > len(v) {
			return false
		}
		if equalFold(v[start:start+len(n.lower)], n.lower) {
			return true
		}
		from += i + 1
	}
	return false
}

// equalFold compares text with ASCII in lower case.
func equalFold(v, low []byte) bool {
	for i, c := range low {
		d := v[i]
		if 'A' <= d && d <= 'Z' {
			d += 'a' - 'A'
		}
		if c != d {
			return false
		}
	}
	return true
}

// numeral is a number as SQLite holds one: a 64-bit integer, else a float.
type numeral struct {
	whole bool
	i     int64
	f     float64
}

func number(text string) (numeral, bool) {
	text = strings.TrimSpace(text)
	if i, err := strconv.ParseInt(text, 10, 64); err == nil {
		return numeral{whole: true, i: i, f: float64(i)}, true
	}
	if text == "" || text[0] != '-' && text[0] != '+' && text[0] != '.' && (text[0] < '0' || text[0] > '9') {
		return numeral{}, false
	}
	f, err := strconv.ParseFloat(text, 64)
	return numeral{f: f}, err == nil && !strings.ContainsAny(text, "xX_iInNpP")
}

func (n numeral) compare(m numeral) int {
	if n.whole && m.whole {
		switch {
		case n.i < m.i:
			return -1
		case n.i > m.i:
			return 1
		}
		return 0
	}
	switch {
	case n.f < m.f:
		return -1
	case n.f > m.f:
		return 1
	}
	return 0
}

// kept is how many rows of each segment a query keeps: enough to find any page of them by reading a segment again.
type filtered struct {
	// before is how many are kept ahead of each segment, and of the file's end.
	before []int64
}

func (q *filtered) total() int64 { return q.before[len(q.before)-1] }

func (f *File) filter(ctx context.Context, filters []Filter) (*filtered, error) {
	if err := f.Wait(ctx); err != nil {
		return nil, err
	}
	counts := make([]int64, len(f.segments))
	matchers := make([]*matcher, f.options.Workers)
	err := f.parallel(ctx, func(_ context.Context, worker, segment int, b *buffer) error {
		if matchers[worker] == nil {
			matchers[worker] = f.matcher(filters)
		}
		n, err := f.matching(b, matchers[worker], segment, nil)
		counts[segment] = n
		return err
	})
	if err != nil {
		return nil, err
	}
	out := &filtered{before: make([]int64, len(f.segments))}
	for i, n := range counts[:len(counts)-1] {
		out.before[i+1] = out.before[i] + n
	}
	return out, nil
}

// matching reads a segment's rows that match and counts them. fn may be nil.
func (f *File) matching(b *buffer, m *matcher, segment int, fn func(r *Row) error) (int64, error) {
	from, to := f.segments[segment], f.segments[segment+1]
	if err := f.read(b, from.off, to.off); err != nil || m.none(b.raw) {
		return 0, err
	}
	var n int64
	err := f.walk(b, from, to, func(r *Row) error {
		if !m.match(r) {
			return nil
		}
		n++
		if fn == nil {
			return nil
		}
		return fn(r)
	})
	return n, err
}
