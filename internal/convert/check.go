package convert

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Issue is why a column of the target does not hold a value as the source has it.
type Issue int

const (
	// IssueNone is a value the column holds.
	IssueNone Issue = iota
	IssueLong
	IssueRange
	IssueRound
	// IssueUnreadable is a value no column of the kind holds: a zero date, an infinity, text that is no number.
	IssueUnreadable
	IssueCharacter
	IssueNull
	// IssueEmpty is empty text a database keeps as NULL.
	IssueEmpty
	// IssueTwice is a key whose rows the target takes for one another, and IssueOrphan a foreign key's rows that
	// reference none.
	IssueTwice
	IssueOrphan
	// IssueNames is JSON with a name twice in one object, of which the target keeps one.
	IssueNames
	issues = int(IssueNames) + 1
)

// Choice is what becomes of a value the column does not hold.
type Choice int

const (
	ChoiceNone Choice = iota
	// ChoiceNull writes NULL, ChoiceFit what the column keeps of the value, and ChoiceSkip leaves its row out.
	ChoiceNull
	ChoiceFit
	ChoiceSkip
)

// Finding is what a column's values say of its type.
type Finding struct {
	Issue Issue
	// Column is the source's; Name is a key's, for IssueTwice and IssueOrphan.
	Column, Name string
	Rows         uint64
	// Example is the first such value, as the app shows one.
	Example string
	// Longest is the most characters a value has, for IssueLong.
	Longest int
	// Type is one of the target's that holds every value; empty where there is none to offer.
	Type string
	// Choices are what may become of the values, none where the type alone decides. Chosen is the plan's.
	Choices []Choice
	Chosen  Choice
	// Blocks is a finding that must be decided before the table is converted.
	Blocks bool
}

// Checked is a table whose values were read.
type Checked struct {
	Table *Table
	Rows  uint64
	// Read is false where no value could be refused, so none was read.
	Read     bool
	Findings []Finding
	Err      error
}

// Open are the findings still to be decided.
func (c *Checked) Open() int {
	n := 0
	for _, f := range c.Findings {
		if f.Blocks && f.Chosen == ChoiceNone {
			n++
		}
	}
	return n
}

// judge is what the target is given for a value the source has, and what of it the column does not hold.
func (c *Column) judge(p *Plan, v []byte) (out []byte, issue Issue) {
	if v == nil {
		if !c.Nullable {
			return nil, IssueNull
		}
		return nil, IssueNone
	}
	if c.from.text != nil {
		if text, _, ok := c.from.text.Kept([]byte{}, v); ok {
			v = text
		} else if c.to.Type.Kind != engine.KindText {
			return v, IssueUnreadable
		}
	}
	if c.to.Type.Region {
		if c.to.Refuse(v) != nil {
			return v, IssueUnreadable
		}
		_, rounded, ok := c.values.Kept(nil, v)
		return c.values.Written(v), unlike(rounded, ok)
	}
	if c.to.Tagged || c.holds.Kind == engine.KindOwn {
		return v, IssueNone
	}
	if len(v) == 0 && c.to.Type.EmptyNull && !c.from.column.Type.EmptyNull && (c.holds.Kind == engine.KindText || c.holds.Kind == engine.KindBytes) {
		return nil, IssueEmpty
	}
	if len(v) == 0 && c.from.column.Type.EmptyNull {
		if !c.Nullable {
			return nil, IssueNull
		}
		return nil, IssueNone
	}
	out = c.values.Written(v)
	switch c.holds.Kind {
	case engine.KindNumber, engine.KindFloat:
		if c.same {
			return out, IssueNone
		}
		return out, c.number(v)
	case engine.KindBool, engine.KindUUID:
		_, rounded, ok := c.values.Kept(nil, v)
		return out, unlike(rounded, ok)
	case engine.KindDate, engine.KindTimestamp, engine.KindInstant, engine.KindTime:
		if c.same {
			return out, IssueNone
		}
		return out, c.moment(v)
	case engine.KindBytes:
		if c.holds.Length > 0 && len(out) > c.holds.Length && !c.holds.Loose {
			return out, IssueLong
		}
	case engine.KindJSON:
		return out, c.json(v)
	case engine.KindText:
		if len(out) == 0 && c.to.Type.EmptyNull && !c.from.column.Type.EmptyNull {
			// It was blanks to a fixed length.
			return nil, IssueEmpty
		}
		return out, c.words(p, out)
	}
	return out, IssueNone
}

