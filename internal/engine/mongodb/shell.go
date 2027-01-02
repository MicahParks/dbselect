package mongodb

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// The console's language is mongosh's shape without JavaScript: db.<collection>.<method>(…) and its chained
// cursor methods, db.<method>(…), a command document alone, use, show, and a transaction's three calls. Arguments
// are Extended JSON, which also takes JavaScript's literals (unquoted keys, single quotes, trailing commas,
// comments, a regular expression) and mongosh's constructors (ObjectId, ISODate, NumberLong, …), so a statement
// copied from mongosh or from a plan's text runs as it is.

// errParse is a statement the console cannot read.
var errParse = errors.New("the statement cannot be read")

// parseError is where in its statement a statement cannot be read: a character, from 0.
type parseError struct {
	at  int
	msg string
}

func (e *parseError) Error() string {
	return e.msg
}

func (e *parseError) Unwrap() error {
	return errParse
}

// split divides the console's text into statements: at a semicolon, or at a line's end where what came before is
// whole and the next line does not continue it with a dot. Offsets and lengths count characters, as sqlsplit's.
func split(text string) []sqlsplit.Statement {
	runes := []rune(text)
	var out []sqlsplit.Statement
	start := -1
	depth := 0
	flush := func(end int) {
		if start < 0 {
			return
		}
		stmt := strings.TrimRightFunc(string(runes[start:end]), unicode.IsSpace)
		if stmt != "" {
			out = append(out, sqlsplit.Statement{SQL: stmt, Offset: start, Length: utf8.RuneCountInString(stmt)})
		}
		start = -1
	}
	// A slash outside a comment opens a regular expression: the language has no division.
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '/' && i+1 < len(runes) && runes[i+1] == '/':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
			i--
			continue
		case r == '/' && i+1 < len(runes) && runes[i+1] == '*':
			end := strings.Index(string(runes[i+2:]), "*/")
			if end < 0 {
				i = len(runes)
			} else {
				i += 2 + utf8.RuneCountInString(string(runes[i+2:])[:end]) + 1
			}
			continue
		}
		if unicode.IsSpace(r) {
			if r == '\n' && depth == 0 && start >= 0 && !continues(runes, i+1) {
				flush(i)
			}
			continue
		}
		if start < 0 {
			if r == ';' {
				continue
			}
			start = i
		}
		switch r {
		case '"', '\'', '`':
			i = skipString(runes, i)
		case '/':
			i = skipRegex(runes, i)
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ';':
			if depth == 0 {
				flush(i)
			}
		}
	}
	flush(len(runes))
	return out
}

// continues reports a line that begins with a dot, after white space and comments: a chain of the line before.
func continues(runes []rune, i int) bool {
	for i < len(runes) {
		switch {
		case unicode.IsSpace(runes[i]):
			i++
		case runes[i] == '/' && i+1 < len(runes) && runes[i+1] == '/':
			for i < len(runes) && runes[i] != '\n' {
				i++
			}
		case runes[i] == '/' && i+1 < len(runes) && runes[i+1] == '*':
			end := strings.Index(string(runes[i+2:]), "*/")
			if end < 0 {
				return false
			}
			i += 2 + utf8.RuneCountInString(string(runes[i+2:])[:end]) + 2
		default:
			return runes[i] == '.'
		}
	}
	return false
}

func skipString(runes []rune, i int) int {
	quote := runes[i]
	for i++; i < len(runes); i++ {
		switch runes[i] {
		case '\\':
			i++
		case quote:
			return i
		}
	}
	return len(runes)
}

func skipRegex(runes []rune, i int) int {
	class := false
	for i++; i < len(runes); i++ {
		switch runes[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '\n':
			return i - 1
		case '/':
			if !class {
				for i+1 < len(runes) && unicode.IsLetter(runes[i+1]) {
					i++
				}
				return i
			}
		}
	}
	return len(runes)
}

// parser reads one statement's text.
type parser struct {
	runes []rune
	i     int
}

func (p *parser) fail(format string, args ...any) error {
	return &parseError{at: min(p.i, len(p.runes)), msg: fmt.Sprintf(format, args...)}
}

