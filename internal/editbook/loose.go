package editbook

import (
	"math"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

// looseDigits are few enough of a number's that what Excel cuts from it changes none of them.
const looseDigits = 12

// Loose is a value so that the cell Excel makes of it is the same: a cell that Judge keeps has its exported value's.
func Loose(kind engine.DataKind, v *Value) string {
	switch {
	case v.null():
		return ""
	case v.Long == nil:
		return looseText(kind, string(v.Text))
	case v.Long.stands != "":
		return looseText(engine.KindText, v.Long.stands)
	}
	return "s" + string(v.Long.loose)
}

// LooseCell is Loose of what a cell holds, empty for none.
func LooseCell(kind engine.DataKind, c *bookfile.Cell) string {
	if c == nil {
		return ""
	}
	switch c.Kind {
	case bookfile.Number, bookfile.Padded, bookfile.Date, bookfile.Moment, bookfile.Time:
		switch kind {
		case engine.KindDate, engine.KindTimestamp, engine.KindTime:
			return looseMoment(c.Value)
		case engine.KindNumber, engine.KindFloat:
			return looseNumber(c.Value)
		}
		if c.Kind == bookfile.Number || c.Kind == bookfile.Padded {
			return looseNumber(c.Value)
		}
	}
	return looseText(kind, string(c.Text))
}

// Step is how far an edited cell moved a number, a date, or a time.
func Step(kind engine.DataKind, v *Value, c *bookfile.Cell) (by float64, ok bool) {
	if c == nil || len(v.Text) == 0 {
		return 0, false
	}
	from, to := formOf(kind, string(v.Text)), c.Value
	switch c.Kind {
	case bookfile.Text:
		typed := formOf(kind, string(c.Text))
		if typed.kind == bookfile.Text {
			return 0, false
		}
		to = typed.number
	case bookfile.Number, bookfile.Padded, bookfile.Date, bookfile.Moment, bookfile.Time:
	default:
		return 0, false
	}
	return to - from.number, from.kind != bookfile.Text && from.kind != bookfile.Bool
}

func looseText(kind engine.DataKind, text string) string {
	if text = written(text); text == "" {
		return ""
	}
	f := formOf(kind, text)
	switch f.kind {
	case bookfile.Number:
		return looseNumber(f.number)
	case bookfile.Date, bookfile.Moment, bookfile.Time:
		return looseMoment(f.number)
	}
	text = f.text
	if n, err := strconv.ParseFloat(text, 64); err == nil && decimal(text) && !math.IsInf(n, 0) {
		return looseNumber(n)
	}
	if n, _, _, ok := bookfile.Serial(text); ok {
		return looseMoment(n)
	}
	if strings.EqualFold(text, "true") || strings.EqualFold(text, "false") {
		return "b" + strings.ToLower(text)
	}
	whole := bookfile.Unbroken([]byte(text))
	if len(whole) > 1000 {
		return "s" + string(SumOf(whole))
	}
	return "t" + string(whole)
}

func looseNumber(n float64) string {
	return "n" + strconv.FormatFloat(n+0, 'e', looseDigits-1, 64)
}

func looseMoment(n float64) string {
	return "d" + strconv.FormatFloat(math.Round(n*86_400_000), 'f', 0, 64)
}
