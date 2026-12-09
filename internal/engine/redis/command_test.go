package redis

import (
	"errors"
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
)

func TestSplit(t *testing.T) {
	tests := map[string]struct {
		line string
		args []string
		err  error
	}{
		"words":          {line: "  SET  key   value ", args: []string{"SET", "key", "value"}},
		"double quotes":  {line: `SET "a key" "line\none\x41\"q\\"`, args: []string{"SET", "a key", "line\noneA\"q\\"}},
		"single quotes":  {line: `SET k 'it\'s \n'`, args: []string{"SET", "k", `it's \n`}},
		"an empty word":  {line: `SET k ""`, args: []string{"SET", "k", ""}},
		"glued quotes":   {line: `SET "k"v x`, err: errQuotes},
		"an open quote":  {line: `GET "k`, err: errQuotes},
		"an open single": {line: `GET 'k`, err: errQuotes},
		"not hex":        {line: `GET "\xZZ"`, args: []string{"GET", "xZZ"}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			args, err := split(tc.line)
			if !errors.Is(err, tc.err) || !slices.Equal(args, tc.args) {
				t.Errorf("%q, %v", args, err)
			}
		})
	}
}

func TestQuote(t *testing.T) {
	tests := map[string]struct {
		arg, quoted string
	}{
		"bare":       {arg: "user:1", quoted: "user:1"},
		"a space":    {arg: "a b", quoted: `"a b"`},
		"empty":      {arg: "", quoted: `""`},
		"escapes":    {arg: "q\"\\\n\t", quoted: `"q\"\\\n\t"`},
		"text":       {arg: "naïve", quoted: `"naïve"`},
		"bytes":      {arg: "\xff\x00", quoted: `"\xff\x00"`},
		"a quote":    {arg: "it's", quoted: `"it's"`},
		"a json doc": {arg: `{"a":1}`, quoted: `"{\"a\":1}"`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := quote(tc.arg)
			if got != tc.quoted {
				t.Errorf("%s", got)
			}
			back, err := split("SET " + got)
			if err != nil || len(back) != 2 || back[1] != tc.arg {
				t.Errorf("read back as %q, %v", back, err)
			}
		})
	}
}

func TestCommands(t *testing.T) {
	cursor := 22
	tests := map[string]struct {
		p     engine.ExecParams
		lines []string
		at    []int
		err   error
	}{
		"lines":           {p: engine.ExecParams{SQL: "GET a\n\n  # note\n  HGETALL é  \r\nPING"}, lines: []string{"GET a", "HGETALL é", "PING"}, at: []int{0, 18, 31}},
		"the cursor's":    {p: engine.ExecParams{SQL: "GET a\nGET b\nGET c\nGET d\nGET e", Cursor: &cursor}, lines: []string{"GET d"}, at: []int{18}},
		"none":            {p: engine.ExecParams{SQL: "\n# only\n"}, err: engine.ErrEmptyQuery},
		"one asked, two":  {p: engine.ExecParams{SQL: "GET a\nGET b", Single: true}, err: engine.ErrManyStatements},
		"one asked, one":  {p: engine.ExecParams{SQL: "GET a\n", Single: true}, lines: []string{"GET a"}, at: []int{0}},
		"a comment's own": {p: engine.ExecParams{SQL: "GET #a"}, lines: []string{"GET #a"}, at: []int{0}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			stmts, err := commands(tc.p)
			if !errors.Is(err, tc.err) {
				t.Fatal(err)
			}
			var lines []string
			var at []int
			for _, s := range stmts {
				lines, at = append(lines, s.SQL), append(at, s.Offset)
			}
			if !slices.Equal(lines, tc.lines) || !slices.Equal(at, tc.at) {
				t.Errorf("%q at %v", lines, at)
			}
		})
	}
}

func TestGlob(t *testing.T) {
	tests := map[string]struct {
		pattern, s string
		match      bool
	}{
		"star":           {"user:*", "user:1", true},
		"star, no":       {"user:*", "users", false},
		"question":       {"h?llo", "hallo", true},
		"a set":          {"h[ae]llo", "hello", true},
		"a set, no":      {"h[ae]llo", "hillo", false},
		"a range":        {"k[0-9]", "k7", true},
		"not a set":      {"k[^0-9]", "k7", false},
		"escaped star":   {`star\*key`, "star*key", true},
		"escaped, no":    {`star\*key`, "starXkey", false},
		"stars":          {"**a**", "bab", true},
		"empty":          {"*", "", true},
		"escaped glob":   {"*" + globEscape("r*[k]") + "*", "star*[k]ey", true},
		"escaped, plain": {"*" + globEscape("r*k") + "*", "starXkey", false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if glob(tc.pattern, tc.s) != tc.match {
				t.Errorf("glob(%q, %q) is %v", tc.pattern, tc.s, !tc.match)
			}
		})
	}
}