// space skips white space and comments.
func (p *parser) space() {
	for p.i < len(p.runes) {
		switch {
		case unicode.IsSpace(p.runes[p.i]):
			p.i++
		case p.peekString("//"):
			for p.i < len(p.runes) && p.runes[p.i] != '\n' {
				p.i++
			}
		case p.peekString("/*"):
			end := strings.Index(string(p.runes[p.i+2:]), "*/")
			if end < 0 {
				p.i = len(p.runes)
				return
			}
			p.i += 2 + utf8.RuneCountInString(string(p.runes[p.i+2:])[:end]) + 2
		default:
			return
		}
	}
}

func (p *parser) peekString(s string) bool {
	rs := []rune(s)
	return p.i+len(rs) <= len(p.runes) && slices.Equal(p.runes[p.i:p.i+len(rs)], rs)
}

func (p *parser) peek() rune {
	p.space()
	if p.i >= len(p.runes) {
		return 0
	}
	return p.runes[p.i]
}

func (p *parser) eat(r rune) bool {
	if p.peek() == r {
		p.i++
		return true
	}
	return false
}

func (p *parser) expect(r rune) error {
	if !p.eat(r) {
		if p.i >= len(p.runes) {
			return p.fail("expected %q, and the statement ended", r)
		}
		return p.fail("expected %q", r)
	}
	return nil
}

func isIdentStart(r rune) bool {
	return r == '_' || r == '$' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || unicode.IsDigit(r)
}

// ident reads a name: letters, digits, _, and $, not a digit first.
func (p *parser) ident() (string, error) {
	p.space()
	start := p.i
	if p.i >= len(p.runes) || !isIdentStart(p.runes[p.i]) {
		return "", p.fail("expected a name")
	}
	for p.i < len(p.runes) && isIdentPart(p.runes[p.i]) {
		p.i++
	}
	return string(p.runes[start:p.i]), nil
}

// end refuses anything after a statement but a semicolon.
func (p *parser) end() error {
	p.eat(';')
	if p.peek() != 0 {
		return p.fail("expected the statement to end")
	}
	return nil
}

// value reads one value as canonical or relaxed Extended JSON text, which bson reads.
func (p *parser) value() (string, error) {
	switch r := p.peek(); {
	case r == '{':
		return p.object()
	case r == '[':
		return p.array()
	case r == '"' || r == '\'':
		s, err := p.str()
		return jsonString(s), err
	case r == '/':
		return p.regex()
	case r == '-' || r == '+' || r == '.' || unicode.IsDigit(r):
		return p.number()
	case isIdentStart(r):
		return p.word()
	case r == 0:
		return "", p.fail("expected a value, and the statement ended")
	}
	return "", p.fail("expected a value")
}

func (p *parser) object() (string, error) {
	p.i++
	var b strings.Builder
	b.WriteString("{")
	for first := true; ; first = false {
		if p.eat('}') {
			break
		}
		if !first {
			if err := p.expect(','); err != nil {
				return "", err
			}
			if p.eat('}') {
				break
			}
			b.WriteString(",")
		}
		var key string
		var err error
		switch r := p.peek(); {
		case r == '"' || r == '\'':
			key, err = p.str()
		case unicode.IsDigit(r):
			start := p.i
			for p.i < len(p.runes) && (unicode.IsDigit(p.runes[p.i]) || p.runes[p.i] == '.') {
				p.i++
			}
			key = string(p.runes[start:p.i])
		default:
			key, err = p.ident()
			if err != nil {
				err = p.fail("expected a key")
			}
		}
		if err != nil {
			return "", err
		}
		if err := p.expect(':'); err != nil {
			return "", err
		}
		v, err := p.value()
		if err != nil {
			return "", err
		}
		b.WriteString(jsonString(key) + ":" + v)
	}
	b.WriteString("}")
	return b.String(), nil
}

