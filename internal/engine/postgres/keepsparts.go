package postgres

import (
	"strings"
	"unicode"
)

// partsOf are the values within one of t, in its text as PostgreSQL reads it: an array's elements of every dimension,
// a composite's fields, a range's bounds, and a multirange's ranges. One that is NULL or no bound is nil. Text that is
// none of t has no parts: the server refuses it.
func (t *heldType) partsOf(text string) []*string {
	text = strings.TrimSpace(text)
	switch t.kind {
	case "array":
		return elementsOf(text, t.delimiter)
	case "record":
		if inside, ok := within(text, "(", ")"); ok {
			return pieces(inside, ',', false)
		}
	case "range":
		if strings.EqualFold(text, "empty") || len(text) < 2 || !strings.Contains("[(", text[:1]) || !strings.Contains("])", text[len(text)-1:]) {
			return nil
		}
		return pieces(text[1:len(text)-1], ',', false)
	case "ranges":
		if inside, ok := within(text, "{", "}"); ok {
			return rangesOf(inside)
		}
	}
	return nil
}

func within(text, open, end string) (string, bool) {
	inside, opens := strings.CutPrefix(text, open)
	inside, ends := strings.CutSuffix(inside, end)
	return inside, opens && ends
}

// elementsOf are an array's elements: {1,NULL,{"a \"b\""}}, after the bounds of its dimensions where it writes them.
func elementsOf(text string, delimiter byte) []*string {
	if strings.HasPrefix(text, "[") {
		_, after, ok := strings.Cut(text, "=")
		if !ok {
			return nil
		}
		text = strings.TrimSpace(after)
	}
	inside, ok := within(text, "{", "}")
	if !ok {
		return nil
	}
	var out []*string
	for _, e := range pieces(inside, delimiter, true) {
		if e != nil {
			out = append(out, e)
		}
	}
	return out
}

// pieces are the values between delimiters, their quotes and escapes undone. Those of an array are of every dimension,
// without the space around them, and NULL is a word there; elsewhere it is nothing between two delimiters.
func pieces(text string, delimiter byte, array bool) []*string {
	var out []*string
	var b strings.Builder
	quoted := false
	// trimmed is how much of b a trailing space may not take: what stood in quotes or after a backslash.
	trimmed := 0
	end := func() {
		piece := b.String()
		if array {
			piece = piece[:max(trimmed, len(strings.TrimRightFunc(piece, unicode.IsSpace)))]
		}
		switch {
		case !quoted && (piece == "" || array && trimmed == 0 && strings.EqualFold(piece, "NULL")):
			out = append(out, nil)
		default:
			out = append(out, &piece)
		}
		b.Reset()
		quoted, trimmed = false, 0
	}
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '\\' && i+1 < len(text):
			i++
			b.WriteByte(text[i])
			trimmed = b.Len()
		case c == '"':
			quoted = true
			for i++; i < len(text) && (text[i] != '"' || !array && i+1 < len(text) && text[i+1] == '"'); i++ {
				if (text[i] == '\\' || text[i] == '"') && i+1 < len(text) {
					i++
				}
				b.WriteByte(text[i])
			}
			trimmed = b.Len()
		case c == delimiter:
			end()
		case array && (c == '{' || c == '}'), array && b.Len() == 0 && unicode.IsSpace(rune(c)):
		default:
			b.WriteByte(c)
		}
	}
	end()
	return out
}

// rangesOf are the ranges between a multirange's braces.
func rangesOf(text string) []*string {
	var out []*string
	start, quoted := -1, false
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case start < 0 && (c == '[' || c == '('):
			start = i
		case start >= 0 && (c == ']' || c == ')'):
			r := text[start : i+1]
			out = append(out, &r)
			start = -1
		}
	}
	return out
}

// moneyPast reports an amount with more decimals than its type keeps, whose zero is written so, and by it the sign
// before the decimals: $0.00, 0,00 €, ¥0.
func moneyPast(text, zero string) bool {
	point, places := ".", 0
	if first := strings.IndexByte(zero, '0'); first >= 0 {
		if last := strings.LastIndexByte(zero, '0'); last > first {
			rest := strings.TrimLeft(zero[first:last+1], "0")
			digits := strings.TrimLeftFunc(rest, func(r rune) bool { return r != '0' })
			point, places = rest[:len(rest)-len(digits)], len(digits)
		}
	}
	at := strings.LastIndex(text, point)
	if at < 0 || point == "" {
		return false
	}
	digits := text[at+len(point):]
	if end := strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }); end >= 0 {
		digits = digits[:end]
	}
	return len(strings.TrimRight(digits, "0")) > places
}
