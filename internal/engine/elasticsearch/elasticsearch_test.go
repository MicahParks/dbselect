package elasticsearch

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestTargetOf(t *testing.T) {
	tests := map[string]struct {
		params engine.Params
		want   string
		auth   string
		tls    string
		err    error
	}{
		"fields":            {params: engine.Params{Host: "db", Username: "elastic", Password: "pw"}, want: "db:9200", auth: "Basic ZWxhc3RpYzpwdw==", tls: "disable"},
		"no sign-in":        {params: engine.Params{Host: "db", Port: 9201, TLSMode: "verify"}, want: "db:9201", tls: "verify"},
		"an API key":        {params: engine.Params{Host: "db", APIKey: true, Password: "aWQ6a2V5"}, want: "db:9200", auth: "ApiKey aWQ6a2V5", tls: "disable"},
		"an id and a key":   {params: engine.Params{Host: "db", APIKey: true, Password: "id:key"}, want: "db:9200", auth: "ApiKey aWQ6a2V5", tls: "disable"},
		"an https URL":      {params: engine.Params{URL: "https://elastic:pw@db:9243"}, want: "db:9243", auth: "Basic ZWxhc3RpYzpwdw==", tls: "verify"},
		"https unverified":  {params: engine.Params{URL: "https://db?tls=require"}, want: "db:9200", tls: "require"},
		"an http URL":       {params: engine.Params{URL: "http://db:9200/"}, want: "db:9200", tls: "disable"},
		"the app's scheme":  {params: engine.Params{URL: "opensearch://admin:pw@db?tls=verify"}, want: "db:9200", auth: "Basic YWRtaW46cHc=", tls: "verify"},
		"a URL's API key":   {params: engine.Params{URL: "elasticsearch://db?api_key=aWQ6a2V5"}, want: "db:9200", auth: "ApiKey aWQ6a2V5", tls: "disable"},
		"no host":           {params: engine.Params{}, err: engine.ErrNoTarget},
		"another scheme":    {params: engine.Params{URL: "postgres://db"}, err: errSettings},
		"a path":            {params: engine.Params{URL: "https://db:9200/people"}, err: errSettings},
		"a parameter":       {params: engine.Params{URL: "https://db?pretty=true"}, err: errSettings},
		"http under TLS":    {params: engine.Params{URL: "http://db?tls=verify"}, err: errSettings},
		"a user and a key":  {params: engine.Params{URL: "elasticsearch://u:p@db?api_key=x"}, err: errSettings},
		"an API key unset":  {params: engine.Params{Host: "db", APIKey: true}, err: errSettings},
		"another TLS mode":  {params: engine.Params{Host: "db", TLSMode: "verify-full"}, err: errSettings},
		"a port not a port": {params: engine.Params{URL: "https://db:x"}, err: errSettings},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := targetOf(tt.params)
			if tt.err != nil {
				if !errors.Is(err, tt.err) {
					t.Fatalf("err = %v, want %v", err, tt.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			mode := "disable"
			switch {
			case got.tls != nil && got.tls.InsecureSkipVerify:
				mode = "require"
			case got.tls != nil:
				mode = "verify"
			}
			if got.addr() != tt.want || got.authorization() != tt.auth || mode != tt.tls {
				t.Errorf("got %s, %q, %s; want %s, %q, %s", got.addr(), got.authorization(), mode, tt.want, tt.auth, tt.tls)
			}
		})
	}
}

func TestErrorOf(t *testing.T) {
	tests := map[string]struct {
		body    string
		kind    string
		message string
		detail  string
	}{
		"elasticsearch's":  {body: `{"error":{"root_cause":[{"type":"x","reason":"inner"}],"type":"verification_exception","reason":"line 1:8: Unknown column [a]"},"status":400}`, kind: "verification_exception", message: "line 1:8: Unknown column [a]"},
		"a root cause":     {body: `{"error":{"root_cause":[{"type":"x","reason":"inner"}]},"status":400}`, kind: "x", message: "inner"},
		"the SQL plugin's": {body: `{"error":{"reason":"Invalid SQL query","details":"can't resolve a","type":"SemanticCheckException"},"status":400}`, kind: "SemanticCheckException", message: "can't resolve a", detail: "Invalid SQL query"},
		"text":             {body: `{"error":"no handler found for uri [/x]"}`, message: "no handler found for uri [/x]"},
		"not JSON":         {body: "<html>bad gateway</html>", message: "<html>bad gateway</html>"},
		"nothing":          {body: "", message: "Bad Request"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			e := errorOf(400, []byte(tt.body))
			if e.kind != tt.kind || e.message != tt.message || e.detail != tt.detail {
				t.Errorf("got %+v", e)
			}
		})
	}
	if (&httpError{status: 503}).refusedByCaller() || (&httpError{status: 429}).refusedByCaller() || !(&httpError{status: 401}).refusedByCaller() {
		t.Error("an outage is not the caller's, a refused sign-in is")
	}
}

