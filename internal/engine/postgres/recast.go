package postgres

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// unparsed is a statement the server could not parse, with the character of its text it stopped at.
type unparsed struct {
	err error
	at  int
}

func (u *unparsed) Error() string { return u.err.Error() }

func (u *unparsed) Unwrap() error { return u.err }

// parseError gives a syntax error its place in the statement that was sent after before.
func parseError(err error, before string) error {
	var refused *pgconn.PgError
	if errors.As(err, &refused) && refused.Code == "42601" && refused.Position > 0 {
		return &unparsed{err: err, at: int(refused.Position) - 1 - utf8.RuneCountInString(before)}
	}
	return err
}

// mostRecasts is how many of a statement's values are written as casts before it is given up.
const mostRecasts = 32

// unkept is a statement of the server's own list that it cannot read again.
var unkept = &engine.PassedOver{Reason: "pg_stat_statements keeps it with a number in place of a value that PostgreSQL reads only written out, so it could not be planned. Type it with its values under A query to plan."}

// replanned runs plan on a statement in a planning transaction of its own, and again for each value that
// pg_stat_statements put a parameter in place of where the server takes none: it is the server that says where. What is
// written then names nothing that the text did not.
func (d *DB) replanned(ctx context.Context, q engine.PlannedQuery, plan func(tx pgx.Tx, query plannable) error) error {
	var first error
	var sql string
	for range mostRecasts {
		err := d.planning(ctx, q, func(tx pgx.Tx, query plannable) error {
			if sql == "" {
				sql = query.sql
			}
			query.sql = sql
			return plan(tx, query)
		})
		var stopped *unparsed
		if !errors.As(err, &stopped) {
			return err
		}
		next, parameter, ok := recast(sql, stopped.at)
		if first == nil {
			if first = err; parameter && !q.Typed {
				first = unkept
			}
		}
		if !ok {
			break
		}
		sql = next
	}
	return first
}

// recast writes the parameter at a character of a statement where the server takes one: pg_stat_statements keeps
// interval '1 hour' as interval $1 and extract(epoch FROM at) as extract($1 FROM at), neither of which is parsed again.
// parameter reports that a parameter stands there at all.
func recast(sql string, at int) (out string, parameter, ok bool) {
	tokens := sqlsplit.Tokens(sql, sqlsplit.PostgreSQL)
	i := slices.IndexFunc(tokens, func(t sqlsplit.Token) bool { return t.Offset == at })
	if i < 0 || i+1 >= len(tokens) || tokens[i].Text != "$" || tokens[i+1].Offset != tokens[i].End || tokens[i+1].Kind != sqlsplit.Literal {
		return "", false, false
	}
	runes := []rune(sql)
	text := func(from, to int) string { return string(runes[from:to]) }
	number := text(tokens[i].Offset, tokens[i+1].End)
	word := func(j int, words ...string) bool {
		return j >= 0 && j < len(tokens) && tokens[j].Kind == sqlsplit.Word && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(tokens[j].Text, w) })
	}
	mark := func(j int, text string) bool {
		return j >= 0 && j < len(tokens) && tokens[j].Kind == sqlsplit.Mark && tokens[j].Text == text
	}
	if mark(i-1, "(") && word(i-2, "extract") && word(i+2, "from") {
		return text(0, tokens[i-2].Offset) + `pg_catalog."extract"(` + number + "," + text(tokens[i+2].End, len(runes)), true, true
	}
	// The type's name ends before the parameter: its words, then the numbers in parentheses it is made with, and a
	// timestamp's zone after those.
	j := i - 1
	if word(j, "zone") && word(j-1, "time") && word(j-2, "with", "without") {
		j -= 3
	}
	if mark(j, ")") {
		open := j - 1
		for open >= 0 && (!mark(open, "(") || tokens[open].Depth != tokens[j].Depth) {
			open--
		}
		j = open - 1
	}
	if j < 0 || tokens[j].Kind != sqlsplit.Word && tokens[j].Kind != sqlsplit.Quoted {
		return "", true, false
	}
	interval := word(j, "interval")
	switch {
	case word(j, "precision") && word(j-1, "double"):
		j--
	case word(j, "varying") && word(j-1, "character", "char", "nchar", "bit"):
		if j--; word(j-1, "national") {
			j--
		}
	case word(j, "character", "char") && word(j-1, "national"):
		j--
	default:
		for mark(j-1, ".") && j >= 2 && (tokens[j-2].Kind == sqlsplit.Word || tokens[j-2].Kind == sqlsplit.Quoted) {
			j -= 2
		}
	}
	// An interval's fields stand after its value: interval '1' hour, interval '1 2:03' day to minute.
	end := i + 1
	if units := []string{"year", "month", "day", "hour", "minute", "second"}; interval && word(end+1, units...) {
		if end++; word(end+1, "to") && word(end+2, units...) {
			end += 2
		}
		if word(end, "second") && mark(end+1, "(") && mark(end+3, ")") {
			end += 3
		}
	}
	fields := ""
	if end > i+1 {
		fields = " " + text(tokens[i+2].Offset, tokens[end].End)
	}
	return text(0, tokens[j].Offset) + "CAST(" + number + " AS " + text(tokens[j].Offset, tokens[i-1].End) + fields + ")" + text(tokens[end].End, len(runes)), true, true
}
