package engine

import (
	"math/big"
	"regexp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/dbml"
)

// FileType is a type a schema's file may name, as the engine writes it.
type FileType struct {
	// Name is the type with a % where what it takes in parentheses goes: "timestamp% without time zone".
	Name string
	// Min and Max are how many arguments a % takes.
	Min, Max int
	// Assumed are the arguments of one that names none, as the catalog reads it, a | between two parentheses' own.
	Assumed string
	// Scaled is a decimal, whose precision alone has a scale of 0.
	Scaled bool
	// Width is a number in parentheses that changes nothing of what the type holds, left out unless it is Told:
	// tinyint(1) is a boolean.
	Width bool
	Told  string
	// Labels takes texts: MySQL's enum and set.
	Labels bool
	// Serial is an integer the database numbers: PostgreSQL's serial.
	Serial bool
}

// FileWords is what writing a schema to a file and reading one from it must know of an engine beyond Comparison.
type FileWords struct {
	// Engine is its name in a sentence.
	Engine string
	// Types are the types it has by each name it takes, in lower case without what is in parentheses. Nil is an
	// engine that takes any words as a type.
	Types map[string]FileType
	// Alike are types that compare as another, by their names in lower case: MariaDB's json is its longtext.
	Alike map[string]string
	// Short is a type's shorter name, where the catalog writes a long one; nil keeps every one.
	Short func(dataType string) string
	// Arrays is an engine with arrays, written [] after the type.
	Arrays bool
	// Enums is an engine with enum types of their own, and InlineEnum one whose column lists its values.
	Enums, InlineEnum bool
	// Literal quotes a text; nil is Literal. Backslash is an engine whose texts escape with one.
	Literal   func(string) string
	Backslash bool
	// Bits is an engine that writes true as 1 but on a column of its BOOLEAN.
	Bits bool
	// Parens is an engine that takes an expression as a default only in parentheses.
	Parens bool
	// Now are the words for the time it reads as CURRENT_TIMESTAMP.
	Now []string
	// Identity is what Relation reads of an identity column the app makes.
	Identity string
	// RowID is SQLite, where only an INTEGER that is the whole primary key numbers itself.
	RowID bool
	// Restricts is an engine whose RESTRICT is not its NO ACTION, and NoUpdate one without ON UPDATE.
	Restricts, NoUpdate bool
	// Folds is an engine that finds a name in any case, and Fold what it makes of a new plain one.
	Folds bool
	Fold  func(string) string
}

// FileSpeaker is an engine that says more of its types and defaults than every engine shares.
type FileSpeaker interface{ FileWords() FileWords }

// ComparisonOf is how a database's schemas are compared, or nothing of it where none is.
func ComparisonOf(db DB) Comparison {
	if comparer, ok := db.(SchemaComparer); ok {
		return comparer.Comparison()
	}
	return Comparison{}
}

// WordsOf is what files must know of a database's engine.
func WordsOf(db DB) FileWords {
	if speaker, ok := db.(FileSpeaker); ok {
		return speaker.FileWords()
	}
	return FileWords{}
}

func (w FileWords) literal(text string) string {
	if w.Literal != nil {
		return w.Literal(text)
	}
	return Literal(text)
}

func (w FileWords) fold(name string) string {
	if w.Fold != nil {
		return w.Fold(name)
	}
	return name
}

var (
	typeWords    = regexp.MustCompile(`^[\pL_][\pL\pN_$]*( [\pL_][\pL\pN_$]*)*$`)
	typeArgument = regexp.MustCompile(`^(\d{1,6}|-\d{1,4}|(?i:max)|\*|\d{1,6} (?i:char|byte))$`)
	arrayEnd     = regexp.MustCompile(`(\s*\[\d*\])+$`)
	// clauseWords start a clause of a column, which its type has none of.
	clauseWords = []string{"primary", "key", "not", "null", "unique", "check", "default", "references", "constraint", "collate", "generated", "always", "as", "identity", "comment", "on"}
)

// typeParts is a type's words, in lower case, and what each of its parentheses holds: false for what is no type.
func typeParts(text string, backslash bool) (words string, groups [][]string, ok bool) {
	var name strings.Builder
	rest := collapse(text)
	for rest != "" {
		open := strings.IndexByte(rest, '(')
		if open < 0 {
			name.WriteString(" " + rest)
			break
		}
		name.WriteString(" " + rest[:open])
		group, after, ok := typeArguments(rest[open+1:], backslash)
		if !ok {
			return "", nil, false
		}
		groups, rest = append(groups, group), after
	}
	words = strings.ToLower(collapse(name.String()))
	return words, groups, typeWords.MatchString(words)
}

