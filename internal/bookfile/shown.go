package bookfile

import (
	"math"
	"slices"
	"strconv"
	"strings"
)

// builtinNumbers are the formats a workbook names by number alone that are neither dates nor times.
var builtinNumbers = map[int]string{
	1: "0", 2: "0.00", 3: "#,##0", 4: "#,##0.00", 9: "0%", 10: "0.00%", 11: "0.00E+00", 12: "# ?/?", 13: "# ??/??",
	37: "#,##0_);(#,##0)", 38: "#,##0_);(#,##0)", 39: "#,##0.00_);(#,##0.00)", 40: "#,##0.00_);(#,##0.00)",
	41: `_(* #,##0_);_(* (#,##0);_(* "-"_);_(@_)`, 42: `_($* #,##0_);_($* (#,##0);_($* "-"_);_(@_)`,
	43: `_(* #,##0.00_);_(* (#,##0.00);_(* "-"??_);_(@_)`, 44: `_($* #,##0.00_);_($* (#,##0.00);_($* "-"??_);_(@_)`,
	48: "##0.0E+0",
}

// Shown is a number as Excel shows it in a cell of a style, in English and by the American signs, whatever the width
// of the cell. It is not ok where the format changes nothing, or is one that is not known here.
func (b *Book) Shown(style int, number float64) (string, bool) {
	f := b.Styles.of(style)
	if f == nil || f.code == "" {
		return "", false
	}
	return show(f.code, number, b.Dates1904)
}

type partKind uint8

const (
	// literal is text as it stands, and digit a place for one: 0, #, or ?.
	literal partKind = iota
	digit
	dot
	separator
	percent
	exponent
	slash
	general
	// moment is a part of a date or a time, and elapsed one that counts past its unit: [h].
	moment
	elapsed
	fraction
	half
)

type formatPart struct {
	kind partKind
	text string
}

// section is one of a format's, which are for numbers above zero, below it, zero, and texts, or by a condition.
type section struct {
	parts []formatPart
	op    string
	bound float64
	// named says that its months and days are not in English.
	foreign bool
}

func (s *section) has(kind partKind) bool {
	return slices.ContainsFunc(s.parts, func(p formatPart) bool { return p.kind == kind })
}

func (s *section) holds(n float64) bool {
	switch s.op {
	case "<":
		return n < s.bound
	case "<=":
		return n <= s.bound
	case ">":
		return n > s.bound
	case ">=":
		return n >= s.bound
	case "=":
		return n == s.bound
	case "<>":
		return n != s.bound
	}
	return true
}

// sectionsOf reads a format's code. It is not ok where a part of it is not known.
func sectionsOf(code string) (out []section, ok bool) {
	now := section{}
	add := func(kind partKind, text string) { now.parts = append(now.parts, formatPart{kind, text}) }
	for i := 0; i < len(code); {
		c := code[i]
		switch {
		case c == ';':
			out = append(out, now)
			now = section{}
			i++
		case c == '"':
			end := strings.IndexByte(code[i+1:], '"')
			if end < 0 {
				return nil, false
			}
			add(literal, code[i+1:i+1+end])
			i += end + 2
		case c == '\\' || c == '_' || c == '*':
			next := runeAt(code[i+1:])
			switch {
			case next == "":
				return nil, false
			case c == '\\':
				add(literal, next)
			case c == '_', next == " ":
				// As wide as the character is, or as the cell leaves room for.
				add(literal, " ")
			}
			i += 1 + len(next)
		case c == '[':
			end := strings.IndexByte(code[i:], ']')
			if end < 0 {
				return nil, false
			}
			if !now.bracket(code[i+1:i+end], add) {
				return nil, false
			}
			i += end + 1
		case len(code)-i >= 7 && strings.EqualFold(code[i:i+7], "General"):
			add(general, "")
			i += 7
		case c == '0' || c == '#' || c == '?':
			add(digit, string(c))
			i++
		case c == '.':
			zeros := len(code[i+1:]) - len(strings.TrimLeft(code[i+1:], "0"))
			if last := len(now.parts) - 1; zeros > 0 && last >= 0 && now.seconds() {
				add(fraction, code[i+1:i+1+zeros])
				i += 1 + zeros
				break
			}
			add(dot, ".")
			i++
		case c == ',':
			add(separator, ",")
			i++
		case c == '%':
			add(percent, "%")
			i++
		case c == '/' && !now.dated():
			add(slash, "/")
			i++
		case (c == 'E' || c == 'e') && i+1 < len(code) && (code[i+1] == '+' || code[i+1] == '-'):
			add(exponent, code[i+1:i+2])
			i += 2
		case strings.IndexByte("yYmMdDhHsS", c) >= 0:
			run := i
			for run < len(code) && code[run]|0x20 == c|0x20 {
				run++
			}
			add(moment, strings.ToLower(code[i:run]))
			i = run
		case c == 'A' || c == 'a':
			rest := strings.ToUpper(code[i:])
			switch {
			case strings.HasPrefix(rest, "AM/PM"):
				add(half, "AM/PM")
				i += 5
			case strings.HasPrefix(rest, "A/P"):
				add(half, "A/P")
				i += 3
			default:
				return nil, false
			}
		case c == '@' || c|0x20 >= 'a' && c|0x20 <= 'z':
			// A text's place, or the letter of a calendar.
			if c != '@' {
				return nil, false
			}
			i++
		default:
			next := runeAt(code[i:])
			add(literal, next)
			i += len(next)
		}
	}
	return append(out, now), true
}

