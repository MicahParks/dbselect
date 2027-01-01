// Package editbook writes a table's rows as an Excel workbook that is to be edited, and reads what became of each of
// its cells. A hidden sheet keeps the rows as the database had them, since a cell keeps less than a column does: Excel
// changes long numbers, leading zeros, and dates by itself, and none of that is an edit.
package editbook

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// RecordSheet is the hidden sheet's name, and MarkColumn the header of the hidden column that numbers the rows.
	RecordSheet = "dbselect_export"
	MarkColumn  = "dbselect_row"

	// MostRows is what a sheet holds below its header, and mostText what a cell holds, in UTF-16's units. LibreOffice
	// mixes up the lines of a text of more than 16 KB as it opens the file, so one of more bytes than mostLines is not
	// put into a cell.
	MostRows  = 1_048_575
	mostText  = 32_767
	mostLines = 15_000
	// mostBytes and mostCells are what the exported values may take, which are held in memory as they are compared.
	mostBytes = 256 << 20
	mostKept  = 2 * mostBytes
	mostCells = 5_000_000
)

var (
	ErrRows  = fmt.Errorf("an Excel sheet holds %d rows below its header: export fewer, by a filter", MostRows)
	ErrBytes = fmt.Errorf("the rows take more than %d MB: export fewer, by a filter", mostBytes>>20)
	ErrCells = fmt.Errorf("the rows have more than %d million values: export fewer, by a filter", mostCells/1_000_000)
)

// Table is what an export says of the table it is of.
type Table struct {
	// Engine names the database, and Database tells one from another, and says nothing of where it is: it is made with
	// Salt, so no guess at it can be tested without the file.
	Engine   string `json:"engine"`
	Database string `json:"database"`
	Salt     string `json:"salt"`
	Schema   string `json:"schema"`
	Name     string `json:"table"`
	// Part is an export of what may be some of the table's rows, those a filter or a policy kept.
	Part    bool      `json:"part,omitempty"`
	At      time.Time `json:"at"`
	Columns []Column  `json:"columns"`
	// Left are the table's columns that were not exported.
	Left []string `json:"left,omitempty"`
}

type Column struct {
	Name string
	Kind engine.DataKind
	// Own names the type of a KindOwn.
	Own string
	Key bool
}

// form is how a value is in its cell.
type form struct {
	kind   bookfile.Kind
	number float64
	text   string
	// fraction is a time with parts of a second.
	fraction bool
	// stands is a text in the place of a value no cell holds.
	stands bool
}

// formOf is the cell of a value that is not NULL. Whatever a number, a date, or a boolean of Excel's is not exact for is
// text. An instant is always text: a cell has no time zone.
func formOf(kind engine.DataKind, v string) form {
	switch kind {
	case engine.KindNumber:
		if n, ok := exactNumber(v); ok {
			return form{kind: bookfile.Number, number: n}
		}
	case engine.KindFloat:
		// The cell keeps the float itself, though Excel shows 15 digits of it.
		if n, err := strconv.ParseFloat(v, 64); err == nil && n-n == 0 && decimal(v) {
			return form{kind: bookfile.Number, number: n}
		}
	case engine.KindBool:
		switch v {
		case "t", "true", "TRUE", "1":
			return form{kind: bookfile.Bool, text: "true"}
		case "f", "false", "FALSE", "0":
			return form{kind: bookfile.Bool, text: "false"}
		}
	case engine.KindDate, engine.KindTimestamp, engine.KindTime:
		if n, shown, fraction, ok := bookfile.Serial(v); ok {
			return form{kind: shown, number: n, fraction: fraction}
		}
	case engine.KindInstant:
		if _, ok := zoneOf(v); !ok && moment(v) {
			v += "+00:00"
		}
	}
	if !utf8.ValidString(v) {
		return form{kind: bookfile.Text, stands: true, text: fmt.Sprintf("(%d bytes that are no text: change them in dbSelect)", len(v))}
	}
	if n := units(v); n > mostText || strings.ContainsAny(v, "\r\n") && len(escaped(v)) > mostLines {
		head := v
		for i := range v {
			if i >= standing {
				head = v[:i]
				break
			}
		}
		return form{kind: bookfile.Text, stands: true, text: fmt.Sprintf("%s … (%d characters, too long for a cell: change it in dbSelect)", head, n)}
	}
	return form{kind: bookfile.Text, text: v}
}

// standing is how much of a value no cell holds is shown.
const standing = 200

// units is a text's length as Excel counts it.
func units(v string) int {
	n := 0
	for _, r := range v {
		n++
		if r > 0xFFFF {
			n++
		}
	}
	return n
}

func decimal(v string) bool { return v != "" && strings.Trim(v, "0123456789.+-eE") == "" }

// exactNumber is a plain decimal of at most 15 digits, which Excel keeps as it is.
func exactNumber(v string) (float64, bool) {
	digits := strings.TrimPrefix(v, "-")
	whole, fraction, _ := strings.Cut(digits, ".")
	if whole == "" || strings.Trim(whole+fraction, "0123456789") != "" || strings.HasSuffix(digits, ".") || len(whole) > 1 && whole[0] == '0' {
		return 0, false
	}
	significant := strings.Trim(whole+fraction, "0")
	n, err := strconv.ParseFloat(v, 64)
	return n, err == nil && len(significant) <= bookfile.ExactDigits && len(whole) <= bookfile.ExactDigits
}

// moment is a text that begins as a date and a time do.
func moment(v string) bool { return len(v) >= 16 && v[4] == '-' && v[7] == '-' && v[13] == ':' }

// zoneOf is the offset or the zone a moment's text ends with.
func zoneOf(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if !moment(v) {
		return "", false
	}
	if i := strings.LastIndexAny(v, "+-Zz"); i > 13 {
		return v[i:], true
	}
	if strings.HasSuffix(v, "UTC") {
		return "UTC", true
	}
	return "", false
}

