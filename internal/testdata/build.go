package testdata

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// made is what a generator comes to for a column.
type made struct {
	source source
	// values are its own by their numbers, and own makes the source that keeps them apart where they have none.
	values countable
	own    func(k *keeper) source
	// apart is a source that makes no value twice.
	apart bool
	// skip leaves the column out of the insert.
	skip bool
}

func (c *Column) counts(stream uint64, values countable, spread Spread) made {
	return made{values: values, source: &picked{values: values, stream: stream, skew: spread == SpreadSkewed}}
}

func (c *Column) low() int64  { low, _ := c.bounds(); return low }
func (c *Column) high() int64 { _, high := c.bounds(); return high }

func (c *Column) bounds() (int64, int64) {
	bits, places := c.typed.Bits, c.places
	if c.typed.Kind == engine.KindFloat {
		bits = 0
	}
	digits := c.typed.Digits
	if bits > 0 {
		digits = 0
	}
	low, high := bounds(bits, digits, c.typed.Scale, places, c.typed.Unsigned)
	if c.ruled.from != nil && c.Kind == KindNumber {
		low = max(low, *c.ruled.from)
	}
	if c.ruled.to != nil && c.Kind == KindNumber {
		high = min(high, *c.ruled.to)
	}
	return low, high
}

func (c *Column) number(buf []byte, n int64) []byte { return appendScaled(buf, n, c.places, false) }

func (c *Column) moment(buf []byte, n int64) []byte {
	buf = appendMoment(buf, n)
	if c.data.Type.Zoned {
		buf = append(buf, " +00:00"...)
	}
	return buf
}

// span reads a range's two ends by the reader of its unit.
func span(g Generator, read func(text string, last bool) (int64, error)) (from, to int64, p *Problem) {
	from, err := read(g.From, false)
	if err != nil {
		return 0, 0, setting("from", "From can't be read: %s.", err)
	}
	if to, err = read(g.To, true); err != nil {
		return 0, 0, setting("to", "To can't be read: %s.", err)
	}
	if from > to {
		return 0, 0, setting("from", "From is after To.")
	}
	return from, to, nil
}