func unlike(rounded, ok bool) Issue {
	switch {
	case !ok:
		return IssueUnreadable
	case rounded:
		return IssueRound
	}
	return IssueNone
}

// number holds a number to its column's digits.
func (c *Column) number(v []byte) Issue {
	switch text := strings.TrimLeft(string(v), "+-"); text {
	case "NaN", "Infinity", "Inf":
		if text == "NaN" && c.holds.NaN || text != "NaN" && c.holds.Infinite {
			return IssueNone
		}
		return IssueRange
	}
	// The greatest float of 32 bits is written 3.4028235e+38, which is past it at 64.
	if _, err := strconv.ParseFloat(string(v), 32); c.holds.Kind == engine.KindFloat && c.holds.Bits == 32 && errors.Is(err, strconv.ErrRange) {
		return IssueRange
	}
	kept, rounded, ok := c.values.Kept(nil, v)
	if !ok {
		if c.from.t.Kind == engine.KindNumber && !c.from.t.Loose {
			return IssueRange
		}
		return IssueUnreadable
	}
	if c.holds.Kind == engine.KindFloat {
		return unlike(rounded, true)
	}
	if c.holds.Loose {
		return unlike(rounded, true)
	}
	if c.holds.Bits > 0 {
		low, high := bounds(c.holds)
		if datacompare.CompareNumbers(kept, low) < 0 || datacompare.CompareNumbers(kept, high) > 0 {
			return IssueRange
		}
		return unlike(rounded, true)
	}
	significant, exponent := magnitude(kept)
	switch {
	case c.holds.Digits == 0 || significant == 0:
	case c.holds.Scale == engine.AnyScale:
		// It keeps so many digits wherever its point is.
		if significant > c.holds.Digits {
			return IssueRound
		}
		if exponent > mostExponent || exponent < leastExponent {
			return IssueRange
		}
	case exponent > c.holds.Digits-c.holds.Scale:
		return IssueRange
	}
	return unlike(rounded, true)
}

// The digits before the point of the greatest and of the least number of a type whose point may be anywhere, which is
// Oracle's.
const (
	mostExponent  = 126
	leastExponent = -129
)

// bounds are an integer type's least and greatest numbers.
func bounds(t engine.ColumnType) (low, high []byte) {
	if t.Unsigned {
		return []byte("0"), strconv.AppendUint(nil, math.MaxUint64>>(64-t.Bits), 10)
	}
	most := int64(math.MaxInt64 >> (64 - t.Bits))
	return strconv.AppendInt(nil, -most-1, 10), strconv.AppendInt(nil, most, 10)
}

// digits counts a plain number's before its point and after it, a zero alone as none.
func digits(n []byte) (whole, fraction int) {
	n = bytes.TrimPrefix(n, []byte("-"))
	before, after, _ := bytes.Cut(n, []byte("."))
	return len(bytes.TrimLeft(before, "0")), len(after)
}

func (c *Column) moment(v []byte) Issue {
	kept, rounded, ok := c.values.Kept(nil, v)
	if !ok {
		if c.holds.Special != "" && c.holds.Special == c.from.t.Special && c.holds.Kind == c.from.t.Kind || c.holds.Loose && c.from.t.Loose {
			return IssueNone
		}
		return IssueUnreadable
	}
	text := string(kept)
	if c.holds.Kind == engine.KindTime {
		at := clock(text)
		if c.holds.First != "" && at < clock(c.holds.First) || c.holds.Last != "" && at > clock(c.holds.Last) {
			return IssueRange
		}
		return unlike(rounded, true)
	}
	if day := text[:min(len(text), len("2006-01-02"))]; c.holds.Skipped[0] != "" && day >= c.holds.Skipped[0] && day <= c.holds.Skipped[1] {
		return IssueUnreadable
	}
	if c.holds.First != "" && text < c.holds.First || c.holds.Last != "" && text > c.holds.Last {
		return IssueRange
	}
	return unlike(rounded, true)
}

// clock is a time's seconds, below zero for a span that is.
func clock(text string) float64 {
	sign := 1.0
	if rest, negative := strings.CutPrefix(text, "-"); negative {
		sign, text = -1, rest
	}
	seconds := 0.0
	for _, part := range strings.Split(text, ":") {
		n, _ := strconv.ParseFloat(part, 64)
		seconds = seconds*60 + n
	}
	return sign * seconds
}