// typeArguments reads to the parenthesis that closes a type's arguments: numbers and words, or texts, each of
// those kept in quotes.
func typeArguments(text string, backslash bool) (arguments []string, rest string, ok bool) {
	for {
		text = strings.TrimLeft(text, " ")
		var argument string
		if strings.HasPrefix(text, "'") {
			end := textEnd(text, backslash)
			if end < 0 {
				return nil, "", false
			}
			argument, text = text[:end], strings.TrimLeft(text[end:], " ")
		} else {
			end := strings.IndexAny(text, ",()'")
			if end < 0 {
				return nil, "", false
			}
			argument, text = strings.TrimSpace(text[:end]), text[end:]
		}
		arguments = append(arguments, argument)
		switch {
		case strings.HasPrefix(text, ","):
			text = text[1:]
		case strings.HasPrefix(text, ")"):
			return arguments, text[1:], true
		default:
			return nil, "", false
		}
	}
}

// textEnd is where a quoted text that starts text ends, -1 for one that does not.
func textEnd(text string, backslash bool) int {
	for i := 1; i < len(text); i++ {
		switch {
		case backslash && text[i] == '\\':
			i++
		case text[i] == '\'' && i+1 < len(text) && text[i+1] == '\'':
			i++
		case text[i] == '\'':
			return i + 1
		}
	}
	return -1
}

// introduced is a text as MySQL's catalog writes it in an expression: its character set before it, its quotes
// escaped.
var introduced = regexp.MustCompile(`\b_[a-z0-9]+\\'((?:[^'\\]|\\\\)*)\\'`)

// plain is an expression of the catalog's as a person writes it.
func (w FileWords) plain(sql string) string {
	if !w.Backslash {
		return sql
	}
	return introduced.ReplaceAllString(sql, "'$1'")
}

// textOf is what a quoted text says.
func (w FileWords) textOf(quoted string) (string, bool) {
	quoted = strings.TrimSpace(quoted)
	if len(quoted) > 1 && (quoted[0] == 'N' || quoted[0] == 'n') && quoted[1] == '\'' {
		quoted = quoted[1:]
	}
	if !strings.HasPrefix(quoted, "'") || textEnd(quoted, w.Backslash) != len(quoted) {
		return "", false
	}
	inner := quoted[1 : len(quoted)-1]
	if !w.Backslash || !strings.Contains(inner, `\`) {
		return strings.ReplaceAll(inner, "''", "'"), true
	}
	escapes := map[byte]string{'n': "\n", 't': "\t", 'r': "\r", '0': "\x00", 'b': "\b", 'Z': "\x1a"}
	var b strings.Builder
	for i := 0; i < len(inner); i++ {
		switch {
		case inner[i] == '\\' && i+1 < len(inner):
			i++
			if text, ok := escapes[inner[i]]; ok {
				b.WriteString(text)
			} else {
				b.WriteByte(inner[i])
			}
		case inner[i] == '\'':
			i++
			b.WriteByte('\'')
		default:
			b.WriteByte(inner[i])
		}
	}
	return b.String(), true
}

// typeOf is a type in the engine's own words, written from what it is made of and never from text as it came; it
// numbers itself where serial is set. reason is why there is none.
func (w FileWords) typeOf(text string) (canonical string, serial bool, reason string) {
	unknown := "not a type " + w.Engine + " has"
	array := arrayEnd.FindString(text)
	if array != "" {
		if !w.Arrays {
			return "", false, w.Engine + " has no arrays"
		}
		text, array = strings.TrimSuffix(text, array), "[]"
	}
	words, groups, ok := typeParts(text, w.Backslash)
	if !ok {
		return "", false, unknown
	}
	if w.Types == nil {
		for _, word := range strings.Fields(words) {
			if slices.Contains(clauseWords, word) {
				return "", false, unknown
			}
		}
		if len(groups) > 1 || len(groups) == 1 && !plainArguments(groups[0]) {
			return "", false, unknown
		}
		open := strings.IndexByte(text, '(')
		if open < 0 {
			return collapse(text), false, ""
		}
		return collapse(collapse(text[:open]) + "(" + strings.Join(groups[0], ",") + ") " + text[strings.LastIndexByte(text, ')')+1:]), false, ""
	}
	t, ok := w.Types[words]
	if !ok {
		return "", false, unknown
	}
	if t.Width && len(groups) == 1 && plainArguments(groups[0]) && !slices.Equal(groups[0], []string{t.Told}) {
		groups = nil
	}
	spots := strings.Count(t.Name, "%")
	if len(groups) == 0 && t.Assumed != "" {
		for _, group := range strings.Split(t.Assumed, "|") {
			groups = append(groups, []string{group})
		}
	} else if len(groups) > 0 && len(groups) != spots {
		return "", false, words + " takes nothing in parentheses on " + w.Engine
	}
	if len(groups) == 0 && t.Min > 0 {
		return "", false, words + " needs a length on " + w.Engine
	}
	canonical = t.Name
	for _, group := range groups {
		if t.Labels {
			for i, label := range group {
				text, ok := w.textOf(label)
				if !ok {
					return "", false, words + " takes texts on " + w.Engine
				}
				group[i] = w.literal(text)
			}
		} else if !plainArguments(group) || t.Assumed == "" && len(group) > t.Max || len(group) > max(t.Max, 1) {
			return "", false, words + " does not take (" + strings.Join(group, ", ") + ") on " + w.Engine
		} else if t.Scaled && len(group) == 1 && !strings.Contains(group[0], ",") {
			group = append(group, "0")
		}
		canonical = strings.Replace(canonical, "%", "("+strings.Join(group, ",")+")", 1)
	}
	return strings.ReplaceAll(canonical, "%", "") + array, t.Serial, ""
}

func plainArguments(arguments []string) bool {
	return !slices.ContainsFunc(arguments, func(a string) bool {
		return !typeArgument.MatchString(a) && !scaled.MatchString(a)
	})
}

// scaled is a precision and scale FileType.Assumed writes as one.
var scaled = regexp.MustCompile(`^(\d+|\*),\d+$`)

// typeKey is a type as two compare: in the engine's own words where it has them, in any case and white space.
func (w FileWords) typeKey(text string) string {
	if canonical, _, reason := w.typeOf(text); reason == "" {
		text = canonical
	}
	text = strings.ToLower(collapse(text))
	if alike, ok := w.Alike[text]; ok {
		return alike
	}
	return text
}

var (
	numberText = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d{1,3})?$`)
	castText   = regexp.MustCompile(`^('(?:[^']|'')*'|(?i:null))::[^':]+$`)
)