func (t *Table) build(c *Column, g Generator) (made, *Problem) {
	info, ok := infoOf(g.ID)
	switch {
	case !ok:
		return made{}, problem("dbSelect has no generator %q.", g.ID)
	case !slices.Contains(info.Kinds, c.Kind):
		return made{}, problem("%s makes no value of %s.", info.Label, c.Type)
	}
	stream := streamOf(t.plan.recipe.Seed, t.Name, c.Name)
	drawn := func(draw func(buf []byte, d *draws, row uint64) []byte) *written {
		return &written{stream: stream, most: c.most, draw: draw}
	}
	switch g.ID {
	case genDefault:
		if !c.HasDefault {
			return made{}, problem("%s has no default.", c.Name)
		}
		return made{skip: true, source: constant{null: true}}, nil
	case genNull:
		if !c.Nullable {
			return made{}, problem("%s is NOT NULL.", c.Name)
		}
		return made{source: constant{null: true}}, nil
	case genFixed:
		value, err := c.read(g.Value)
		if err != nil {
			return made{}, setting("value", "%s can't hold it: %s.", c.Name, err)
		}
		return made{values: listed{string(value)}, source: constant{text: value}}, nil
	case genList:
		return c.list(stream, g)
	case genNumber, genPrice:
		places := c.places
		if c.Kind == KindText {
			places = max(len(after(g.From, ".")), len(after(g.To, ".")))
			if g.ID == genPrice {
				places = 2
			}
		}
		from, to, p := span(g, func(text string, _ bool) (int64, error) { return scaled(text, places) })
		if p != nil {
			return made{}, p
		}
		show := func(buf []byte, n int64) []byte { return appendScaled(buf, n, places, false) }
		if c.Kind == KindNumber {
			low, high := c.bounds()
			switch {
			case from < low:
				return made{}, setting("from", "%s holds no number below %s.", c.Name, c.number(nil, low))
			case to > high:
				return made{}, setting("to", "%s holds no number above %s.", c.Name, c.number(nil, high))
			}
		} else if c.most > 0 && len(show(nil, to)) > c.most {
			return made{}, setting("to", "%s holds %d characters.", c.Name, c.most)
		}
		all := ranged{from: from, step: 1, n: uint64(to-from) + 1, show: show}
		if g.ID == genPrice {
			return made{values: all, source: &priced{from: from, to: to, stream: stream, places: places, show: show}}, nil
		}
		return c.counts(stream, all, g.Spread), nil
	case genSequence:
		return c.sequence(t, g)
	case genPosition:
		if c.position == nil {
			c.position = &position{from: max(c.top, 0)/unitOf(c.places) + 1}
		}
		return made{source: c.position}, nil
	case genBoolean:
		if c.Kind == KindNumber {
			return c.counts(stream, listed{"1", "0"}, SpreadEven), nil
		}
		return c.counts(stream, listed{"true", "false"}, SpreadEven), nil
	case genDate, genMoment:
		return c.dates(t, stream, g)
	case genTime:
		if g.From == "" {
			g.From = "00:00:00"
		}
		if g.To == "" {
			g.To = "23:59:59"
		}
		from, to, p := span(g, func(text string, _ bool) (int64, error) { return readClock(text) })
		if p != nil {
			return made{}, p
		}
		return c.counts(stream, ranged{from: from, step: 1, n: uint64(to-from) + 1, show: appendClock}, g.Spread), nil
	case genLater:
		return c.later(t, stream, g)
	case genPattern:
		return c.pattern(stream, g.Pattern)
	case genWords:
		least, most := uint64(max(g.MinWords, 1)), uint64(g.MaxWords)
		switch {
		case most < least:
			return made{}, setting("min_words", "From is after To.")
		case most > mostWords:
			return made{}, setting("max_words", "A text has %d words at most.", mostWords)
		}
		text := drawn(func(buf []byte, d *draws, _ uint64) []byte {
			return sentences(buf, d, least+d.below(most-least+1), c.most)
		})
		return made{source: text, own: c.suffixed(text)}, nil
	case genColumn:
		if g.Table == "" || g.Column == "" {
			return made{}, setting("table", "Pick the table and its column.")
		}
		values := make(listed, 0, len(c.picks))
		for _, v := range c.picks {
			if value, err := c.read(string(v[0])); err == nil {
				values = append(values, string(value))
			}
		}
		if len(values) == 0 {
			return made{}, setting("column", "%s of %s holds no value that %s takes.", g.Column, g.Table, c.Name)
		}
		return c.counts(stream, listed(uniqued(values)), g.Spread), nil
	case genUUID:
		switch {
		case c.Kind == KindBytes && c.typed.Length != 0 && c.typed.Length != 16,
			c.Kind == KindText && c.most > 0 && c.most < 36:
			return made{}, problem("%s has no room for a UUID.", c.Type)
		}
		return made{apart: true, source: &written{stream: stream, draw: func(buf []byte, _ *draws, row uint64) []byte {
			start := len(buf)
			buf = appendUUID(buf, stream, row)
			if c.Kind == KindBytes {
				raw, _ := hex.DecodeString(strings.ReplaceAll(string(buf[start:]), "-", ""))
				buf = append(buf[:start], raw...)
			}
			return buf
		}}}, nil
	case genJSON:
		if c.Kind == KindText && c.most > 0 && c.most < 80 {
			return made{}, problem("%s has no room for JSON.", c.Type)
		}
		return made{source: &written{stream: stream, draw: func(buf []byte, d *draws, row uint64) []byte {
			buf = append(buf, `{"id": `...)
			buf = strconv.AppendUint(buf, row+1, 10)
			buf = append(append(append(buf, `, "name": "`...), pickOf(d, plainWords)...), `", "tags": ["`...)
			buf = append(append(append(buf, pickOf(d, plainWords)...), `", "`...), pickOf(d, plainWords)...)
			buf = append(buf, `"], "active": `...)
			return append(strconv.AppendBool(buf, d.below(3) > 0), '}')
		}}}, nil
	case genBytes:
		length := 16
		if c.typed.Length > 0 && (c.typed.Fixed || c.typed.Length < length) {
			length = c.typed.Length
		}
		return made{apart: length >= 8, source: &written{stream: stream, draw: func(buf []byte, d *draws, row uint64) []byte {
			n := mix(row + stream)
			for i := range length {
				if i > 0 && i%8 == 0 {
					n = d.next()
				}
				buf = append(buf, byte(n>>(56-8*(i%8))))
			}
			return buf
		}}}, nil
	case genOwn:
		return c.ownType(stream)
	case genEmail, genUsername:
		joint, least := ".", 8
		if g.ID == genEmail {
			least = domainLength + 8
		}
		if c.most > 0 && c.most < least {
			return made{}, problem("%s has no room for %s.", c.Type, strings.ToLower(info.Label))
		}
		one := personal{stream: stream, follows: t.followed(g), most: c.most, joint: joint, domained: g.ID == genEmail}
		return made{source: &one, own: func(k *keeper) source {
			kept := one
			kept.keeper, kept.count = k, counterOf(stream)
			return &kept
		}}, nil
	case genSlug:
		others := t.followed(g)
		if len(others) == 0 {
			break
		}
		one := personal{stream: stream, follows: others, most: c.most, joint: "-"}
		return made{source: &one, own: func(k *keeper) source {
			kept := one
			kept.keeper, kept.count = k, counterOf(stream)
			return &kept
		}}, nil
	case genFullName:
		name := &named{follows: t.followed(g), stream: stream, most: c.most}
		return made{source: name, own: c.suffixed(name)}, nil
	case genPassword:
		if c.most > 0 && c.most < 60 {
			return t.build(c, only("token"))
		}
		return made{source: drawn(func(buf []byte, d *draws, _ uint64) []byte {
			buf = append(buf, "$2b$12$"...)
			for range 53 {
				buf = append(buf, bcryptLetters[d.below(uint64(len(bcryptLetters)))])
			}
			return buf
		})}, nil
	case "token":
		length := 32
		if c.most > 0 && (c.most < length || c.most == 40 || c.most == 64) {
			length = c.most
		}
		if length < 16 {
			return c.pattern(stream, "[0-9a-f]{"+strconv.Itoa(length)+"}")
		}
		return made{apart: true, source: drawn(func(buf []byte, d *draws, row uint64) []byte {
			start := len(buf)
			for n := mix(row + stream); len(buf)-start < length; n = d.next() {
				for i := 60; i >= 0 && len(buf)-start < length; i -= 4 {
					buf = append(buf, "0123456789abcdef"[n>>i&15])
				}
			}
			return buf
		})}, nil
	case "code":
		length := 8
		if c.most > 0 {
			length = min(length, c.most)
		}
		if length < 6 {
			return c.pattern(stream, "[A-Z]{"+strconv.Itoa(length)+"}")
		}
		return c.pattern(stream, "[A-Z]{2}[0-9]{"+strconv.Itoa(length-2)+"}")
	case "latitude", "longitude":
		return c.coordinate(t, g.ID)
	case "address":
		numbers := make([]string, 999)
		for i := range numbers {
			numbers[i] = strconv.Itoa(i + 1)
		}
		return c.phrased(stream, phraseSet{parts: [][]string{numbers, streetNames, distinct(streetKinds)}, joint: " "})
	case "url":
		var roots []string
		for _, d := range domains {
			for _, path := range urlPaths {
				roots = append(roots, "https://"+d+"/"+strings.Trim(path, "/"))
			}
		}
		all := phraseSet{parts: [][]string{roots, plainWords}, joint: "/"}
		if c.most > 0 && all.longest() > c.most {
			return made{}, problem("%s has no room for a web address.", c.Type)
		}
		return c.phrased(stream, all)
	case "file_name":
		var names []string
		for i, word := range plainWords {
			names = append(names, word+"."+strings.TrimPrefix(extensions[i%len(extensions)], "."))
		}
		return c.phrased(stream, phraseSet{parts: [][]string{plainWords, names}, joint: "-"})
	}
	if place, ok := placed[g.ID]; ok {
		if m, ok := c.sited(t, g.ID, place); ok {
			return m, nil
		}
	}
	if text, ok := patterns[g.ID]; ok {
		if g.ID == "phone" && c.most > 0 && c.most < 12 {
			text = strings.ReplaceAll(text, "-", "")
		}
		return c.pattern(stream, text)
	}
	if all, ok := phraseOf(g.ID); ok {
		return c.phrased(stream, all)
	}
	return made{}, problem("dbSelect has no generator %q.", g.ID)
}