func runeAt(text string) string {
	for i := range text {
		if i > 0 {
			return text[:i]
		}
	}
	return text
}

func (s *section) dated() bool {
	return s.has(moment) || s.has(elapsed)
}

// seconds reports that what was read last are seconds, which a fraction may follow.
func (s *section) seconds() bool {
	p := s.parts[len(s.parts)-1]
	return (p.kind == moment || p.kind == elapsed) && p.text[0] == 's'
}

// bracket reads what is in brackets: a color, a condition, a currency and its language, or a time that counts on.
func (s *section) bracket(text string, add func(partKind, string)) bool {
	lower := strings.ToLower(text)
	switch {
	case lower == "":
		return false
	case strings.Trim(lower, "h") == "" || strings.Trim(lower, "m") == "" || strings.Trim(lower, "s") == "":
		add(elapsed, lower)
	case text[0] == '$':
		sign, language, _ := strings.Cut(text[1:], "-")
		if sign != "" {
			add(literal, sign)
		}
		if id, err := strconv.ParseUint(language, 16, 64); err == nil && id&0xFFFF != 0xF800 && id&0xFFFF != 0xF400 {
			s.foreign = id&0x3FF != 0x09 && id&0xFFFF != 0
			// The upper half asks for another calendar or other digits.
			return id>>16 == 0
		}
		return language == "" || strings.HasPrefix(strings.ToUpper(language), "F") || strings.HasPrefix(strings.ToLower(language), "en")
	case text[0] == '<' || text[0] == '>' || text[0] == '=':
		s.op = text[:len(text)-len(strings.TrimLeft(text, "<>="))]
		var err error
		s.bound, err = strconv.ParseFloat(text[len(s.op):], 64)
		return err == nil
	case slices.Contains([]string{"black", "blue", "cyan", "green", "magenta", "red", "white", "yellow"}, lower) || strings.HasPrefix(lower, "color"):
	default:
		return false
	}
	return true
}

// show is a number by a format's code.
func show(code string, n float64, dates1904 bool) (string, bool) {
	sections, ok := sectionsOf(code)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return "", false
	}
	if len(sections) > 3 {
		sections = sections[:3]
	}
	s, bare := &sections[0], false
	if slices.ContainsFunc(sections, func(s section) bool { return s.op != "" }) {
		i := slices.IndexFunc(sections, func(s section) bool { return s.op != "" && s.holds(n) })
		if i < 0 {
			i = len(sections) - 1
			if sections[i].op != "" {
				// Excel fills the cell with #.
				return "", false
			}
		}
		s = &sections[i]
		bare = strings.HasPrefix(s.op, "<") && s.op != "<>" && s.bound <= 0
	} else if n < 0 && len(sections) > 1 {
		s, bare = &sections[1], true
	} else if n == 0 && len(sections) > 2 {
		s = &sections[2]
	}
	if s.dated() || s.has(half) {
		if n < 0 || s.has(digit) || s.has(general) {
			return "", false
		}
		return s.moment(n, dates1904)
	}
	text, shown := s.number(math.Abs(n))
	if !shown {
		return "", false
	}
	if n < 0 && !bare {
		if !strings.ContainsAny(text, "123456789") {
			// Whether a number rounded to zero keeps its sign differs by the format.
			return "", false
		}
		text = "-" + strings.TrimLeft(text, " ")
	}
	return strings.TrimSpace(text), true
}

// decimal is a number of zero or more as its digits, and where its point is among them.
type decimal struct {
	digits []byte
	point  int
}

