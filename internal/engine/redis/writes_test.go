package redis

import (
	"slices"
	"testing"
)

func TestMayWrite(t *testing.T) {
	tests := map[string]struct {
		line string
		want bool
	}{
		"GET":                        {line: "GET greeting"},
		"lower case":                 {line: "hgetall user:1"},
		"SCAN":                       {line: "SCAN 0 MATCH user:* COUNT 100"},
		"a read-only variant":        {line: "SORT_RO queue"},
		"a subcommand that reads":    {line: "OBJECT ENCODING greeting"},
		"a stream's groups":          {line: "xinfo groups events"},
		"a module's read":            {line: `JSON.GET doc $.name`},
		"PING":                       {line: "PING"},
		"INFO":                       {line: "INFO keyspace"},
		"SELECT":                     {line: "SELECT 2"},
		"a setting read":             {line: "CONFIG GET maxmemory"},
		"the clients":                {line: "CLIENT LIST"},
		"a transaction's start":      {line: "MULTI"},
		"a transaction's end":        {line: "EXEC"},
		"SET":                        {line: `SET greeting "hello world"`, want: true},
		"DEL":                        {line: "del greeting", want: true},
		"EXPIRE":                     {line: "EXPIRE greeting 10", want: true},
		"a hash's field":             {line: "HSET user:1 name Ada", want: true},
		"a read that stores":         {line: "SORT queue STORE sorted", want: true},
		"a read that deletes":        {line: "GETDEL greeting", want: true},
		"a group's read":             {line: "XREADGROUP GROUP g c STREAMS events >", want: true},
		"FLUSHALL":                   {line: "FLUSHALL", want: true},
		"a script":                   {line: `EVAL "return 1" 0`, want: true},
		"a message":                  {line: "PUBLISH news hello", want: true},
		"a setting":                  {line: "CONFIG SET maxmemory 1gb", want: true},
		"a client's end":             {line: "CLIENT KILL ID 7", want: true},
		"a subcommand that writes":   {line: "XGROUP CREATE events g $", want: true},
		"a module's write":           {line: `JSON.SET doc $ '{"a":1}'`, want: true},
		"a command it does not know": {line: "NEWCOMMAND a b", want: true},
		"one the console won't send": {line: "SUBSCRIBE news"},
		"what it cannot read":        {line: `SET greeting "unclosed`},
		"nothing":                    {line: "   "},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := mayWrite(tc.line); got != tc.want {
				t.Errorf("mayWrite(%q) = %v, want %v", tc.line, got, tc.want)
			}
		})
	}
}

func TestReadsSorted(t *testing.T) {
	tests := map[string]struct {
		names []string
	}{
		"flagged read-only": {names: flaggedReadOnly},
		"harmless":          {names: harmless},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if !slices.IsSorted(tc.names) {
				t.Error("the list is searched as sorted, and is not")
			}
		})
	}
}
