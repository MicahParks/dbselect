package bookfile

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// CutSheet divides 'Q1 sales'!$B$3:$H$40 at the sheet's name.
func CutSheet(text string) (sheet, cells string, ok bool) {
	if rest, quoted := strings.CutPrefix(text, "'"); quoted {
		i := 0
		var name strings.Builder
		for i < len(rest) {
			if rest[i] == '\'' {
				if i+1 < len(rest) && rest[i+1] == '\'' {
					i++
				} else {
					break
				}
			}
			name.WriteByte(rest[i])
			i++
		}
		if i+1 >= len(rest) || rest[i+1] != '!' {
			return "", "", false
		}
		return name.String(), rest[i+2:], true
	}
	return strings.Cut(text, "!")
}

// Range is a block of cells, its rows and columns from 1, both ends in it. One that names no row or no column ends at
// the sheet's last.
type Range struct{ Left, Top, Right, Bottom int }

// Whole is every cell of a sheet.
var Whole = Range{Left: 1, Top: 1, Right: MostColumns, Bottom: MostRows}

// ParseRange reads "B3:H1204", "B:H", "3:20", or "B3", with or without dollar signs.
func ParseRange(text string) (Range, error) {
	wrong := fmt.Errorf("%s is not a range", text)
	from, to, two := strings.Cut(strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(text), "$", "")), ":")
	left, top, ok := ParseCell(from)
	if !ok {
		return Range{}, wrong
	}
	right, bottom := left, top
	if two {
		if right, bottom, ok = ParseCell(to); !ok {
			return Range{}, wrong
		}
	}
	if (left == 0) != (right == 0) || (top == 0) != (bottom == 0) || !two && (left == 0 || top == 0) {
		return Range{}, wrong
	}
	r := Range{Left: min(left, right), Top: min(top, bottom), Right: max(left, right), Bottom: max(top, bottom)}
	if r.Left == 0 {
		r.Left, r.Right = 1, MostColumns
	}
	if r.Top == 0 {
		r.Top, r.Bottom = 1, MostRows
	}
	if r.Right > MostColumns || r.Bottom > MostRows {
		return Range{}, wrong
	}
	return r, nil
}

// ParseCell reads "B3", or "B" or "3" alone, with a zero for what is left out.
func ParseCell(text string) (column, row int, ok bool) {
	i := 0
	for i < len(text) && 'A' <= text[i] && text[i] <= 'Z' {
		if column = column*26 + int(text[i]-'A') + 1; i > 2 {
			return 0, 0, false
		}
		i++
	}
	if i == len(text) {
		return column, 0, i > 0
	}
	row, err := strconv.Atoi(text[i:])
	return column, row, err == nil && row > 0 && text[i] != '+'
}

// Letters is a column's name.
func Letters(column int) string {
	var out []byte
	for ; column > 0; column = (column - 1) / 26 {
		out = append(out, byte('A'+(column-1)%26))
	}
	slices.Reverse(out)
	return string(out)
}

func (r Range) String() string {
	return Letters(r.Left) + strconv.Itoa(r.Top) + ":" + Letters(r.Right) + strconv.Itoa(r.Bottom)
}
