package redis

import (
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var errQuotes = errors.New("unbalanced quotes")

// split reads one command as redis-cli does (sdssplitargs): words parted by white space; a double-quoted word
// takes \n, \r, \t, \b, \a, \xHH, and a backslash before any other character for that character; a single-quoted
// word takes \' alone; a closing quote ends its word.
func split(line string) ([]string, error) {
	var args []string
	i := 0
	for {
		for i < len(line) && isSpace(line[i]) {
			i++
		}
		if i == len(line) {
			return args, nil
		}
		var word strings.Builder
		inDouble, inSingle, done := false, false, false
		for !done {
			switch {
			case inDouble:
				if i == len(line) {
					return nil, errQuotes
				}
				c := line[i]
				switch {
				case c == '\\' && i+3 < len(line) && line[i+1] == 'x' && isHex(line[i+2]) && isHex(line[i+3]):
					b, _ := strconv.ParseUint(line[i+2:i+4], 16, 8)
					word.WriteByte(byte(b))
					i += 3
				case c == '\\' && i+1 < len(line):
					i++
					word.WriteByte(unescape(line[i]))
				case c == '"':
					if i+1 < len(line) && !isSpace(line[i+1]) {
						return nil, errQuotes
					}
					done = true
				default:
					word.WriteByte(c)
				}
				i++
			case inSingle:
				if i == len(line) {
					return nil, errQuotes
				}
				c := line[i]
				switch {
				case c == '\\' && i+1 < len(line) && line[i+1] == '\'':
					i++
					word.WriteByte('\'')
				case c == '\'':
					if i+1 < len(line) && !isSpace(line[i+1]) {
						return nil, errQuotes
					}
					done = true
				default:
					word.WriteByte(c)
				}
				i++
			default:
				if i == len(line) {
					done = true
					break
				}
				switch c := line[i]; c {
				case ' ', '\n', '\r', '\t', 0:
					done = true
				case '"':
					inDouble = true
				case '\'':
					inSingle = true
				default:
					word.WriteByte(c)
				}
				i++
			}
		}
		args = append(args, word.String())
	}
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\v' || c == '\f'
}

func isHex(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

func unescape(c byte) byte {
	switch c {
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	case 'b':
		return '\b'
	case 'a':
		return '\a'
	}
	return c
}

// quote is an argument as split reads it back: bare where it holds no white space, quote, backslash, or byte that
// is not printable ASCII, else double-quoted with redis-cli's escapes (sdscatrepr).
func quote(arg string) string {
	bare := arg != ""
	for i := 0; i < len(arg) && bare; i++ {
		c := arg[i]
		bare = c > ' ' && c < 0x7f && c != '"' && c != '\'' && c != '\\'
	}
	if bare {
		return arg
	}
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(arg); i++ {
		switch c := arg[i]; c {
		case '\\', '"':
			b.WriteByte('\\')
			b.WriteByte(c)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		default:
			if c >= ' ' && c < 0x7f {
				b.WriteByte(c)
			} else if r, size := utf8.DecodeRuneInString(arg[i:]); r != utf8.RuneError && size > 1 {
				b.WriteString(arg[i : i+size])
				i += size - 1
			} else {
				b.WriteString(`\x`)
				b.WriteString(strconv.FormatUint(uint64(c)>>4, 16))
				b.WriteString(strconv.FormatUint(uint64(c)&0xf, 16))
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// text is a command as redis-cli takes it.
func text(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = quote(a)
	}
	return strings.Join(quoted, " ")
}

// statement is a command planned for Apply: its arguments as cells, its text shown, and the precondition on a key
// that Apply checks before the commit (guard).
func statement(g guard, key string, args ...string) engine.Statement {
	cells := make([]*dbselectv1.Cell, len(args))
	for i, a := range args {
		cells[i] = dbselectv1.Cell_builder{Text: &a}.Build()
	}
	sql := ""
	if g != "" {
		sql = string(g) + " " + key
	}
	return engine.Statement{SQL: sql, Args: cells, Display: text(args)}
}

// commands divides the console's text into its commands, one a line, as ExecParams.Statements divides SQL: a
// blank line and one whose first character is # are none, since no command's name begins with one.
func commands(p engine.ExecParams) ([]sqlsplit.Statement, error) {
	var stmts []sqlsplit.Statement
	offset := 0
	for line := range strings.Lines(p.SQL) {
		trimmed := strings.TrimRight(line, "\r\n")
		lead := strings.TrimLeft(trimmed, " \t")
		if lead != "" && !strings.HasPrefix(lead, "#") {
			start := offset + utf8.RuneCountInString(trimmed[:len(trimmed)-len(lead)])
			cmd := strings.TrimRight(lead, " \t")
			stmts = append(stmts, sqlsplit.Statement{SQL: cmd, Offset: start, Length: utf8.RuneCountInString(cmd)})
		}
		offset += utf8.RuneCountInString(line)
	}
	if p.MayWrite == nil {
		p.MayWrite = mayWrite
	}
	return p.Pick(stmts)
}