func (p *parser) array() (string, error) {
	p.i++
	var items []string
	for first := true; ; first = false {
		if p.eat(']') {
			break
		}
		if !first {
			if err := p.expect(','); err != nil {
				return "", err
			}
			if p.eat(']') {
				break
			}
		}
		v, err := p.value()
		if err != nil {
			return "", err
		}
		items = append(items, v)
	}
	return "[" + strings.Join(items, ",") + "]", nil
}

// str reads a string in single or double quotes, with JavaScript's escapes.
func (p *parser) str() (string, error) {
	p.space()
	quote := p.runes[p.i]
	start := p.i
	p.i++
	var b strings.Builder
	for p.i < len(p.runes) {
		r := p.runes[p.i]
		p.i++
		switch r {
		case quote:
			return b.String(), nil
		case '\n':
			p.i = start
			return "", p.fail("a string is not closed on its line")
		case '\\':
			if p.i >= len(p.runes) {
				break
			}
			e := p.runes[p.i]
			p.i++
			switch e {
			case 'n':
				b.WriteRune('\n')
			case 't':
				b.WriteRune('\t')
			case 'r':
				b.WriteRune('\r')
			case 'b':
				b.WriteRune('\b')
			case 'f':
				b.WriteRune('\f')
			case 'v':
				b.WriteRune('\v')
			case '0':
				b.WriteRune(0)
			case '\n':
			case 'x', 'u':
				n := 2
				if e == 'u' {
					n = 4
					if p.i < len(p.runes) && p.runes[p.i] == '{' {
						end := slices.Index(p.runes[p.i:], '}')
						if end < 0 {
							return "", p.fail("a \\u{…} escape is not closed")
						}
						code, err := strconv.ParseUint(string(p.runes[p.i+1:p.i+end]), 16, 32)
						if err != nil {
							return "", p.fail("a \\u{…} escape is not hexadecimal")
						}
						b.WriteRune(rune(code))
						p.i += end + 1
						continue
					}
				}
				if p.i+n > len(p.runes) {
					return "", p.fail("an escape is cut short")
				}
				code, err := strconv.ParseUint(string(p.runes[p.i:p.i+n]), 16, 32)
				if err != nil {
					return "", p.fail("an escape is not hexadecimal")
				}
				p.i += n
				r := rune(code)
				if utf16Surrogate(r) && p.peekString(`\u`) && p.i+6 <= len(p.runes) {
					if low, err := strconv.ParseUint(string(p.runes[p.i+2:p.i+6]), 16, 32); err == nil {
						r = 0x10000 + (r-0xD800)<<10 + (rune(low) - 0xDC00)
						p.i += 6
					}
				}
				b.WriteRune(r)
			default:
				b.WriteRune(e)
			}
		default:
			b.WriteRune(r)
		}
	}
	p.i = start
	return "", p.fail("a string is not closed")
}

func utf16Surrogate(r rune) bool {
	return r >= 0xD800 && r < 0xDC00
}

// regex reads /pattern/flags.
func (p *parser) regex() (string, error) {
	start := p.i
	end := skipRegex(p.runes, p.i)
	if end >= len(p.runes) || p.runes[min(end, len(p.runes)-1)] == '/' && end == start {
		return "", p.fail("a regular expression is not closed")
	}
	body := string(p.runes[start+1 : end+1])
	slash := strings.LastIndexByte(body, '/')
	if slash < 0 {
		return "", p.fail("a regular expression is not closed")
	}
	pattern, flags := body[:slash], body[slash+1:]
	p.i = end + 1
	return regexJSON(pattern, flags), nil
}

func regexJSON(pattern, flags string) string {
	options := []rune(flags)
	slices.Sort(options)
	return `{"$regularExpression":{"pattern":` + jsonString(pattern) + `,"options":` + jsonString(string(options)) + `}}`
}