func (c *Column) words(p *Plan, v []byte) Issue {
	switch {
	case !utf8.Valid(v), c.holds.NoZero && bytes.IndexByte(v, 0) >= 0:
		return IssueCharacter
	case c.holds.Narrow && p.made.Holds != nil && bytes.ContainsFunc(v, func(r rune) bool { return !p.made.Holds(r) }):
		return IssueCharacter
	case c.holds.Loose:
	case !c.holds.Fits(v):
		return IssueLong
	case c.holds.Fixed && !c.from.t.Fixed && bytes.HasSuffix(v, []byte(" ")):
		return IssueRound
	}
	return IssueNone
}

func (c *Column) json(v []byte) Issue {
	if top := bytes.TrimLeft(v, " \t\r\n"); c.limits.rooted && !bytes.HasPrefix(top, []byte("{")) && !bytes.HasPrefix(top, []byte("[")) {
		return IssueUnreadable
	}
	if c.limits.depth > 0 && nested(v) > c.limits.depth {
		return IssueRange
	}
	if c.limits.pairs && lone(v, false) {
		return IssueCharacter
	}
	if !c.holds.NoZero && !c.holds.Doubles && !c.holds.OneName && c.limits.most == 0 {
		if !json.Valid(v) {
			return IssueUnreadable
		}
		return IssueNone
	}
	decoder := json.NewDecoder(bytes.NewReader(v))
	decoder.UseNumber()
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return IssueUnreadable
		}
		if n, ok := token.(json.Number); ok {
			if issue := c.limits.number(n.String()); issue != IssueNone {
				return issue
			}
			if c.holds.Doubles && !double(n.String()) {
				return IssueRound
			}
		}
	}
	if !json.Valid(v) {
		return IssueUnreadable
	}
	if c.holds.NoZero && lone(v, true) {
		return IssueCharacter
	}
	if c.holds.OneName && engine.NameTwice(v) {
		return IssueNames
	}
	return IssueNone
}

// double reports a number a 64-bit integer or a 64-bit float holds to its last digit.
func double(n string) bool {
	if _, err := strconv.ParseInt(n, 10, 64); err == nil {
		return true
	}
	if _, err := strconv.ParseUint(n, 10, 64); err == nil {
		return true
	}
	number := engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale}
	_, rounded, ok := datacompare.ValuesOf(number, engine.DataType{Kind: engine.KindFloat, Bits: 64}).Kept(nil, []byte(n))
	return ok && !rounded
}

// lone reports JSON that escapes half of a pair of surrogates, or a zero character where zero is asked for too.
func lone(v []byte, zero bool) bool {
	high := false
	for i := 0; i < len(v); i++ {
		if v[i] != '\\' || i+1 >= len(v) {
			if high {
				return true
			}
			continue
		}
		if i++; v[i] != 'u' || i+4 >= len(v) {
			if high {
				return true
			}
			continue
		}
		n, _ := strconv.ParseUint(string(v[i+1:i+5]), 16, 32)
		i += 4
		switch low := n >= 0xDC00 && n <= 0xDFFF; {
		case n == 0 && zero, low != high:
			return true
		case low:
			high = false
		default:
			high = n >= 0xD800 && n <= 0xDBFF
		}
	}
	return high
}

// fit is what the column keeps of a value it does not hold whole.
func (c *Column) fit(p *Plan, v []byte, issue Issue) []byte {
	switch issue {
	case IssueLong:
		if c.holds.Kind == engine.KindBytes {
			return v[:c.holds.Length]
		}
		return c.holds.Cut(v)
	case IssueCharacter:
		var out []byte
		for len(v) > 0 {
			r, size := utf8.DecodeRune(v)
			switch {
			case r == 0:
			case r == utf8.RuneError && size == 1, c.holds.Narrow && p.made.Holds != nil && !p.made.Holds(r):
				out = append(out, '?')
			default:
				out = append(out, v[:size]...)
			}
			v = v[size:]
		}
		if !c.holds.Loose && !c.holds.Fits(out) {
			out = c.holds.Cut(out)
		}
		return append([]byte{}, out...)
	}
	return v
}

// errUndecided is a value the check did not find, since the source changed after it.
type errUndecided struct {
	column, value string
	issue         Issue
}

