package csvfile

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Layout is how a file's bytes are read as rows of fields.
type Layout struct {
	// Delimiter is the one ASCII character between two fields.
	Delimiter byte
	// Quote is the ASCII character around a field that holds a delimiter or a line break, 0 where no field is quoted.
	Quote byte
	// Header says the first row names the columns.
	Header   bool
	Encoding Encoding
}

// Given are the parts of a layout that are not to be detected; a nil one is.
type Given struct {
	Delimiter *byte
	Quote     *byte
	Header    *bool
	Encoding  *Encoding
}

// ErrLayout is a layout no file can be read by.
var ErrLayout = errors.New("the file's layout cannot be used")

func (l Layout) check() error {
	taken := func(c byte) bool { return c == '\r' || c == '\n' || c >= utf8.RuneSelf }
	switch {
	case l.Delimiter == 0 || taken(l.Delimiter):
		return fmt.Errorf("%w: a delimiter is one ASCII character, and not a line break", ErrLayout)
	case taken(l.Quote):
		return fmt.Errorf("%w: a quote is one ASCII character, and not a line break", ErrLayout)
	case l.Quote == l.Delimiter:
		return fmt.Errorf("%w: the delimiter and the quote are the same character", ErrLayout)
	}
	if _, ok := codecs[l.Encoding]; !ok {
		return fmt.Errorf("%w: %q is not an encoding it can have", ErrLayout, l.Encoding)
	}
	return nil
}

// delimiters are the ones looked for, the likeliest first.
var delimiters = []byte{',', ';', '\t', '|'}

const (
	// sniffed is how much of a file's start its layout is detected from, and sniffedRows how many of its rows.
	sniffed     = 1 << 20
	sniffedRows = 100
)

// detect fills in what given leaves out from the file's first bytes, and returns where its rows begin: after a byte
// order mark. whole says that head is all of the file.
func detect(head []byte, whole bool, given Given) (Layout, int, error) {
	l := Layout{Delimiter: ',', Quote: '"', Header: true}
	mark := 0
	l.Encoding, mark = detectEncoding(head, whole)
	if given.Encoding != nil && *given.Encoding != l.Encoding {
		l.Encoding = *given.Encoding
		mark = 0
		if m := byteOrderMarks[l.Encoding]; m != "" && bytes.HasPrefix(head, []byte(m)) {
			mark = len(m)
		}
	}
	if given.Quote != nil {
		l.Quote = *given.Quote
	}
	if given.Delimiter != nil {
		l.Delimiter = *given.Delimiter
	}
	if err := l.check(); err != nil {
		return l, 0, err
	}
	if given.Delimiter == nil {
		l.Delimiter = detectDelimiter(head[mark:], whole, l)
	}
	if err := l.check(); err != nil {
		return l, 0, err
	}
	if given.Quote == nil {
		// A quote the first row never closes is a character of its own: the file is one that quotes nothing.
		if b := newBuffer(l); whole || len(head) >= sniffed {
			b.raw = head[mark:]
			b.mask(0)
			if _, _, err := b.next(0, true); errors.Is(err, ErrUnclosed) {
				l.Quote = 0
			}
		}
	}
	if given.Header != nil {
		l.Header = *given.Header
	} else {
		l.Header = detectHeader(firstRows(head[mark:], whole, l, sniffedRows))
	}
	return l, mark, nil
}

// firstRows reads up to n whole rows of the file's start, each its fields' text, nil for one the file gave no value.
func firstRows(head []byte, whole bool, l Layout, n int) [][][]byte {
	var out [][][]byte
	b := newBuffer(l)
	b.raw = head
	b.mask(0)
	for at := 0; at < len(b.view) && len(out) < n; {
		next, ok, err := b.next(at, whole)
		if !ok || err != nil {
			break
		}
		if !b.blank() {
			row := Row{b: b}
			fields := make([][]byte, len(b.fields))
			for i := range fields {
				if v := row.Value(i); v != nil {
					fields[i] = append([]byte{}, v...)
				}
			}
			out = append(out, fields)
		}
		at = next
	}
	return out
}

// detectDelimiter is the delimiter that splits the most of the first rows into one same number of fields, and among
// equals the most fields. Text that none splits evenly is taken as a comma's.
func detectDelimiter(head []byte, whole bool, l Layout) byte {
	best, bestShare, bestFields := byte(','), 0.0, 1
	for _, d := range delimiters {
		if d == l.Quote {
			continue
		}
		l.Delimiter = d
		widths := map[int]int{}
		rows := firstRows(head, whole, l, sniffedRows)
		for _, row := range rows {
			widths[len(row)]++
		}
		fields, most := 1, 0
		for width, n := range widths {
			if n > most || n == most && width > fields {
				fields, most = width, n
			}
		}
		if fields < 2 {
			continue
		}
		share := float64(most) / float64(len(rows))
		if share > bestShare || share == bestShare && fields > bestFields {
			best, bestShare, bestFields = d, share, fields
		}
	}
	return best
}

// detectHeader reports a first row that names the columns: any row of plain text, and one that holds a number or a
// date only where another of its columns is text above values that are not.
func detectHeader(rows [][][]byte) bool {
	if len(rows) == 0 {
		return true
	}
	typed := false
	for _, v := range rows[0] {
		if len(v) > 0 && classify(v) != 0 {
			typed = true
		}
	}
	if !typed {
		return true
	}
	for i, name := range rows[0] {
		if len(name) == 0 || classify(name) != 0 {
			continue
		}
		below, seen := allKinds, false
		for _, row := range rows[1:] {
			if i < len(row) && len(row[i]) > 0 {
				below &= classify(row[i])
				seen = true
			}
		}
		if seen && below != 0 {
			return true
		}
	}
	return false
}

// columnNames are the names the header gives, trimmed: column_2 where it gives none, extra_1 past its end, and a
// name's second use, in any case of its letters, told apart as name_2.
func columnNames(header [][]byte, width int) []string {
	names := make([]string, width)
	seen := map[string]bool{}
	for i := range names {
		name := fmt.Sprintf("column_%d", i+1)
		if i < len(header) {
			if given := bytes.TrimSpace(header[i]); len(given) > 0 {
				// No database takes a zero byte in a name.
				name = strings.ReplaceAll(string(given), "\x00", "\uFFFD")
			}
		} else if header != nil {
			name = fmt.Sprintf("extra_%d", i+1-len(header))
		}
		unique := name
		for n := 2; seen[fold(unique)]; n++ {
			unique = fmt.Sprintf("%s_%d", name, n)
		}
		seen[fold(unique)] = true
		names[i] = unique
	}
	return names
}

// fold is a name in lower case, by ASCII's letters alone.
func fold(name string) string {
	return string(lower([]byte(name)))
}

func lower(b []byte) []byte {
	out := slices.Clone(b)
	for i, c := range out {
		if 'A' <= c && c <= 'Z' {
			out[i] = c + 'a' - 'A'
		}
	}
	return out
}