const (
	mostWords     = 1000
	bcryptLetters = "./ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
)

func after(text, mark string) string {
	_, out, _ := strings.Cut(text, mark)
	return out
}

func uniqued(values []string) []string {
	seen, out := map[string]bool{}, values[:0]
	for _, v := range values {
		if !seen[v] {
			seen[v], out = true, append(out, v)
		}
	}
	return out
}

// shortText is the fewest words a sentence has.
const shortText = 6

// sentences writes about count words, as sentences where they are enough for one, and ends where the room does.
func sentences(buf []byte, d *draws, count uint64, most int) []byte {
	start := len(buf)
	for n := uint64(0); n < count; {
		at := len(buf)
		if at > start {
			buf = append(buf, ' ')
		}
		if count < shortText {
			word := pickOf(d, plainWords)
			if n++; at == start {
				word = strings.ToUpper(word[:1]) + word[1:]
			}
			buf = append(buf, word...)
		} else {
			lists := [][]string{textSubjects, textVerbs, textObjects, textEndings}
			for i, list := range lists {
				if i == len(lists)-1 && n+3 > count {
					break
				}
				if i > 0 {
					buf = append(buf, ' ')
				}
				word := pickOf(d, list)
				if n += uint64(strings.Count(word, " ")) + 1; i == 0 {
					word = strings.ToUpper(word[:1]) + word[1:]
				}
				buf = append(buf, word...)
			}
			buf = append(buf, '.')
		}
		if most > 0 && len(buf)-start > most {
			if at > start {
				return buf[:at]
			}
			return buf
		}
	}
	return buf
}