func TestPosition(t *testing.T) {
	tests := map[string]struct {
		message, sql string
		want         uint32
	}{
		"the first line":   {message: "line 1:8: Unknown column [x]", sql: "SELECT x FROM t", want: 8},
		"a later line":     {message: "line 2:6: mismatched input", sql: "SELECT\nx FROM", want: 13},
		"a wide character": {message: "line 2:1: x", sql: "-- é\nx", want: 6},
		"none":             {message: "no position", sql: "SELECT 1", want: 0},
		"past the text":    {message: "line 3:1: x", sql: "a\nb", want: 0},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := position(tt.message, tt.sql); got != tt.want {
				t.Errorf("position = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestTextOf(t *testing.T) {
	tests := map[string]struct {
		value string
		want  string
		null  bool
	}{
		"a string":         {value: `"a \"b\""`, want: `a "b"`},
		"a long's digits":  {value: `18446744073709551615`, want: "18446744073709551615"},
		"a float":          {value: `1.5e-7`, want: "1.5e-7"},
		"a boolean":        {value: `true`, want: "true"},
		"null":             {value: `null`, null: true},
		"an object's keys": {value: `{ "z": 1, "a": [1, 2] }`, want: `{"z":1,"a":[1,2]}`},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			c := textOf(json.RawMessage(tt.value))
			if c.GetIsNull() != tt.null || c.GetText() != tt.want {
				t.Errorf("got %q (null %v)", c.GetText(), c.GetIsNull())
			}
		})
	}
	values := []json.RawMessage{json.RawMessage(`"a"`), json.RawMessage(`"b"`)}
	if got := valuesOf(values).GetText(); got != `["a","b"]` {
		t.Errorf("several values = %q", got)
	}
	if got := valuesOf(values[:1]).GetText(); got != "a" {
		t.Errorf("one value = %q", got)
	}
	if !valuesOf(nil).GetIsNull() {
		t.Error("no value is not NULL")
	}
}

func TestToken(t *testing.T) {
	want := token{PIT: "pit-id", After: []json.RawMessage{json.RawMessage(`10075`), json.RawMessage(`"x"`)}}
	got, ok := tokenOf(want.String())
	if !ok || got.PIT != want.PIT || len(got.After) != 2 || string(got.After[1]) != `"x"` {
		t.Errorf("round trip = %+v, %v", got, ok)
	}
	for _, s := range []string{"", "not a token", base64.RawURLEncoding.EncodeToString([]byte(`{"pit":""}`))} {
		if _, ok := tokenOf(s); ok {
			t.Errorf("%q was read", s)
		}
	}
}

func TestFields(t *testing.T) {
	var m mapping
	err := json.Unmarshal([]byte(`{"properties":{
		"z":{"type":"keyword"},"bio":{"type":"text","fields":{"raw":{"type":"keyword"},"en":{"type":"text"}}},
		"a":{"properties":{"b":{"type":"long"}}},"n":{"type":"nested","properties":{"k":{"type":"keyword"}}},
		"u":{"type":"unsigned_long"}},
		"runtime":{"r":{"type":"long"}}}`), &m)
	if err != nil {
		t.Fatal(err)
	}
	fields := merged([]mapping{m})
	got := names(fields)
	if got, want := got, []string{"a", "a.b", "bio", "n", "n.k", "r", "u", "z"}; !slices.Equal(got, want) {
		t.Errorf("fields = %v, want %v", got, want)
	}
	es, os := &DB{}, &DB{}
	os.info.Engine = dbselectv1.Engine_ENGINE_OPENSEARCH
	if got, want := names(es.columns(fields)), []string{"a.b", "bio", "r", "u", "z"}; !slices.Equal(got, want) {
		t.Errorf("Elasticsearch's columns = %v, want %v", got, want)
	}
	if got, want := names(os.columns(fields)), []string{"a", "bio", "n", "r", "z"}; !slices.Equal(got, want) {
		t.Errorf("OpenSearch's columns = %v, want %v", got, want)
	}
	for _, f := range fields {
		if f.name == "bio" && (f.keyword != "bio.raw" || len(f.multi) != 2) {
			t.Errorf("bio = %+v", f)
		}
	}
}

func TestTreeOf(t *testing.T) {
	text := "LimitExec[3]\n\\_ProjectExec[id{f}#1]\n  \\_EsQueryExec[people,{\n  \"query\" : {\n    \"range\" : { \"age\" : { \"gt\" : \"a]}\" } }\n  },\n  \"aggregations\" : { \"g\" : { \"terms\" : { \"field\" : \"g\" } } }\n}]"
	root := treeOf(text)
	if root.GetOperation() != "LimitExec" || root.GetDetail() != "3" || len(root.GetChildren()) != 1 {
		t.Fatalf("root = %v", root)
	}
	search := root.GetChildren()[0].GetChildren()[0]
	if search.GetOperation() != "EsQueryExec" || search.GetRelation() != "people" || len(search.GetChildren()) != 1 {
		t.Fatalf("search = %v", search)
	}
	if p := search.GetProperties()[0]; p.GetName() != "query" || p.GetValue() != `{"range":{"age":{"gt":"a]}"}}}` {
		t.Errorf("query = %v", p)
	}
	if got := unprefixed("line 1:34: Unknown column [x]"); got != "line 1:8: Unknown column [x]" {
		t.Errorf("unprefixed = %q", got)
	}
}
