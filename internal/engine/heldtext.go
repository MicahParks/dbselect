package engine

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	errHides     = errors.New("a comment in it may hold code")
	errCommand   = errors.New("it has a backslash outside its strings, which begins a command of the database's own client")
	errReturn    = errors.New("it has a carriage return alone, which Management Studio ends a line at, where GO would end the batch")
	errCharacter = errors.New("it has a character outside its quotes that the database may take for part of a name")
	errStrings   = errors.New("two strings in it stand in a row")
	errAgainst   = errors.New("a string in it stands right after a name or a number, which may be longer than the app reads it")
	errAfterEnd  = errors.New("more stands after its END")
)

// loneReturn is a carriage return that ends no line of Windows'.
var loneReturn = regexp.MustCompile(`\r(?:[^\n]|$)`)

var (
	// halfComment begins a comment for MySQL's servers, and none for their client: it sends a hint, and has only white
	// space after a comment's hyphens.
	halfComment = regexp.MustCompile(`--[\x00-\x08\x0e-\x1f\x7f]|/\*\+`)
	// wordsHint is an optimizer hint that the client reads as the server does.
	wordsHint = regexp.MustCompile("/\\*\\+(?:[\\w\\s(),.@=%]|`[\\w$]+`|'[\\w\\s=,.]*')*\\*/")
)

// plain is an error for a file's SQL that its database, or the client a migration is run in, may divide at other places
// than the app does: what it hides would run as a statement or a command of its own.
func plain(text string, syntax sqlsplit.Syntax) error {
	if sqlsplit.HidesCode(text, syntax) || syntax.Delimiter && halfComment.MatchString(wordsHint.ReplaceAllString(text, " ")) {
		return errHides
	}
	if syntax.GoBatches && loneReturn.MatchString(text) {
		return errReturn
	}
	postgres, mysql, sqlite := syntax.MetaCommands, syntax.Delimiter, syntax == sqlsplit.SQLite
	r, tokens := []rune(text), sqlsplit.Tokens(text, syntax)
	is := func(i int, mark string) bool {
		return i >= 0 && i < len(tokens) && tokens[i].Kind == sqlsplit.Mark && tokens[i].Text == mark
	}
	for i, t := range tokens {
		switch t.Kind {
		case sqlsplit.Mark:
			// MySQL's \N is NULL.
			null := mysql && i+1 < len(tokens) && tokens[i+1].Offset == t.End && strings.HasPrefix(tokens[i+1].Text, "N")
			if t.Text == `\` && (postgres || mysql && !null) {
				return errCommand
			}
			if first, _ := utf8.DecodeRuneInString(t.Text); postgres && first >= utf8.RuneSelf {
				return errCharacter
			}
		case sqlsplit.Literal:
			// PostgreSQL reads a string on the next line as more of the one before it, escapes and all.
			if postgres && i > 0 && strings.HasPrefix(t.Text, "'") && strings.HasSuffix(tokens[i-1].Text, "'") && tokens[i-1].Kind == sqlsplit.Literal {
				return errStrings
			}
			if postgres && r[t.Offset] == '$' && t.Offset > 0 && (r[t.Offset-1] == '$' || r[t.Offset-1] == '_' || unicode.IsLetter(r[t.Offset-1]) || unicode.IsDigit(r[t.Offset-1])) {
				return errAgainst
			}
		case sqlsplit.Word:
			// A body of PostgreSQL's or SQLite's has no block within it, but may have a name that is BEGIN.
			if (postgres || sqlite) && strings.EqualFold(t.Text, "END") && is(i-1, ";") &&
				slices.ContainsFunc(tokens[i+1:], func(t sqlsplit.Token) bool { return t.Kind != sqlsplit.Mark || t.Text != ";" }) {
				return errAfterEnd
			}
		}
	}
	return nil
}

// NamesCollation reports a column's collation clause that is one alone: a file's may be more.
func NamesCollation(clause string) bool { return collationClause.MatchString(clause) }

// HeldColumn is an error for a column of a snapshot whose type, default, or collation is more than one: a plan that
// changes another part of the column says them again.
func HeldColumn(c *dbselectv1.ColumnDetails, syntax sqlsplit.Syntax, words FileWords) error {
	if c.GetCollation() != "" && !NamesCollation(c.GetCollation()) {
		return fmt.Errorf("the collation of %s is not one", c.GetName())
	}
	return holder{syntax: syntax, words: words}.column(c.GetName(), c.GetDataType(), c.GetDefaultValue())
}

// HeldType is an error for a snapshot's type that is more than one.
func HeldType(dataType string, syntax sqlsplit.Syntax) error {
	return holder{syntax: syntax}.dataType(dataType)
}

// versionWords is an attribute that SHOW CREATE TABLE writes for the servers that know it, of words alone.
var versionWords = regexp.MustCompile(`/\*M?!\d* [A-Za-z0-9_ =\x60]+\*/`)

// runsAlone is an error for a statement of a migration's file that is more than one. What a plan keeps of a snapshot, such
// as a view that it makes again, is in no change that was held to its place. A batch of T-SQL is rightly several.
func runsAlone(stmts []Statement, syntax sqlsplit.Syntax) error {
	if syntax.GoBatches {
		return nil
	}
	for _, st := range stmts {
		sql := st.SQL
		if syntax.CodeInComments {
			sql = versionWords.ReplaceAllString(sql, "")
		}
		held := holder{syntax: syntax}.one
		if syntax.Delimiter && makesProgram(sqlsplit.Words(sql, syntax, 4)) {
			// Its body may be an IF of several statements, which the client is told to send whole. It was held in its change.
			held = func(text string) error { return plain(text, syntax) }
		}
		if err := held(sql); err != nil {
			return fmt.Errorf("a snapshot has text that would run as more than it is for: %w, in %s", err, startOf(sql))
		}
	}
	return nil
}

func makesProgram(words []string) bool {
	return len(words) > 0 && strings.EqualFold(words[0], "CREATE") && slices.ContainsFunc(words, func(w string) bool {
		return slices.Contains([]string{"TRIGGER", "FUNCTION", "PROCEDURE"}, strings.ToUpper(w))
	})
}

// startOf is the start of a statement, by which an error names it.
func startOf(sql string) string {
	const longest = 80
	r := []rune(collapse(sql))
	if len(r) > longest {
		return string(r[:longest]) + "…"
	}
	return string(r)
}