// decimalOf is a number by the 15 digits Excel counts with.
func decimalOf(n float64) decimal {
	text := strconv.FormatFloat(n, 'e', 14, 64)
	mantissa, exp, _ := strings.Cut(text, "e")
	e, _ := strconv.Atoi(exp)
	digits := []byte(strings.TrimRight(strings.Replace(mantissa, ".", "", 1), "0"))
	if len(digits) == 0 {
		return decimal{}
	}
	return decimal{digits: digits, point: e + 1}
}

// fixed is the number with so many digits past its point, the last rounded, as its whole part, empty for zero, and
// those digits.
func (d decimal) fixed(places int) (whole, rest string) {
	keep := d.point + places
	digits, at := slices.Clone(d.digits), d.point
	if keep < 0 {
		digits, at = nil, 0
	} else if keep < len(digits) {
		up := digits[keep] >= '5'
		digits = digits[:keep]
		for i := keep - 1; up && i >= 0; i-- {
			if digits[i]++; digits[i] <= '9' {
				up = false
			} else {
				digits[i] = '0'
			}
		}
		if up {
			digits = append([]byte{'1'}, digits...)
			at++
		}
	}
	at = max(at, at-len(digits))
	for at < 0 {
		digits, at = append([]byte{'0'}, digits...), at+1
	}
	for len(digits) < at+places {
		digits = append(digits, '0')
	}
	return strings.TrimLeft(string(digits[:at]), "0"), string(digits[at : at+places])
}

// mostPlaces is more digits past a point than Excel shows.
const mostPlaces = 30

// number is one of zero or more by a section for numbers.
func (s *section) number(n float64) (string, bool) {
	if s.has(general) {
		var out strings.Builder
		for _, p := range s.parts {
			switch p.kind {
			case general:
				out.WriteString(generally(n))
			case literal, percent:
				out.WriteString(p.text)
			default:
				return "", false
			}
		}
		return out.String(), true
	}
	if s.has(slash) {
		return s.fraction(n)
	}
	d := decimalOf(n)
	// The places of the digits, ahead of the point, after it, and of the exponent.
	var groups [3][]int
	at, signed, grouped := 0, "", false
	for i, p := range s.parts {
		switch p.kind {
		case digit:
			groups[at] = append(groups[at], i)
		case dot:
			if at > 0 {
				return "", false
			}
			at = 1
		case exponent:
			if at == 2 {
				return "", false
			}
			at, signed = 2, p.text
		case percent:
			d.point += 2
		}
	}
	if len(d.digits) == 0 {
		d.point = 0
	}
	if len(groups[0])+len(groups[1]) == 0 {
		// Words alone.
		return s.words(), !s.has(dot) && !s.has(exponent)
	}
	last := slices.Max(slices.Concat(groups[0], groups[1]))
	for i, p := range s.parts {
		if p.kind != separator {
			continue
		}
		switch {
		case i > last && at < 2:
			// Each comma after the digits is a thousand less.
			if len(d.digits) > 0 {
				d.point -= 3
			}
		case len(groups[0]) > 0 && i > groups[0][0] && i < groups[0][len(groups[0])-1]:
			grouped = true
		}
	}
	places := len(groups[1])
	if places > mostPlaces {
		return "", false
	}
	exp := 0
	if at == 2 {
		ahead := max(len(groups[0]), 1)
		for range 2 {
			// Rounded up to one digit more, the exponent is one step higher.
			if len(d.digits) > 0 {
				if exp = d.point - 1; ahead > 1 {
					exp = int(math.Floor(float64(exp)/float64(ahead))) * ahead
				}
				moved := decimal{digits: d.digits, point: d.point - exp}
				if whole, _ := moved.fixed(places); len(whole) <= ahead {
					d = moved
					break
				}
				d = decimal{digits: []byte{'1'}, point: d.point + 1}
			}
		}
	}
	whole, rest := d.fixed(places)
	texts := make([]string, len(s.parts))
	fill(texts, s.parts, groups[0], whole, grouped)
	cut := places
	for i := places - 1; i >= 0 && rest[i] == '0' && s.parts[groups[1][i]].text != "0"; i-- {
		cut = i
	}
	for i, place := range groups[1] {
		switch {
		case i < cut:
			texts[place] = rest[i : i+1]
		case s.parts[place].text == "?":
			texts[place] = " "
		}
	}
	if at == 2 {
		fill(texts, s.parts, groups[2], strconv.Itoa(max(exp, -exp)), false)
	}
	var out strings.Builder
	for i, p := range s.parts {
		switch p.kind {
		case separator:
		case exponent:
			out.WriteByte('E')
			if exp < 0 {
				out.WriteByte('-')
			} else if signed == "+" {
				out.WriteByte('+')
			}
		case digit:
			out.WriteString(texts[i])
		default:
			out.WriteString(p.text)
		}
	}
	return out.String(), true
}

