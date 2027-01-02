package engine

import (
	"regexp"
	"slices"
	"strings"
)

// exprCast is a cast of an expression: the count of tokens but parentheses before it, its type, and whether it is a
// literal's.
type exprCast struct {
	at      int
	to      string
	literal bool
}

// uncast is an expression's tokens as two compare, and the casts left out of them.
func (w FileWords) uncast(text string) (out []exprToken, casts []exprCast, err error) {
	tokens, err := w.exprTokens(w.plain(text))
	if err != nil {
		return nil, nil, err
	}
	at := 0
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case t.is("::"):
			end := castEnd(tokens, i+1)
			casts = append(casts, exprCast{at: at, to: w.castTo(tokens[i+1 : end]), literal: endsLiteral(out)})
			i = end - 1
			continue
		case t.kind == exprWord:
			t.text = strings.ToLower(t.text)
			if t.text == "n" && i+1 < len(tokens) && tokens[i+1].kind == exprText {
				continue
			}
			if slices.Contains(w.Now, t.text) {
				t.text = "current_timestamp"
				if i+2 < len(tokens) && tokens[i+1].is("(") && tokens[i+2].is(")") {
					i += 2
				}
			}
		case t.kind == exprQuoted:
			if name := unquoted(t.text); plainName.MatchString(name) && (w.Folds || name == strings.ToLower(name)) {
				t = exprToken{exprWord, strings.ToLower(name)}
			}
		case t.is("!="):
			t.text = "<>"
		}
		if !t.is("(", ")") {
			at++
		}
		out = append(out, t)
	}
	return out, casts, nil
}

var (
	besideMark = regexp.MustCompile(` ?([(),.\[\]]) ?`)
	// anyText is a type that a cast to changes no text by.
	anyText = regexp.MustCompile(`^(text|varchar|character varying|bpchar)(\[\])*$`)
)

// castTo is a cast's type as two compare.
func (w FileWords) castTo(tokens []exprToken) string {
	parts := make([]string, len(tokens))
	for i, t := range tokens {
		parts[i] = strings.ToLower(t.text)
		if t.kind == exprQuoted {
			parts[i] = unquoted(t.text)
		}
	}
	to := strings.ReplaceAll(besideMark.ReplaceAllString(strings.Join(parts, " "), "$1"), ")with", ") with")
	if known, _, reason := w.typeOf(to); reason == "" {
		to = strings.ToLower(known)
	}
	return to
}

// endsLiteral reports tokens that end in a literal, in parentheses or not.
func endsLiteral(tokens []exprToken) bool {
	if len(tokens) == 0 {
		return false
	}
	last := len(tokens) - 1
	if !tokens[last].is(")") {
		return tokens[last].kind == exprText || tokens[last].kind == exprNumber
	}
	depth := 0
	for i := last; i >= 0; i-- {
		switch t := tokens[i]; {
		case t.is(")"):
			depth++
		case t.is("("):
			if depth--; depth == 0 {
				return i == 0 || tokens[i-1].kind == exprSign && !tokens[i-1].is(")", "]")
			}
		case t.kind != exprText && t.kind != exprNumber && !t.is("-", "+"):
			return false
		}
	}
	return false
}

// castsDiffer is how the casts of a file's expression differ from those of the target's that is otherwise the same,
// empty where they do not. An engine writes casts of its own around a literal and to text, which are not told.
func (w FileWords) castsDiffer(file, target string) string {
	_, said, err := w.uncast(file)
	if err != nil {
		return ""
	}
	_, have, err := w.uncast(target)
	if err != nil {
		return ""
	}
	type place struct {
		said, have []string
		literal    bool
	}
	places := map[int]*place{}
	var order []int
	of := func(c exprCast) *place {
		if places[c.at] == nil {
			places[c.at] = &place{}
			order = append(order, c.at)
		}
		return places[c.at]
	}
	for _, c := range said {
		if !anyText.MatchString(c.to) {
			p := of(c)
			p.said = append(p.said, c.to)
		}
	}
	for _, c := range have {
		if !anyText.MatchString(c.to) {
			p := of(c)
			p.have, p.literal = append(p.have, c.to), c.literal
		}
	}
	slices.Sort(order)
	written := func(casts []string) string {
		if len(casts) == 0 {
			return "none"
		}
		return "::" + strings.Join(casts, "::")
	}
	for _, at := range order {
		p := places[at]
		if slices.Equal(p.said, p.have) || p.literal && len(p.said) == 0 {
			continue
		}
		return written(p.said) + " in the file, " + written(p.have) + " in the target"
	}
	return ""
}

// noteCasts says that an expression of the file's was taken for the target's though a cast differs.
func (f *fileReader) noteCasts(line int, what, file, target string) {
	if differ := f.w.castsDiffer(file, target); differ != "" {
		f.note(line, "%s is taken as the same, though a cast in it differs: %s", what, differ)
	}
}