// suffixed ends a text with a number of its own.
func (c *Column) suffixed(base source) func(k *keeper) source {
	return func(k *keeper) source {
		return &suffix{base: base, keeper: k, count: counterOf(streamOf(c.Name)), most: c.most}
	}
}

type suffix struct {
	base   source
	keeper *keeper
	count  *counter
	most   int
}

func (s *suffix) write(buf []byte, row uint64) ([]byte, bool) {
	start := len(buf)
	buf, _ = s.base.write(buf, row)
	n := s.count.at(s.keeper.index(row))
	if s.most > 0 {
		buf = cut(buf, start, max(s.most-digits(n)-1, 0))
	}
	for len(buf) > start && buf[len(buf)-1] == '.' {
		buf = buf[:len(buf)-1]
	}
	if len(buf) > start {
		buf = append(buf, ' ')
	}
	return strconv.AppendUint(buf, n, 10), true
}

func (c *Column) phrased(stream uint64, all phraseSet) (made, *Problem) {
	within, ok := all.within(c.least, c.most)
	if !ok {
		return made{}, problem("%s has no room for these values.", c.Type)
	}
	m := c.counts(stream, within, SpreadEven)
	m.own = func(k *keeper) source {
		values := numbered{phraseSet: within, most: c.most}
		order := shuffleOf(stream, within.size())
		return &picked{values: values, stream: stream, keeper: k, order: &order}
	}
	// More are made than the lists have only where a key asks for them.
	m.values = numbered{phraseSet: within, most: c.most}
	return m, nil
}

func (c *Column) pattern(stream uint64, text string) (made, *Problem) {
	if text == "" {
		return made{}, setting("pattern", "The pattern is empty.")
	}
	p, err := readPattern(text)
	if err != nil {
		return made{}, setting("pattern", "This pattern can't be read: %s.", strings.TrimPrefix(err.Error(), "error parsing regexp: "))
	}
	if c.most > 0 && p.longest > c.most {
		return made{}, setting("pattern", "It writes up to %d characters, and %s holds %d.", p.longest, c.Name, c.most)
	}
	return made{values: patterned{p}, source: &written{stream: stream, draw: func(buf []byte, d *draws, _ uint64) []byte { return p.draw(buf, d) }}}, nil
}