func (s *section) words() string {
	var out strings.Builder
	for _, p := range s.parts {
		if p.kind != separator {
			out.WriteString(p.text)
		}
	}
	return out.String()
}

// fill puts a whole number's digits in their places, the last in the last. The first place takes those left over.
func fill(texts []string, parts []formatPart, places []int, digits string, grouped bool) {
	count := 0
	put := func(place int, c string) {
		if grouped && count > 0 && count%3 == 0 && c != " " {
			c += ","
		}
		count++
		texts[place] = c + texts[place]
	}
	for i := len(places) - 1; i >= 0; i-- {
		place := places[i]
		if digits == "" {
			switch parts[place].text {
			case "0":
				put(place, "0")
			case "?":
				put(place, " ")
			}
			continue
		}
		put(place, digits[len(digits)-1:])
		digits = digits[:len(digits)-1]
		for i == 0 && digits != "" {
			put(place, digits[len(digits)-1:])
			digits = digits[:len(digits)-1]
		}
	}
}

// generally is a number as Excel writes it with no format: 11 characters at most.
func generally(n float64) string {
	if n != 0 && (n >= 1e11 || n < 1e-9) {
		text := strconv.FormatFloat(n, 'E', 5, 64)
		mantissa, exp, _ := strings.Cut(text, "E")
		return strings.TrimRight(strings.TrimRight(mantissa, "0"), ".") + "E" + exp
	}
	d := decimalOf(n)
	whole, rest := d.fixed(max(0, min(9, 10-max(d.point, 1))))
	if whole == "" {
		whole = "0"
	}
	return strings.TrimRight(whole+"."+rest, "0.") + trailing(whole, rest)
}

// trailing are the zeros of a whole number that cutting those of a fraction took too.
func trailing(whole, rest string) string {
	if strings.Trim(rest, "0") != "" {
		return ""
	}
	return whole[len(strings.TrimRight(whole, "0")):]
}

// fraction is a number by a format such as # ?/?.
func (s *section) fraction(n float64) (string, bool) {
	at := slices.IndexFunc(s.parts, func(p formatPart) bool { return p.kind == slash })
	top := at
	for top > 0 && s.parts[top-1].kind == digit {
		top--
	}
	under, fixed := at+1, 0
	for under < len(s.parts) && (s.parts[under].kind == digit || s.parts[under].kind == literal && number(s.parts[under].text)) {
		if s.parts[under].kind == literal || fixed > 0 {
			c := s.parts[under].text
			if !number(c) {
				return "", false
			}
			fixed = fixed*10 + int(c[0]-'0')
		}
		under++
	}
	size := under - at - 1
	if top == at || size == 0 || size > 4 {
		return "", false
	}
	var wholes []int
	for i, p := range s.parts {
		switch {
		case p.kind == digit && i < top:
			wholes = append(wholes, i)
		case p.kind != digit && p.kind != literal && p.kind != slash, p.kind == digit && i >= under, p.kind == slash && i != at:
			return "", false
		}
	}
	whole, rest := math.Modf(n)
	if len(wholes) == 0 {
		whole, rest = 0, n
	}
	if n > 1e9 {
		return "", false
	}
	above, below := math.Round(rest*float64(fixed)), float64(fixed)
	if fixed == 0 {
		best := math.Inf(1)
		for b := 1.0; b < math.Pow10(size); b++ {
			if a := math.Round(rest * b); math.Abs(rest-a/b) < best-1e-12 {
				best, above, below = math.Abs(rest-a/b), a, b
			}
		}
		if best > 1e-9 {
			// Which of the fractions near a number Excel takes is not known for each.
			return "", false
		}
	}
	if len(wholes) > 0 && above == below {
		whole, above = whole+1, 0
	}
	texts := make([]string, len(s.parts))
	digits := ""
	if whole > 0 || above == 0 && len(wholes) > 0 {
		digits = strconv.FormatFloat(whole, 'f', 0, 64)
	}
	fill(texts, s.parts, wholes, digits, false)
	var out strings.Builder
	for i := 0; i < len(s.parts); i++ {
		switch {
		case i == top && above == 0 && len(wholes) > 0:
			i = under - 1
		case i == top:
			out.WriteString(strconv.FormatFloat(above, 'f', 0, 64) + "/" + strconv.FormatFloat(below, 'f', 0, 64))
			i = under - 1
		case s.parts[i].kind == digit:
			out.WriteString(texts[i])
		default:
			out.WriteString(s.parts[i].text)
		}
	}
	return out.String(), true
}