// defaultOf is a column's default as a file says it: nil for none, which NULL is too.
func (w FileWords) defaultOf(text string, category dbselectv1.TypeCategory) *dbml.Default {
	text = strings.TrimSpace(w.plain(text))
	for enclosed(text) {
		text = strings.TrimSpace(text[1 : len(text)-1])
	}
	if cast := castText.FindStringSubmatch(text); cast != nil && !w.Backslash {
		text = cast[1]
	}
	switch lower := strings.ToLower(text); {
	case text == "", lower == "null":
		return nil
	case lower == "true", lower == "false":
		return &dbml.Default{Kind: dbml.DefaultBoolean, Text: lower}
	case numberText.MatchString(text):
		return &dbml.Default{Kind: dbml.DefaultNumber, Text: text}
	}
	if said, ok := w.textOf(text); ok {
		if category == dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER && numberText.MatchString(said) {
			return &dbml.Default{Kind: dbml.DefaultNumber, Text: said}
		}
		return &dbml.Default{Kind: dbml.DefaultString, Text: said}
	}
	return &dbml.Default{Kind: dbml.DefaultExpression, Text: text}
}

// enclosed is a text whose first parenthesis its last one closes.
func enclosed(text string) bool {
	if !strings.HasPrefix(text, "(") || !strings.HasSuffix(text, ")") {
		return false
	}
	depth, quote := 0, byte(0)
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"' || c == '`':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 && i < len(text)-1 {
				return false
			}
		}
	}
	return depth == 0
}

// sameDefault reports defaults that say the same: a number however it is written, true as 1, and an expression but
// for its case and white space.
func (w FileWords) sameDefault(a, b *dbml.Default) bool {
	if a == nil || b == nil {
		return a == b
	}
	number := func(d *dbml.Default) *big.Rat {
		text := d.Text
		if d.Kind == dbml.DefaultBoolean {
			text = map[string]string{"true": "1", "false": "0"}[text]
		}
		if d.Kind == dbml.DefaultExpression || !numberText.MatchString(text) {
			return nil
		}
		n, ok := new(big.Rat).SetString(text)
		if !ok {
			return nil
		}
		return n
	}
	if x, y := number(a), number(b); x != nil && y != nil {
		return x.Cmp(y) == 0
	}
	if a.Kind == dbml.DefaultExpression && b.Kind == dbml.DefaultExpression {
		return w.loose(a.Text) == w.loose(b.Text)
	}
	return a.Kind == b.Kind && a.Text == b.Text
}

var bareTime = regexp.MustCompile(`(?i)^(current_timestamp|current_date|current_time|localtime|localtimestamp|now)(\(\d?\))?$`)

// defaultSQL is a file's default as the engine takes it: a text quoted here, and an expression held to the shape
// of one.
func (w FileWords) defaultSQL(d *dbml.Default, dataType string) (string, error) {
	if d == nil {
		return "", nil
	}
	lower := strings.ToLower(dataType)
	long := w.InlineEnum && (strings.HasSuffix(lower, "text") || strings.HasSuffix(lower, "blob") || lower == "json")
	switch d.Kind {
	case dbml.DefaultNumber:
		return d.Text, nil
	case dbml.DefaultBoolean:
		if w.Bits && lower != "boolean" {
			return map[string]string{"true": "1", "false": "0"}[d.Text], nil
		}
		return d.Text, nil
	case dbml.DefaultString:
		if long {
			return "(" + w.literal(d.Text) + ")", nil
		}
		return w.literal(d.Text), nil
	}
	if err := w.expression(d.Text); err != nil {
		return "", err
	}
	if w.Parens && !bareTime.MatchString(d.Text) && !enclosed(d.Text) {
		return "(" + d.Text + ")", nil
	}
	return d.Text, nil
}