// Value is a value as it was exported. NULL has neither a Text nor a Long.
type Value struct {
	Text []byte
	Long *Long
}

// Long is a value too long to be kept: its SHA-256, and what its cell shows instead of it, empty where the cell has all
// of it. loose is then its looseSum, and breaks what its line breaks were.
type Long struct {
	Sum    []byte
	stands string
	loose  []byte
	breaks breaks
}

// keptSize is what a cell of the hidden sheet counts toward mostKept. A value's letters may take three times their own.
func keptSize(cell string) int64 { return int64(len(cell)) + 32 }

// breaks are a text's line breaks, of which a cell keeps only that there is one.
type breaks byte

const (
	noBreaks breaks = '-'
	feeds    breaks = 'n'
	returns  breaks = 'r'
	pairs    breaks = 'p'
	mixed    breaks = 'm'
)

func breaksOf(text []byte) breaks {
	both := bytes.Count(text, []byte("\r\n"))
	r, n := bytes.Count(text, []byte("\r"))-both, bytes.Count(text, []byte("\n"))-both
	switch {
	case both+r+n == 0:
		return noBreaks
	case r+n == 0:
		return pairs
	case both+r == 0:
		return feeds
	case both+n == 0:
		return returns
	}
	return mixed
}

// breaks are those of the value as it was exported.
func (v *Value) breaks() breaks {
	if v.Long != nil {
		return v.Long.breaks
	}
	return breaksOf(v.Text)
}

func (v *Value) null() bool { return v.Text == nil && v.Long == nil }

// SumOf is a value's Sum.
func SumOf(v []byte) []byte {
	sum := sha256.Sum256(v)
	return sum[:]
}

// looseSum is a text's SHA-256 with each line break a line feed, and without its control characters: a program may drop
// them, and nobody types one into a cell.
func looseSum(v []byte) []byte { return SumOf(bookfile.Unbroken([]byte(written(string(v))))) }

// encode writes a value into a cell of the hidden sheet, by a first letter for how.
func encode(kind engine.DataKind, v []byte) string {
	text := string(v)
	f := formOf(kind, text)
	out := "t" + text
	if f.stands || strings.IndexFunc(text, func(r rune) bool {
		return r < ' ' && r != '\n' && r != '\t' || r == utf8.RuneError || r == '\uFFFE' || r == '\uFFFF'
	}) >= 0 {
		out = "j" + strconv.QuoteToASCII(text)
	}
	if !f.stands && units(out) <= mostText {
		return out
	}
	if f.stands {
		// A program that saves the sheet may change a line break or a control character.
		return "s" + hex.EncodeToString(SumOf(v)) + strconv.QuoteToASCII(f.text)
	}
	return "l" + hex.EncodeToString(SumOf(v)) + hex.EncodeToString(looseSum(v)) + string(rune(breaksOf(v)))
}

var errRecord = errors.New("its hidden sheet dbselect_export is not as dbSelect wrote it")

func decode(v []byte) (Value, error) {
	if len(v) == 0 {
		return Value{}, nil
	}
	switch v[0] {
	case 't':
		return Value{Text: v[1:]}, nil
	case 'j':
		text, err := strconv.Unquote(string(v[1:]))
		if err != nil {
			return Value{}, errRecord
		}
		return Value{Text: []byte(text)}, nil
	case 's', 'l':
		const digits = 2 * sha256.Size
		if len(v) <= 1+digits {
			return Value{}, errRecord
		}
		sum, err := hex.DecodeString(string(v[1 : 1+digits]))
		if err != nil {
			return Value{}, errRecord
		}
		rest := v[1+digits:]
		if v[0] == 's' {
			stands, err := strconv.Unquote(string(rest))
			if err != nil || stands == "" {
				return Value{}, errRecord
			}
			return Value{Long: &Long{Sum: sum, stands: stands, breaks: mixed}}, nil
		}
		if len(rest) != digits+1 || !strings.ContainsRune("-nrpm", rune(rest[digits])) {
			return Value{}, errRecord
		}
		loose, err := hex.DecodeString(string(rest[:digits]))
		if err != nil {
			return Value{}, errRecord
		}
		return Value{Long: &Long{Sum: sum, loose: loose, breaks: breaks(rest[digits])}}, nil
	}
	return Value{}, errRecord
}

// kindNames are the kinds as a workbook names them, which a later dbSelect still reads.
var kindNames = map[engine.DataKind]string{
	engine.KindNumber: "number", engine.KindFloat: "float", engine.KindBool: "bool", engine.KindText: "text", engine.KindBytes: "bytes",
	engine.KindDate: "date", engine.KindTime: "time", engine.KindTimestamp: "timestamp", engine.KindInstant: "instant", engine.KindUUID: "uuid",
	engine.KindJSON: "json", engine.KindOwn: "own",
}

type column struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Own  string `json:"own,omitempty"`
	Key  bool   `json:"key,omitempty"`
}

func (c Column) MarshalJSON() ([]byte, error) {
	name, ok := kindNames[c.Kind]
	if !ok {
		return nil, fmt.Errorf("the column %s is of a kind no sheet holds", c.Name)
	}
	return json.Marshal(column{Name: c.Name, Kind: name, Own: c.Own, Key: c.Key})
}

func (c *Column) UnmarshalJSON(text []byte) error {
	var read column
	if err := json.Unmarshal(text, &read); err != nil {
		return err
	}
	for kind, name := range kindNames {
		if name == read.Kind {
			*c = Column{Name: read.Name, Kind: kind, Own: read.Own, Key: read.Key}
			return nil
		}
	}
	return errRecord
}