func (e *errUndecided) Error() string {
	return fmt.Sprintf("%s holds %q, which %s: the source changed since its values were checked, or they were not", e.column, e.value, words[e.issue])
}

var words = [issues]string{
	IssueLong: "is longer than the target's column holds", IssueRange: "is past what the target's column holds",
	IssueRound: "has more digits than the target's column keeps", IssueUnreadable: "is no value of the target's type",
	IssueCharacter: "has a character the target does not hold", IssueNull: "is NULL, which the target's column does not take",
	IssueEmpty: "is empty, which the target keeps as NULL", IssueNames: "has a name twice in one object, of which the target keeps one",
}

// give is the value the target is given once what was chosen for it is done, and the issue it had. keep is false for
// a row left out.
func (c *Column) give(p *Plan, v []byte) (out []byte, issue Issue, keep bool, err error) {
	out, issue = c.judge(p, v)
	if issue == IssueNone {
		return out, issue, true, nil
	}
	choice := c.Choices[issue]
	if !slices.Contains(c.choices(issue), choice) {
		choice = ChoiceNone
	}
	switch choice {
	case ChoiceNull:
		return nil, issue, true, nil
	case ChoiceFit:
		return c.fit(p, out, issue), issue, true, nil
	case ChoiceSkip:
		return nil, issue, false, nil
	}
	return nil, issue, false, &errUndecided{column: c.Source, value: c.show(v), issue: issue}
}

func (c *Column) show(v []byte) string {
	const most = 200
	switch {
	case v == nil:
		return "NULL"
	case c.from.column.Type.Kind == engine.KindBytes:
		return `\x` + hex.EncodeToString(v[:min(len(v), most/2)])
	case c.from.column.Show != nil:
		return c.from.column.Show(v)
	}
	if len(v) > most {
		v = v[:most]
	}
	return strings.ToValidUTF8(string(v), "\uFFFD")
}

// choices are what may become of a value: a key's is never changed, since another row may name it.
func (c *Column) choices(issue Issue) []Choice {
	var out []Choice
	if c.Nullable && !c.Key && issue != IssueNull || c.Nullable && issue == IssueEmpty {
		out = append(out, ChoiceNull)
	}
	if !c.Key && (issue == IssueLong || issue == IssueRound || issue == IssueCharacter && c.holds.Kind == engine.KindText) {
		out = append(out, ChoiceFit)
	}
	return append(out, ChoiceSkip)
}

// sure reports a column whose type holds every value the source's may have.
func (c *Column) sure(p *Plan) bool {
	from, to := c.from.t, c.holds
	if !c.Nullable && (c.details.GetNullable() || c.from.column.Type.EmptyNull) {
		return false
	}
	if c.to.Type.Region {
		// One that Oracle cannot read back may be in any.
		return false
	}
	if to.Kind == engine.KindText && (to.Narrow && p.made.Holds != nil || to.Unit == engine.UnitBytes || to.Bytes > 0) {
		// The two databases may have character sets of their own, and a text be longer in one.
		return false
	}
	if c.same {
		return true
	}
	if from.Loose || c.from.text != nil {
		return false
	}
	within := func() bool {
		return from.Special == "" && (to.Skipped[0] == "" || to.Skipped == from.Skipped) && (to.First == "" || from.First != "" && from.First >= to.First) && (to.Last == "" || from.Last != "" && from.Last <= to.Last)
	}
	fraction := func(n int) int {
		switch n {
		case engine.FractionDatetime:
			return 3
		case engine.FractionMinute:
			return 0
		}
		return n
	}
	switch {
	case from.Kind == engine.KindBool || from.Kind == engine.KindUUID && to.Kind == engine.KindUUID:
		return to.Bits != 1
	case from.Kind == engine.KindNumber && to.Kind == engine.KindNumber && from.Bits > 0:
		low, high := bounds(from)
		if to.Bits > 0 {
			least, most := bounds(to)
			return datacompare.CompareNumbers(low, least) >= 0 && datacompare.CompareNumbers(high, most) <= 0
		}
		return to.Digits == 0 || len(high) <= to.Digits-max(to.Scale, 0)
	case from.Kind == engine.KindNumber && to.Kind == engine.KindNumber:
		return !from.NaN && !from.Infinite && from.Digits > 0 && from.Scale >= 0 && !to.Loose && to.Bits == 0 &&
			(to.Digits == 0 || to.Scale == engine.AnyScale && to.Digits >= from.Digits || to.Scale >= from.Scale && to.Digits-to.Scale >= from.Digits-from.Scale)
	case from.Kind == engine.KindFloat && to.Kind == engine.KindFloat:
		return to.Bits >= from.Bits && (!from.NaN || to.NaN) && (!from.Infinite || to.Infinite)
	case from.Kind == engine.KindDate && (to.Kind == engine.KindDate || to.Kind == engine.KindTimestamp):
		return within()
	case from.Kind == engine.KindTimestamp && to.Kind == from.Kind, from.Kind == engine.KindInstant && to.Kind == from.Kind:
		return within() && fraction(from.Fraction) <= fraction(to.Fraction) && to.Fraction != engine.FractionDatetime
	case from.Kind == engine.KindBytes && to.Kind == engine.KindBytes:
		return !c.to.Type.EmptyNull && (to.Loose || to.Length == 0 || from.Length > 0 && from.Length <= to.Length)
	}
	return false
}