// number reads JavaScript's number: an integer as int or long, else a double.
func (p *parser) number() (string, error) {
	p.space()
	start := p.i
	sign := ""
	if r := p.runes[p.i]; r == '-' || r == '+' {
		if r == '-' {
			sign = "-"
		}
		p.i++
		if p.peekString("Infinity") {
			p.i += len("Infinity")
			return `{"$numberDouble":"` + sign + `Infinity"}`, nil
		}
	}
	digits := p.i
	if p.peekString("0x") || p.peekString("0X") {
		p.i += 2
		for p.i < len(p.runes) && strings.ContainsRune("0123456789abcdefABCDEF", p.runes[p.i]) {
			p.i++
		}
		n, err := strconv.ParseInt(sign+string(p.runes[digits+2:p.i]), 16, 64)
		if err != nil {
			return "", p.fail("%q is not a number", string(p.runes[start:p.i]))
		}
		return strconv.FormatInt(n, 10), nil
	}
	for p.i < len(p.runes) && (unicode.IsDigit(p.runes[p.i]) || strings.ContainsRune(".eE_", p.runes[p.i]) ||
		(p.runes[p.i] == '-' || p.runes[p.i] == '+') && (p.runes[p.i-1] == 'e' || p.runes[p.i-1] == 'E')) {
		p.i++
	}
	text := strings.ReplaceAll(string(p.runes[digits:p.i]), "_", "")
	if text == "" {
		return "", p.fail("expected a number")
	}
	if !strings.ContainsAny(text, ".eE") {
		if _, err := strconv.ParseInt(sign+text, 10, 64); err == nil {
			return sign + strings.TrimLeft(text, "0") + map[bool]string{true: "0", false: ""}[strings.TrimLeft(text, "0") == ""], nil
		}
	}
	f, err := strconv.ParseFloat(sign+text, 64)
	if err != nil {
		return "", p.fail("%q is not a number", string(p.runes[start:p.i]))
	}
	return doubleJSON(f), nil
}

// doubleJSON is a double as Extended JSON reads it back as one.
func doubleJSON(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return `{"$numberDouble":"` + formatDouble(f) + `"}`
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return s
}

// word reads a literal, a constructor, or new and a constructor.
func (p *parser) word() (string, error) {
	at := p.i
	name, err := p.ident()
	if err != nil {
		return "", err
	}
	switch name {
	case "true", "false", "null":
		return name, nil
	case "undefined":
		return `{"$undefined":true}`, nil
	case "NaN":
		return `{"$numberDouble":"NaN"}`, nil
	case "Infinity":
		return `{"$numberDouble":"Infinity"}`, nil
	case "new":
		if name, err = p.ident(); err != nil {
			return "", err
		}
	}
	if !p.eat('(') {
		p.i = at
		return "", p.fail("%s is not a value: a string is in quotes", name)
	}
	args, err := p.args(')')
	if err != nil {
		return "", err
	}
	v, err := construct(name, args)
	if err != nil {
		p.i = at
		return "", p.fail("%s", err)
	}
	return v, nil
}