func (c *Column) list(stream uint64, g Generator) (made, *Problem) {
	w := &weighted{stream: stream}
	total, alike := uint64(0), true
	for _, choice := range g.Choices {
		value, err := c.read(choice.Value)
		if err != nil {
			return made{}, setting("choices", "%s can't hold %q: %s.", c.Name, choice.Value, err)
		}
		weight := uint64(max(choice.Weight, 1))
		total += weight
		alike = alike && weight == uint64(max(g.Choices[0].Weight, 1))
		w.values, w.upTo = append(w.values, string(value)), append(w.upTo, total)
	}
	if len(w.values) == 0 {
		return made{}, setting("choices", "The list is empty.")
	}
	m := c.counts(stream, listed(uniqued(slices.Clone(w.values))), g.Spread)
	if !alike {
		m.source = w
	}
	return m, nil
}

// counting is a sequence: 1, 2, 3.
type counting struct {
	from, step int64
	base       uint64
	show       func(buf []byte, n int64) []byte
}

func (s *counting) measure(row uint64) (int64, bool) { return s.from + int64(row-s.base)*s.step, true }

func (s *counting) write(buf []byte, row uint64) ([]byte, bool) {
	n, _ := s.measure(row)
	return s.show(buf, n), true
}

func unitOf(places int) int64 {
	unit := int64(1)
	for range places {
		unit *= 10
	}
	return unit
}

func (c *Column) sequence(t *Table, g Generator) (made, *Problem) {
	step := int64(1)
	if g.Step != "" {
		n, err := scaled(g.Step, 0)
		if err != nil {
			return made{}, setting("step", "Step can't be read: %s.", err)
		}
		step = n
	}
	unit := unitOf(c.places)
	from := c.top - c.top%unit + unit
	if c.Kind == KindText {
		from = int64(t.base) + 1
	}
	if g.Start != "" {
		n, err := scaled(g.Start, c.places)
		if err != nil {
			return made{}, setting("start", "Starts at can't be read: %s.", err)
		}
		from = n
	}
	s := &counting{from: from, step: step * unit, base: t.base, show: c.number}
	if t.Rows > 0 && step != 0 && t.Rows < math.MaxInt64/16/uint64(max(step, -step)*unit) {
		last := from + int64(t.Rows-1)*s.step
		low, high := c.bounds()
		if c.Kind == KindText {
			low, high = math.MinInt64, math.MaxInt64
			if c.most > 0 && c.most < 18 {
				high = mustScaled(strings.Repeat("9", c.most), 0)
			}
		}
		if last > high || last < low {
			p := problem("%s would reach %s, and it holds no number past %s.", c.Name, c.number(nil, last), c.number(nil, high))
			if from <= high && step > 0 {
				p.Most = uint64((high-from)/s.step) + 1
			}
			return made{}, p
		}
	}
	return made{source: s, apart: step != 0 && g.Start == ""}, nil
}