// checked is what a scan has seen of one column.
type checked struct {
	c        *Column
	findings [issues]Finding
	// whole and fraction are the most digits a number had before its point and after it, and longest the most
	// characters text had.
	whole, fraction, longest int
	// word is a value among the numbers that is none.
	word bool
}

func (s *checked) see(p *Plan, v []byte) {
	_, issue := s.c.judge(p, v)
	if issue == IssueNone && s.c.holds.Kind != engine.KindNumber {
		return
	}
	if v != nil && s.c.from.column.Type.Kind == engine.KindNumber {
		number := datacompare.ValuesOf(s.c.from.column.Type, engine.DataType{Kind: engine.KindNumber, Scale: engine.AnyScale})
		if plain, _, ok := number.Kept(nil, v); ok {
			whole, fraction := digits(plain)
			s.whole, s.fraction = max(s.whole, whole), max(s.fraction, fraction)
		} else {
			s.word = true
		}
	}
	if issue == IssueNone {
		return
	}
	f := &s.findings[issue]
	if f.Rows++; f.Rows == 1 {
		f.Example = s.c.show(v)
	}
	if issue == IssueLong {
		s.longest = max(s.longest, utf8.RuneCount(v))
	}
}

// found are the column's findings.
func (s *checked) found(p *Plan) []Finding {
	var out []Finding
	for i := range s.findings {
		f := s.findings[i]
		if f.Rows == 0 {
			continue
		}
		f.Issue, f.Column, f.Blocks = Issue(i), s.c.Source, true
		f.Choices, f.Type = s.c.choices(f.Issue), s.holding(p, f.Issue)
		if f.Issue == IssueLong {
			f.Longest = s.longest
		}
		if chosen := s.c.Choices[f.Issue]; slices.Contains(f.Choices, chosen) {
			f.Chosen = chosen
		}
		out = append(out, f)
	}
	return out
}

// lengths are those a longer column is offered with.
var lengths = []int{50, 100, 200, 255, 400, 500, 1000, 2000, 4000}

// holding is a type of the target's that holds what the scan saw.
func (s *checked) holding(p *Plan, issue Issue) string {
	var t engine.ColumnType
	switch {
	case issue == IssueNull || issue == IssueEmpty || issue == IssueCharacter && s.c.holds.Kind == engine.KindText:
		return ""
	case issue == IssueLong && s.c.holds.Kind == engine.KindText:
		t.Kind = engine.KindText
		if i := slices.IndexFunc(lengths, func(n int) bool { return n >= s.longest }); i >= 0 {
			t.Length = lengths[i]
		}
	case issue == IssueLong:
		t.Kind = engine.KindBytes
	case s.c.holds.Kind == engine.KindNumber && issue != IssueUnreadable && !s.word && s.c.from.column.Type.Kind == engine.KindNumber && s.whole+s.fraction > 0:
		t = engine.ColumnType{Kind: engine.KindNumber, Digits: s.whole + s.fraction, Scale: s.fraction}
		if s.fraction == 0 && s.whole <= 18 {
			t = engine.ColumnType{Kind: engine.KindNumber, Bits: 64}
		}
	case s.c.holds.Kind == engine.KindTimestamp && issue == IssueRange, s.c.holds.Kind == engine.KindInstant && issue == IssueRange:
		t = engine.ColumnType{Kind: engine.KindTimestamp, Fraction: 6}
	default:
		t.Kind = engine.KindText
	}
	name := p.made.Type(t, s.c.Key)
	holds, _, ok := p.Target.DB.ColumnType(name)
	if !ok {
		return ""
	}
	if t.Kind == engine.KindNumber && holds.Bits == 0 && !holds.Loose && holds.Digits > 0 && holds.Scale >= 0 && (holds.Scale < s.fraction || holds.Digits-holds.Scale < s.whole) || t.Kind == engine.KindNumber && holds.Loose {
		// No number of the target's holds them all.
		name = p.made.Type(engine.ColumnType{Kind: engine.KindText}, s.c.Key)
	}
	if name == s.c.Type {
		return ""
	}
	return name
}