func number(text string) bool { return len(text) == 1 && text[0] >= '0' && text[0] <= '9' }

var (
	months   = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
	weekdays = []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
)

// moment is a number as the date or the time a section writes.
func (s *section) moment(n float64, dates1904 bool) (string, bool) {
	if dates1904 {
		n += days1904
	}
	if n >= lastDay+1 {
		return "", false
	}
	// A second is rounded where it is shown, and what is larger than what is shown is cut.
	unit, places := int64(1), 0
	for _, p := range s.parts {
		if p.kind == fraction {
			places = max(places, len(p.text))
		}
	}
	if places > 3 {
		return "", false
	}
	if s.shows("s") {
		unit = int64(math.Pow10(3 - places))
	}
	all := int64(math.Round(n * 86_400_000))
	all = (all + unit/2) / unit * unit
	days, clock := all/86_400_000, all%86_400_000
	if days > lastDay {
		return "", false
	}
	hour, minute, second := clock/3_600_000, clock/60_000%60, clock/1000%60
	year, month, day := dayOf(days)
	twelve := s.has(half)
	pad := func(n int64, width int) string {
		text := strconv.FormatInt(n, 10)
		return strings.Repeat("0", max(width-len(text), 0)) + text
	}
	var out strings.Builder
	before := byte(0)
	for i, p := range s.parts {
		width := min(len(p.text), 2)
		switch p.kind {
		case literal:
			out.WriteString(p.text)
		case dot, separator, slash:
			out.WriteString(p.text)
		case fraction:
			out.WriteString("." + pad(clock%1000, 3)[:len(p.text)])
		case half:
			name := map[bool]string{false: "AM", true: "PM"}[hour >= 12]
			out.WriteString(name[:len(p.text)/2])
		case elapsed:
			per := map[byte]int64{'h': 3_600_000, 'm': 60_000, 's': 1000}[p.text[0]]
			count := all
			if dates1904 {
				count -= days1904 * 86_400_000
			}
			out.WriteString(pad(count/per, len(p.text)))
			before = p.text[0]
		case moment:
			letter := p.text[0]
			minutes := letter == 'm' && width == len(p.text) && (before == 'h' || s.next(i) == 's')
			switch {
			case minutes:
				out.WriteString(pad(minute, width))
			case letter == 'h':
				if twelve {
					hour = (hour + 11) % 12
					out.WriteString(pad(hour+1, width))
					hour = clock / 3_600_000
				} else {
					out.WriteString(pad(hour, width))
				}
			case letter == 's':
				out.WriteString(pad(second, width))
			case len(p.text) > 2 && letter != 'y' && s.foreign:
				return "", false
			case letter == 'y' && len(p.text) < 3:
				out.WriteString(pad(year%100, 2))
			case letter == 'y':
				out.WriteString(pad(year, 4))
			case len(p.text) < 3 && letter == 'm':
				out.WriteString(pad(month, width))
			case len(p.text) < 3:
				out.WriteString(pad(day, width))
			case letter == 'm' && len(p.text) == 3:
				out.WriteString(months[month-1][:3])
			case letter == 'm' && len(p.text) == 5:
				out.WriteString(months[month-1][:1])
			case letter == 'm':
				out.WriteString(months[month-1])
			case len(p.text) == 3:
				out.WriteString(weekdays[(days+6)%7][:3])
			default:
				out.WriteString(weekdays[(days+6)%7])
			}
			before = letter
		default:
			return "", false
		}
	}
	return strings.TrimSpace(out.String()), true
}

func (s *section) shows(letter string) bool {
	return slices.ContainsFunc(s.parts, func(p formatPart) bool {
		return (p.kind == moment || p.kind == elapsed) && strings.HasPrefix(p.text, letter)
	})
}

// next is the letter of the next part of a moment after a place, zero where none is.
func (s *section) next(i int) byte {
	for _, p := range s.parts[i+1:] {
		if p.kind == moment || p.kind == elapsed {
			return p.text[0]
		}
	}
	return 0
}

// dayOf is a day by Excel's count from 1900, which has a 29 February of that year, and a day before its first.
func dayOf(days int64) (year, month, day int64) {
	switch days {
	case 0:
		return 1900, 1, 0
	case noDay:
		return 1900, 2, 29
	}
	text, _, _ := Format{Date: true}.Moment(float64(days), false)
	year, _ = strconv.ParseInt(text[:4], 10, 64)
	month, _ = strconv.ParseInt(text[5:7], 10, 64)
	day, _ = strconv.ParseInt(text[8:10], 10, 64)
	return year, month, day
}