// args reads values to the closing bracket, as Extended JSON text each.
func (p *parser) args(closing rune) ([]string, error) {
	var args []string
	for first := true; ; first = false {
		if p.eat(closing) {
			return args, nil
		}
		if !first {
			if err := p.expect(','); err != nil {
				return nil, err
			}
			if p.eat(closing) {
				return args, nil
			}
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		args = append(args, v)
	}
}

// construct is a mongosh constructor's value as Extended JSON.
func construct(name string, args []string) (string, error) {
	text := func(i int) (string, bool) {
		if i >= len(args) {
			return "", false
		}
		v, err := parseEJSON(args[i])
		if err != nil {
			return "", false
		}
		switch v.Type {
		case bson.TypeString:
			return v.StringValue(), true
		case bson.TypeInt32, bson.TypeInt64, bson.TypeDouble:
			return strings.TrimSuffix(args[i], ".0"), true
		}
		return "", false
	}
	integer := func(i int) (int64, bool) {
		s, ok := text(i)
		if !ok {
			return 0, false
		}
		n, err := strconv.ParseInt(s, 10, 64)
		return n, err == nil
	}
	switch name {
	case "ObjectId", "ObjectID":
		if len(args) == 0 {
			return `{"$oid":"` + bson.NewObjectID().Hex() + `"}`, nil
		}
		if s, ok := text(0); ok {
			if _, err := bson.ObjectIDFromHex(s); err == nil {
				return `{"$oid":"` + strings.ToLower(s) + `"}`, nil
			}
		}
		return "", errors.New("ObjectId takes 24 hexadecimal digits")
	case "ISODate", "Date":
		if len(args) == 0 {
			return dateJSON(time.Now().UnixMilli()), nil
		}
		if ms, ok := integer(0); ok && !strings.HasPrefix(args[0], `"`) {
			return dateJSON(ms), nil
		}
		if s, ok := text(0); ok {
			if d, ok := parseDate(s); ok {
				return dateJSON(int64(d)), nil
			}
		}
		return "", fmt.Errorf("%s takes an ISO 8601 date, such as \"2026-11-26T10:00:00Z\"", name)
	case "NumberLong", "Long":
		if n, ok := integer(0); ok {
			return `{"$numberLong":"` + strconv.FormatInt(n, 10) + `"}`, nil
		}
		return "", fmt.Errorf("%s takes a 64-bit integer", name)
	case "NumberInt", "Int32":
		if n, ok := integer(0); ok && n >= math.MinInt32 && n <= math.MaxInt32 {
			return `{"$numberInt":"` + strconv.FormatInt(n, 10) + `"}`, nil
		}
		return "", fmt.Errorf("%s takes a 32-bit integer", name)
	case "NumberDecimal", "Decimal128":
		if s, ok := text(0); ok {
			if d, err := bson.ParseDecimal128(s); err == nil {
				return `{"$numberDecimal":"` + d.String() + `"}`, nil
			}
		}
		return "", fmt.Errorf("%s takes a decimal number", name)
	case "Double":
		if s, ok := text(0); ok {
			if f, err := strconv.ParseFloat(s, 64); err == nil {
				return doubleJSON(f), nil
			}
		}
		return "", errors.New("Double takes a number")
	case "UUID":
		var data []byte
		if len(args) == 0 {
			data = make([]byte, 16)
			_, _ = rand.Read(data)
			data[6] = data[6]&0x0f | 0x40
			data[8] = data[8]&0x3f | 0x80
		} else if s, ok := text(0); ok {
			if u, ok := parseUUID(s); ok {
				data = u.Data
			}
		}
		if data == nil {
			return "", errors.New("UUID takes 32 hexadecimal digits, in groups of 8, 4, 4, 4, and 12")
		}
		return `{"$binary":{"base64":"` + base64.StdEncoding.EncodeToString(data) + `","subType":"04"}}`, nil
	case "BinData":
		subtype, ok := integer(0)
		data, okData := text(1)
		if _, err := base64.StdEncoding.DecodeString(data); ok && okData && err == nil && subtype >= 0 && subtype < 256 {
			return fmt.Sprintf(`{"$binary":{"base64":%s,"subType":"%02x"}}`, jsonString(data), subtype), nil
		}
		return "", errors.New("BinData takes a subtype and base64")
	case "Timestamp":
		if len(args) == 1 {
			v, err := parseEJSON(args[0])
			if err == nil && v.Type == bson.TypeEmbeddedDocument {
				t, okT := v.Document().Lookup("t").AsInt64OK()
				i, okI := v.Document().Lookup("i").AsInt64OK()
				if okT && okI {
					return fmt.Sprintf(`{"$timestamp":{"t":%d,"i":%d}}`, t, i), nil
				}
			}
		}
		t, okT := integer(0)
		i, okI := integer(1)
		if okT && okI {
			return fmt.Sprintf(`{"$timestamp":{"t":%d,"i":%d}}`, t, i), nil
		}
		return "", errors.New("Timestamp takes {t: seconds, i: an increment}")
	case "MinKey":
		return `{"$minKey":1}`, nil
	case "MaxKey":
		return `{"$maxKey":1}`, nil
	case "RegExp":
		pattern, ok := text(0)
		flags, _ := text(1)
		if ok {
			return regexJSON(pattern, flags), nil
		}
		return "", errors.New("RegExp takes a pattern and its flags")
	}
	return "", fmt.Errorf("%s is not a constructor the console knows: ObjectId, ISODate, NumberLong, NumberInt, NumberDecimal, Double, UUID, BinData, Timestamp, MinKey, MaxKey, RegExp", name)
}

func dateJSON(ms int64) string {
	return `{"$date":{"$numberLong":"` + strconv.FormatInt(ms, 10) + `"}}`
}

// member is one step of a statement's chain: .name, or .name(arguments).
type member struct {
	name string
	call bool
	args []bson.RawValue
	// at is where the step's name is, a character of its statement.
	at int
}

// chain is a statement read: what it begins with, and its steps.
type chain struct {
	root    string
	rootAt  int
	members []member
	// document is a command document typed alone; word is use's or show's argument.
	document bson.Raw
	word     string
}

// parse reads one statement of the console.
func parse(text string) (*chain, error) {
	p := &parser{runes: []rune(text)}
	if p.peek() == '{' {
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		if err := p.end(); err != nil {
			return nil, err
		}
		doc, err := toDocument(v)
		if err != nil {
			return nil, &parseError{msg: err.Error()}
		}
		return &chain{root: "{", document: doc}, nil
	}
	at := p.i
	root, err := p.ident()
	if err != nil {
		return nil, p.fail("a statement begins with db, use, show, a transaction's call, or a command document")
	}
	c := &chain{root: root, rootAt: at}
	if root == "use" || root == "show" {
		p.space()
		start := p.i
		for p.i < len(p.runes) && !unicode.IsSpace(p.runes[p.i]) && p.runes[p.i] != ';' {
			p.i++
		}
		c.word = string(p.runes[start:p.i])
		if c.word == "" {
			return nil, p.fail("%s takes a name", root)
		}
		return c, p.end()
	}
	if p.peek() == '(' {
		c.members = append(c.members, member{name: root, at: at})
		c.root = ""
	}
	for {
		var m member
		switch p.peek() {
		case '.':
			p.i++
			p.space()
			m.at = p.i
			if m.name, err = p.ident(); err != nil {
				return nil, err
			}
		case '[':
			p.i++
			p.space()
			m.at = p.i
			if r := p.peek(); r != '"' && r != '\'' {
				return nil, p.fail("expected a collection's name in quotes")
			}
			if m.name, err = p.str(); err != nil {
				return nil, err
			}
			if err := p.expect(']'); err != nil {
				return nil, err
			}
		case '(':
			if len(c.members) == 0 {
				return nil, p.fail("expected a method")
			}
			if m = c.members[len(c.members)-1]; m.call {
				return nil, p.fail("expected a method, or the statement to end")
			}
			c.members = c.members[:len(c.members)-1]
		case ';', 0:
			if err := p.end(); err != nil {
				return nil, err
			}
			return c, nil
		default:
			return nil, p.fail("expected a method, or the statement to end")
		}
		if p.eat('(') {
			m.call = true
			args, err := p.args(')')
			if err != nil {
				return nil, err
			}
			if m.args, err = values(args); err != nil {
				return nil, &parseError{at: m.at, msg: err.Error()}
			}
		}
		c.members = append(c.members, m)
	}
}

// values reads each argument's Extended JSON.
func values(args []string) ([]bson.RawValue, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var b strings.Builder
	b.WriteString("{")
	for i, a := range args {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"` + strconv.Itoa(i) + `":` + a)
	}
	b.WriteString("}")
	var doc bson.Raw
	if err := bson.UnmarshalExtJSON([]byte(b.String()), false, &doc); err != nil {
		return nil, fmt.Errorf("an argument is not Extended JSON: %w", err)
	}
	out := make([]bson.RawValue, len(args))
	for i := range args {
		out[i] = doc.Lookup(strconv.Itoa(i))
	}
	return out, nil
}

func toDocument(ejsonText string) (bson.Raw, error) {
	var doc bson.Raw
	if err := bson.UnmarshalExtJSON([]byte(ejsonText), false, &doc); err != nil {
		return nil, fmt.Errorf("the document is not Extended JSON: %w", err)
	}
	return doc, nil
}
