package mysql

import (
	"context"
	"strings"
	"unicode"
)

// misread reports a stored program's body that information_schema may not show as it was written: it shows a string's
// escapes read, 'it's' for 'it”s', and leaves out its character set.
func misread(body string) bool { return strings.ContainsAny(body, `'"\`) }

// bodyIn is a stored program's body as its SHOW CREATE has it, shown being what information_schema has. The body is
// the statement's end, and both are alike up to the first string.
func bodyIn(created, shown string) (string, bool) {
	head := shown[:max(strings.IndexAny(shown, `'"\`), 0)]
	if head == "" {
		return "", false
	}
	for i := 0; i < len(created); i++ {
		if strings.HasPrefix(created[i:], head) && i > 0 && (unicode.IsSpace(rune(created[i-1])) || created[i-1] == ')') {
			return created[i:], true
		}
		if c := created[i]; c == '\'' || c == '"' || c == '`' {
			i = closing(created, i)
		}
	}
	return "", false
}

// noTrigger is the server's refusal of a trigger that is not there (ER_TRG_DOES_NOT_EXIST).
const noTrigger = 1360

// triggerBody is a trigger's statement as it was written.
func (d *DB) triggerBody(ctx context.Context, schema, name, shown string) (string, error) {
	if !misread(shown) {
		return shown, nil
	}
	created, err := triggerSource(ctx, d.db, schema, name)
	if refusedWith(err, noTrigger) {
		return shown, nil
	}
	if err != nil {
		return "", err
	}
	if body, ok := bodyIn(created, shown); ok {
		return body, nil
	}
	return shown, nil
}
