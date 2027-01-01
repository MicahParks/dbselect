package editbook

import (
	"bytes"
	"math"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/xlsxfile"
)

// Judged is what a cell is beside the value it was exported as.
type Judged struct {
	// Text is the value the cell has now, nil for NULL.
	Text []byte
	// Kept is a cell no one edited, and ByExcel one of those that Excel changed by itself.
	Kept, ByExcel bool
	// Why says why the cell's value is not to be written; empty where it is.
	Why string
}

// halfMillisecond is one of a day's, as Excel counts: what it keeps of a time.
const halfMillisecond = 0.5 / 86_400_000

// Holds is what the column a cell is written to keeps: values of a kind, a number with Scale digits after its point, any
// where that is below zero. Zeros is a column of codes that begin with a zero.
type Holds struct {
	Kind  engine.DataKind
	Scale int
	Zeros bool
}

// Judge tells an edit from what Excel does by itself. old is what the cell was exported as, nil for a row or a column
// that was not, and c what the cell is, nil where it is empty.
func Judge(book *xlsxfile.Book, of Holds, old *Value, c *xlsxfile.Cell) Judged {
	kind := of.Kind
	if old != nil {
		if by, kept := keeps(kind, old, c); kept {
			return Judged{Text: old.Text, Kept: true, ByExcel: by}
		}
		if old.Long != nil && old.Long.stands != "" {
			return Judged{Why: "the value was too long for a cell, so only its beginning was exported: change it in dbSelect"}
		}
	}
	if c == nil {
		return Judged{}
	}
	number := c.Kind == xlsxfile.Number || c.Kind == xlsxfile.Padded
	date := c.Kind == xlsxfile.Date || c.Kind == xlsxfile.Moment || c.Kind == xlsxfile.Time
	out := Judged{Text: c.Text}
	dated := kind == engine.KindDate || kind == engine.KindTimestamp || kind == engine.KindTime
	switch {
	case c.Kind == xlsxfile.Error:
		out.Why = "the cell holds Excel's error " + string(c.Text)
	case c.Kind == xlsxfile.Uncalculated:
		out.Why = "its formula has no stored result: open the file in Excel, save it, and compare again"
	case c.Early:
		out.Why = "Excel counts a 29 February 1900 that never was, so a date before March 1900 is entered as text, such as 1899-12-31"
	case kind == engine.KindInstant && (number || date || !zoned(c.Text)):
		out.Why = "it does not say its time zone: enter it as text that ends with one, such as 2026-01-31 09:30:00+00:00"
	case dated && number:
		as := map[engine.DataKind]xlsxfile.Kind{engine.KindDate: xlsxfile.Date, engine.KindTimestamp: xlsxfile.Moment, engine.KindTime: xlsxfile.Time}[kind]
		text, ok := book.Show(c.Value, as)
		if !ok {
			out.Why = "its number is no date"
		}
		out.Text = []byte(text)
	case date && !dated:
		out.Why = "Excel holds it as a date, which it also makes of a text such as 1-2 by itself: format the cell as text and enter it again"
	case number && kind != engine.KindFloat && kind != engine.KindBool && (xlsxfile.Rounded(c.Value) || !c.Formula && xlsxfile.Lost(c.Value, of.Scale)):
		out.Why = "Excel keeps 15 digits of a number, so its last ones may be lost: format the cell as text and enter it again"
	case number && of.Zeros:
		out.Why = "values of this column begin with 0, which Excel drops from a number: format the cell as text and enter it again"
	case c.Kind == xlsxfile.Text && old != nil && bytes.ContainsAny(c.Text, "\r\n"):
		switch old.breaks() {
		case pairs:
			out.Text = bytes.ReplaceAll(xlsxfile.Unbroken(c.Text), []byte("\n"), []byte("\r\n"))
		case returns:
			out.Text = bytes.ReplaceAll(xlsxfile.Unbroken(c.Text), []byte("\n"), []byte("\r"))
		case mixed:
			if bytes.IndexByte(c.Text, '\r') < 0 {
				out.Why = "its line breaks were of more than one kind, which a cell does not keep: change it in dbSelect"
			}
		}
	}
	return out
}

// zoned is a text that says its time zone, or names no moment at all: PostgreSQL's infinity.
func zoned(v []byte) bool {
	text := string(bytes.TrimSpace(v))
	_, ok := zoneOf(text)
	return ok || text == "" || strings.EqualFold(strings.TrimLeft(text, "+-"), "infinity")
}

// keeps reports a cell that no one edited, and one that Excel alone changed.
func keeps(kind engine.DataKind, old *Value, c *xlsxfile.Cell) (byExcel, kept bool) {
	switch {
	case c == nil:
		// A cell cannot tell empty text from none at all.
		return false, old.Long == nil && len(old.Text) == 0
	case old.null():
		return false, c.Kind == xlsxfile.Text && len(c.Text) == 0
	case old.Long != nil:
		stands := string(xlsxfile.Unbroken([]byte(old.Long.stands)))
		return false, c.Kind == xlsxfile.Text && (stands != "" && string(xlsxfile.Unbroken(c.Text)) == stands || stands == "" && bytes.Equal(SumOf(xlsxfile.Unbroken(c.Text)), old.Long.loose))
	}
	text := string(old.Text)
	was := formOf(kind, text)
	if c.Kind == xlsxfile.Text && string(c.Text) == text {
		return false, true
	}
	numeric := c.Kind == xlsxfile.Number || c.Kind == xlsxfile.Padded || c.Kind == xlsxfile.Date || c.Kind == xlsxfile.Moment || c.Kind == xlsxfile.Time
	switch was.kind {
	case xlsxfile.Number:
		// A date's format changes no number.
		return false, numeric && short(c.Value) == short(was.number)
	case xlsxfile.Date, xlsxfile.Moment, xlsxfile.Time:
		return false, numeric && math.Abs(c.Value-was.number) <= halfMillisecond
	case xlsxfile.Bool:
		return false, c.Kind == xlsxfile.Bool && string(c.Text) == was.text
	}
	switch c.Kind {
	case xlsxfile.Text:
		return false, bytes.Equal(xlsxfile.Unbroken(c.Text), xlsxfile.Unbroken([]byte(was.text)))
	case xlsxfile.Number, xlsxfile.Padded:
		return string(c.Text) != text, xlsxfile.SameNumber(c.Value, text)
	case xlsxfile.Bool:
		return string(c.Text) != text, strings.EqualFold(string(c.Text), text)
	case xlsxfile.Date, xlsxfile.Moment, xlsxfile.Time:
		return true, xlsxfile.SameMoment(string(c.Text), text) || kind != engine.KindText && xlsxfile.SameNumber(c.Value, text)
	}
	return false, false
}

// short is a number as Excel has one that is entered again.
func short(n float64) string { return strconv.FormatFloat(n, 'e', xlsxfile.ExactDigits-1, 64) }

// zeroLed is a code of digits that begins with a zero.
func zeroLed(v []byte) bool {
	return len(v) > 1 && len(v) <= 64 && v[0] == '0' && len(bytes.Trim(v, "0123456789")) == 0
}