// selects is the statement that reads columns of the source's table, and what it reads them as.
func (p *Plan) selects(t *Table, columns []*Column) (engine.DataStatement, []engine.DataColumn) {
	d := p.Source.DB.DataDialect()
	from := d.Quote(p.Source.Schema, t.Source)
	if t.data.Only {
		from = "ONLY " + from
	}
	read, names := make([]engine.DataColumn, len(columns)), make([]string, len(columns))
	for i, c := range columns {
		read[i] = c.from.column
		names[i] = d.Quote(c.Source)
		if read[i].Read != nil {
			names[i] = read[i].Read(names[i])
		}
	}
	rows := &engine.DataRows{Table: t.Source, Where: strings.TrimSpace(t.Where)}
	for _, c := range columns {
		rows.Columns = append(rows.Columns, c.Source)
	}
	return engine.DataStatement{SQL: "SELECT " + strings.Join(names, ", ") + " FROM " + from + t.where(), Rows: rows}, read
}

func (t *Table) where() string {
	if strings.TrimSpace(t.Where) == "" {
		return ""
	}
	// On a line of its own, so a comment that ends it does not take what follows.
	return " WHERE (" + t.Where + "\n)"
}

// Check reads the values of the tables at places, and says which the target's columns do not hold. It writes
// nothing. progress is told how many rows of a table have been read.
func (p *Plan) Check(ctx context.Context, places []int, progress func(table int, rows uint64), done func(table int, c *Checked) error) error {
	var reader engine.DataReader
	defer func() {
		if reader != nil {
			reader.Close()
		}
	}()
	for _, place := range places {
		t := p.Tables[place]
		out := &Checked{Table: t}
		if len(t.Problems) == 0 {
			if reader == nil {
				var err error
				if reader, err = p.Source.DB.DataReader(ctx, false); err != nil {
					return fmt.Errorf("failed to read the source: %w", err)
				}
			}
			if out.Err = p.check(ctx, reader, t, out, func(rows uint64) { progress(place, rows) }); out.Err != nil {
				// A statement refused may end the transaction it ran in.
				reader.Close()
				reader = nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		if err := done(place, out); err != nil {
			return err
		}
	}
	return nil
}

// told is how many rows a scan reads between two words of its progress.
const told = 1000

func (p *Plan) check(ctx context.Context, reader engine.DataReader, t *Table, out *Checked, progress func(rows uint64)) error {
	var scans []*checked
	var columns []*Column
	for _, c := range t.copied() {
		if !c.sure(p) {
			scans, columns = append(scans, &checked{c: c}), append(columns, c)
		}
	}
	if len(columns) > 0 {
		out.Read = true
		st, read := p.selects(t, columns)
		err := reader.ReadData(ctx, st, read, func(values [][]byte) error {
			for i, v := range values {
				scans[i].see(p, v)
			}
			if out.Rows++; out.Rows%told == 0 {
				progress(out.Rows)
			}
			return nil
		})
		if err != nil {
			return err
		}
		progress(out.Rows)
	}
	for _, s := range scans {
		out.Findings = append(out.Findings, s.found(p)...)
	}
	if _, only := reader.(engine.RowsOnly); only {
		// What keys and references SQL alone would count is told by the target, as it makes them.
		return nil
	}
	if err := p.twice(ctx, reader, t, out); err != nil {
		return err
	}
	return p.orphans(ctx, reader, t, out)
}

func count(ctx context.Context, reader engine.DataReader, sql string) (uint64, error) {
	var n uint64
	err := reader.ReadData(ctx, engine.DataStatement{SQL: sql}, []engine.DataColumn{{}}, func(values [][]byte) error {
		var err error
		n, err = strconv.ParseUint(string(values[0]), 10, 64)
		return err
	})
	return n, err
}

// twice finds keys whose rows the target would take for one another: SQL Server passes over the spaces that end text.
func (p *Plan) twice(ctx context.Context, reader engine.DataReader, t *Table, out *Checked) error {
	if !p.made.OneNull || p.oneEngine() {
		return nil
	}
	d := p.Source.DB.DataDialect()
	for n, key := range t.keys(p) {
		spaced := false
		var parts, known []string
		for _, name := range key {
			c := t.column(name)
			if c == nil || c.Why != "" {
				parts = nil
				break
			}
			part := d.Quote(name)
			known = append(known, part+" IS NOT NULL")
			if c.from.column.Type.Kind == engine.KindText && c.holds.Kind == engine.KindText {
				part, spaced = d.Func("RTRIM")+"("+part+")", true
			}
			if c.from.column.Order != nil {
				part = c.from.column.Order(part)
			}
			parts = append(parts, part)
		}
		if !spaced || len(parts) == 0 {
			continue
		}
		where := " WHERE " + strings.Join(known, " AND ")
		if own := t.where(); own != "" {
			where = own + " AND " + strings.Join(known, " AND ")
		}
		rows, err := count(ctx, reader, "SELECT "+d.Func("COUNT")+"(*) FROM (SELECT "+d.Func("COUNT")+"(*) AS n FROM "+d.Quote(p.Source.Schema, t.Source)+where+
			" GROUP BY "+strings.Join(parts, ", ")+" HAVING "+d.Func("COUNT")+"(*) "+d.Op("", ">")+" 1) d")
		if err != nil {
			return fmt.Errorf("failed to look for keys alike: %w", err)
		}
		if rows > 0 {
			out.Findings = append(out.Findings, Finding{Issue: IssueTwice, Column: key[0], Name: strings.Join(key, ", "), Rows: rows, Blocks: n == 0 && len(t.Key) > 0})
		}
	}
	return nil
}

// chosen is the source's table, or those columns of the rows its condition chooses, which may name the table.
func (p *Plan) chosen(t *Table, columns []string) string {
	name, where := p.Source.DB.DataDialect().Quote(p.Source.Schema, t.Source), t.where()
	if where == "" {
		return name
	}
	return "(SELECT " + strings.Join(columns, ", ") + " FROM " + name + where + ")"
}

// orphans finds a foreign key's rows that reference none by the target's rules: SQLite may never have checked them,
// and a source that takes no notice of case takes one text for another.
func (p *Plan) orphans(ctx context.Context, reader engine.DataReader, t *Table, out *Checked) error {
	d := p.Source.DB.DataDialect()
	for _, fk := range t.data.ForeignKeys {
		to := p.table(fk.RefSchema, fk.RefTable)
		if to == nil || len(fk.Columns) != len(fk.RefColumns) {
			continue
		}
		asks := false
		var known, joined, own, theirs []string
		for i, name := range fk.Columns {
			c, ref := t.column(name), to.column(fk.RefColumns[i])
			if c == nil || ref == nil || c.Why != "" || ref.Why != "" {
				asks = false
				break
			}
			own, theirs = append(own, d.Quote(name)), append(theirs, d.Quote(ref.Source))
			a, b := "c."+own[i], "p."+theirs[i]
			known = append(known, a+" IS NOT NULL")
			asks = asks || c.from.t.Loose || c.folded
			if c.folded && c.from.column.Order != nil {
				a, b = c.from.column.Order(a), c.from.column.Order(b)
			}
			joined = append(joined, b+" "+d.Op(c.from.column.By.Schema, "=")+" "+a)
		}
		if !asks {
			continue
		}
		rows, err := count(ctx, reader, "SELECT "+d.Func("COUNT")+"(*) FROM "+p.chosen(t, own)+" c WHERE "+strings.Join(known, " AND ")+
			" AND NOT EXISTS (SELECT 1 FROM "+p.chosen(to, theirs)+" p WHERE "+strings.Join(joined, " AND ")+")")
		if err != nil {
			return fmt.Errorf("failed to look for rows that reference none: %w", err)
		}
		if rows > 0 {
			out.Findings = append(out.Findings, Finding{Issue: IssueOrphan, Column: fk.Columns[0], Name: fk.Name, Rows: rows})
		}
	}
	return nil
}