func (c *Column) dates(t *Table, stream uint64, g Generator) (made, *Problem) {
	if g.From == "" && g.To == "" {
		if g.LastDays == 0 {
			g.LastDays = usualDays
		}
		if g.LastDays > 365_000 {
			return made{}, setting("last_days", "It counts back more than 1,000 years.")
		}
		g.From, g.To = string(appendDay(nil, t.plan.today-int64(g.LastDays))), string(appendDay(nil, t.plan.today))
	}
	whole := g.ID == genDate
	read := readMoment
	if whole {
		read = func(text string, _ bool) (int64, error) { return readDay(text) }
	}
	from, to, p := span(g, read)
	if p != nil {
		return made{}, p
	}
	unit := int64(1)
	if whole {
		unit = day
	}
	if low, high, ok := c.calendar(); ok {
		if from*unit < low {
			return made{}, setting("from", "%s holds no date before %s.", c.Name, appendDay(nil, floorDiv(low, day)))
		}
		if to*unit > high {
			return made{}, setting("to", "%s holds no date after %s.", c.Name, appendDay(nil, floorDiv(high, day)))
		}
	}
	all := ranged{from: from, step: 1, n: uint64(to-from) + 1}
	switch {
	case whole && c.Kind == KindMoment:
		all.from, all.step, all.show = from*day, day, c.moment
	case whole:
		all.show = appendDay
	case c.Kind == KindNumber:
		all.show = func(buf []byte, n int64) []byte { return strconv.AppendInt(buf, n, 10) }
	default:
		all.show = c.moment
	}
	if c.most > 0 && c.Kind == KindText && len(all.show(nil, all.from)) > c.most {
		return made{}, problem("%s has no room for a date.", c.Type)
	}
	return c.counts(stream, all, g.Spread), nil
}

// calendar are the first and the last second a column holds.
func (c *Column) calendar() (low, high int64, ok bool) {
	low, high = math.MinInt64, math.MaxInt64
	if v, err := readMoment(c.typed.First, false); err == nil {
		low, ok = v, true
	}
	if v, err := readMoment(c.typed.Last, true); err == nil {
		high, ok = v, true
	}
	return low, high, ok
}

func (c *Column) unit() unit {
	switch c.Kind {
	case KindDate:
		return unitDay
	case KindMoment:
		return unitSecond
	}
	return unitNumber
}

func (c *Column) later(t *Table, stream uint64, g Generator) (made, *Problem) {
	others := t.followed(g)
	if len(others) == 0 {
		return made{}, setting("follows", "Pick the column it comes after.")
	}
	other := others[0]
	if (other.unit() == unitNumber) != (c.unit() == unitNumber) {
		return made{}, setting("follows", "%s is no date and %s is, or the other way round.", c.Name, other.Name)
	}
	l := &later{other: other, stream: stream, unit: c.unit(), places: c.places, nullable: c.Nullable, most: math.MaxInt64, show: c.number}
	switch _, high, ok := c.calendar(); l.unit {
	case unitDay:
		l.show, l.today = appendDay, t.plan.today
		if ok {
			l.most = floorDiv(high, day)
		}
	case unitSecond:
		l.show, l.today = c.moment, t.plan.today*day+day-1
		if ok {
			l.most = high
		}
	default:
		l.most = c.high()
	}
	return made{source: l}, nil
}

// placePrefix is what of a column's name says whose place it is: billing_city and shipping_city are two.
var placePrefix = regexp.MustCompile(`(city|town|locality|municipality|state|province|region|county|district|country|zip|post|postal|latitude|longitude|lat|lng|lon|long|time_?zone|tz|lang|language|currency|address|street|iso).*$`)

func (t *Table) placeStream(c *Column) uint64 {
	return streamOf(t.plan.recipe.Seed, t.Name, "place", strings.Trim(placePrefix.ReplaceAllString(spelled(c.Name), ""), "_"))
}

type placedSource struct {
	stream uint64
	own    uint64
	part   func(buf []byte, p *place, postal *pattern, d *draws) []byte
}

func (p *placedSource) write(buf []byte, row uint64) ([]byte, bool) {
	at, d := drawsOf(p.stream, row), drawsOf(p.own, row)
	i := at.below(uint64(len(places)))
	return p.part(buf, &places[i], &postals[i], &d), true
}

func (c *Column) sited(t *Table, id string, part func(buf []byte, p *place, postal *pattern, d *draws) []byte) (made, bool) {
	longest := 0
	for i := range places {
		d := drawsOf(0, 0)
		longest = max(longest, len(part(nil, &places[i], &postals[i], &d)))
	}
	if c.most > 0 && longest > c.most {
		return made{}, false
	}
	m := made{source: &placedSource{stream: t.placeStream(c), own: streamOf(t.plan.recipe.Seed, t.Name, c.Name), part: part}}
	if all, ok := phraseOf(id); ok {
		phrased, p := c.phrased(streamOf(t.plan.recipe.Seed, t.Name, c.Name), all)
		if p == nil {
			m.values, m.own = phrased.values, phrased.own
		}
	} else if text, ok := patterns[id]; ok {
		if p, err := readPattern(text); err == nil {
			m.values = patterned{p}
		}
	}
	return m, true
}

func (c *Column) coordinate(t *Table, id string) (made, *Problem) {
	places_ := min(c.places, 6)
	if c.Kind == KindText {
		places_ = coordinatePlaces
	}
	if c.Kind == KindNumber && c.high() < mustScaled("180", places_) {
		return made{}, problem("%s holds no %s.", c.Type, id)
	}
	stream, own := t.placeStream(c), streamOf(t.plan.recipe.Seed, t.Name, c.Name)
	return made{source: &written{stream: own, draw: func(buf []byte, d *draws, row uint64) []byte {
		at := drawsOf(stream, row)
		p := places[at.below(uint64(len(places)))]
		n := p.latitude
		if id == "longitude" {
			n = p.longitude
		}
		// Within a few kilometers of the city.
		n += int64(d.below(800)) - 400
		for range places_ - coordinatePlaces {
			n = n*10 + int64(d.below(10))
		}
		for range coordinatePlaces - places_ {
			n /= 10
		}
		buf = appendScaled(buf, n, places_, false)
		if zeros := c.places - places_; zeros > 0 && c.Kind == KindNumber {
			buf = append(buf, strings.Repeat("0", zeros)...)
		}
		return buf
	}}}, nil
}

// read is a value the customer wrote as the column is given it.
func (c *Column) read(text string) ([]byte, error) {
	switch c.Kind {
	case KindNumber:
		if c.typed.Kind == engine.KindFloat {
			if _, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err != nil {
				return nil, errors.New("it is not a number")
			}
			return []byte(strings.TrimSpace(text)), nil
		}
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true":
			text = "1"
		case "false":
			text = "0"
		}
		n, err := scaled(text, c.places)
		if errors.Is(err, errRange) {
			return []byte(strings.TrimSpace(text)), nil
		}
		if err != nil {
			return nil, err
		}
		if low, high := c.bounds(); n < low || n > high {
			return nil, fmt.Errorf("%s holds from %s to %s", c.Type, c.number(nil, low), c.number(nil, high))
		}
		if c.typed.Scale == engine.AnyScale {
			return []byte(strings.TrimSpace(text)), nil
		}
		return c.number(nil, n), nil
	case KindBoolean:
		switch strings.ToLower(strings.TrimSpace(text)) {
		case "true", "t", "yes", "1":
			return []byte("true"), nil
		case "false", "f", "no", "0":
			return []byte("false"), nil
		}
		return nil, errors.New("it is neither true nor false")
	case KindDate:
		n, err := readDay(text)
		if err != nil {
			return nil, err
		}
		return appendDay(nil, n), nil
	case KindMoment:
		n, err := readMoment(strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(text), "+00:00"), "Z"), false)
		if err != nil {
			return nil, err
		}
		return c.moment(nil, n), nil
	case KindTime:
		n, err := readClock(text)
		if err != nil {
			return nil, err
		}
		return appendClock(nil, n), nil
	case KindUUID:
		raw, err := hex.DecodeString(strings.ReplaceAll(strings.Trim(strings.TrimSpace(text), "{}"), "-", ""))
		if err != nil || len(raw) != 16 {
			return nil, errors.New("it is not a UUID")
		}
		return []byte(strings.TrimSpace(text)), nil
	case KindJSON:
		if !json.Valid([]byte(text)) {
			return nil, errors.New("it is not JSON")
		}
	case KindBytes:
		if digits, ok := strings.CutPrefix(text, `\x`); ok {
			raw, err := hex.DecodeString(digits)
			if err != nil {
				return nil, errors.New("it is not hexadecimal")
			}
			return raw, nil
		}
	case KindText:
		if c.most > 0 && len([]rune(text)) > c.most {
			return nil, fmt.Errorf("it is longer than %d characters", c.most)
		}
	}
	return []byte(text), nil
}
