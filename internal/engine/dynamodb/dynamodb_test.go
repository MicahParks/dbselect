package dynamodb

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

func TestDeclaration(t *testing.T) {
	enginetest.Declares(t, Driver{}, (*DB)(nil))
}

func TestTargetOf(t *testing.T) {
	tests := map[string]struct {
		params   engine.Params
		want     target
		endpoint string
		err      error
	}{
		"fields, AWS's endpoint": {
			params: engine.Params{Username: "AKIA", Password: "s", AWS: &engine.AWS{Region: "eu-west-1"}},
			want:   target{region: "eu-west-1", keyID: "AKIA", secret: "s", port: DefaultPort},
		},
		"fields, DynamoDB Local over http": {
			params:   engine.Params{Host: "localhost", Port: 8002, TLSMode: "disable", Username: "k", Password: "s", AWS: &engine.AWS{Region: "us-east-1"}},
			want:     target{region: "us-east-1", host: "localhost", port: 8002, plain: true, keyID: "k", secret: "s"},
			endpoint: "http://localhost:8002",
		},
		"a profile": {
			params: engine.Params{AWS: &engine.AWS{Profile: "work"}},
			want:   target{profile: "work", port: DefaultPort},
		},
		"a URL with a session token": {
			params:   engine.Params{URL: "dynamodb://AKIA:s%2Fx@vpce.example:443?region=us-west-2&sessionToken=tok"},
			want:     target{region: "us-west-2", host: "vpce.example", port: 443, keyID: "AKIA", secret: "s/x", sessionToken: "tok"},
			endpoint: "https://vpce.example:443",
		},
		"a URL without a host": {
			params: engine.Params{URL: "dynamodb://?region=us-east-1&profile=work"},
			want:   target{region: "us-east-1", profile: "work", port: DefaultPort},
		},
		"another scheme":                {params: engine.Params{URL: "postgres://x"}, err: errSettings},
		"a URL's database":              {params: engine.Params{URL: "dynamodb://localhost/x"}, err: errSettings},
		"a URL's unknown parameter":     {params: engine.Params{URL: "dynamodb://localhost?regoin=x"}, err: errSettings},
		"another TLS mode":              {params: engine.Params{Host: "h", TLSMode: "require"}, err: errSettings},
		"a key and a profile":           {params: engine.Params{Username: "k", AWS: &engine.AWS{Profile: "p"}}, err: errSettings},
		"a secret without its ID":       {params: engine.Params{Password: "s"}, err: errSettings},
		"a port without a host":         {params: engine.Params{Port: 8000}, err: errSettings},
		"http to AWS's endpoint":        {params: engine.Params{TLSMode: "disable"}, err: errSettings},
		"a session token without an ID": {params: engine.Params{AWS: &engine.AWS{SessionToken: "t"}}, err: errSettings},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := targetOf(tc.params)
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if tc.err != nil {
				return
			}
			if got != tc.want {
				t.Errorf("target = %+v, want %+v", got, tc.want)
			}
			if got.endpoint() != tc.endpoint {
				t.Errorf("endpoint = %q, want %q", got.endpoint(), tc.endpoint)
			}
		})
	}
}

func TestOpenRefuses(t *testing.T) {
	tests := map[string]struct {
		params engine.Params
		want   error
	}{
		"a read-only session": {params: engine.Params{ReadOnly: true}, want: engine.ErrUnsupported},
		"a tunnel to AWS":     {params: engine.Params{AWS: &engine.AWS{Region: "us-east-1"}, SSH: &sshtunnel.Params{Host: "bastion"}}, want: errSettings},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := (Driver{}).Open(t.Context(), tc.params); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestReaches(t *testing.T) {
	local := target{host: "localhost"}
	aws := target{}
	tests := map[string]struct {
		target target
		host   string
		want   bool
	}{
		"the region's DynamoDB":     {aws, "dynamodb.us-east-1.amazonaws.com", true},
		"DynamoDB in China":         {aws, "dynamodb.cn-north-1.amazonaws.com.cn", true},
		"DynamoDB's dual stack":     {aws, "dynamodb.us-east-1.api.aws", true},
		"STS for an assumed role":   {aws, "sts.us-east-1.amazonaws.com", true},
		"STS's global endpoint":     {aws, "sts.amazonaws.com", true},
		"an SSO portal":             {aws, "portal.sso.eu-west-1.amazonaws.com", true},
		"SSO's token refresh":       {aws, "oidc.eu-west-1.amazonaws.com", true},
		"the endpoint named":        {local, "LOCALHOST", true},
		"the instance metadata":     {aws, "169.254.169.254", false},
		"a container's credentials": {aws, "169.254.170.2", false},
		"another AWS service":       {aws, "s3.us-east-1.amazonaws.com", false},
		"a look-alike":              {aws, "dynamodb.us-east-1.amazonaws.com.example.org", false},
		"a prefix look-alike":       {aws, "dynamodbx.us-east-1.amazonaws.com", false},
		"AWS's own beside one":      {local, "dynamodb.us-east-1.amazonaws.com", true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := tc.target.reaches(tc.host); got != tc.want {
				t.Errorf("reaches(%q) = %v, want %v", tc.host, got, tc.want)
			}
		})
	}
}

func text(s string) *dbselectv1.Cell {
	return dbselectv1.Cell_builder{Text: proto.String(s)}.Build()
}

func TestValues(t *testing.T) {
	tests := map[string]struct {
		value   types.AttributeValue
		kinds   []string
		cell    string
		literal string
	}{
		"a string":                {&types.AttributeValueMemberS{Value: "it's"}, []string{kindS}, "it's", "'it''s'"},
		"a number":                {&types.AttributeValueMemberN{Value: "12345678901234567890.5"}, []string{kindN}, "12345678901234567890.5", "12345678901234567890.5"},
		"a binary":                {&types.AttributeValueMemberB{Value: []byte{0xde, 0xad}}, []string{kindB}, "3q0=", "?/* binary 3q0= */"},
		"a boolean":               {&types.AttributeValueMemberBOOL{Value: true}, []string{kindBool}, "true", "true"},
		"a list":                  {&types.AttributeValueMemberL{Value: []types.AttributeValue{&types.AttributeValueMemberN{Value: "1"}, &types.AttributeValueMemberS{Value: "a"}}}, []string{kindL}, `[1,"a"]`, "[1, 'a']"},
		"a map":                   {&types.AttributeValueMemberM{Value: map[string]types.AttributeValue{"b": &types.AttributeValueMemberBOOL{}, "a": &types.AttributeValueMemberNULL{Value: true}}}, []string{kindM}, `{"a":null,"b":false}`, "{'a': NULL, 'b': false}"},
		"a string set":            {&types.AttributeValueMemberSS{Value: []string{"x", "y"}}, []string{kindSS}, `["x","y"]`, "<<'x', 'y'>>"},
		"a number set":            {&types.AttributeValueMemberNS{Value: []string{"1", "2.5"}}, []string{kindNS}, `[1,2.5]`, "<<1, 2.5>>"},
		"a binary set":            {&types.AttributeValueMemberBS{Value: [][]byte{{1}}}, []string{kindBS}, `["AQ=="]`, "<<?/* binary AQ== */>>"},
		"a mixed column's number": {&types.AttributeValueMemberN{Value: "7"}, []string{kindN, kindS}, "7", "7"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			cell := cellOf(tc.value)
			if cell.GetText() != tc.cell {
				t.Errorf("cell = %q, want %q", cell.GetText(), tc.cell)
			}
			back, err := valueOf(tc.kinds, cell)
			if err != nil {
				t.Fatal(err)
			}
			if string(wire(back)) != string(wire(tc.value)) {
				t.Errorf("read back as %s, want %s", wire(back), wire(tc.value))
			}
			again, err := unwire(wire(tc.value))
			if err != nil || string(wire(again)) != string(wire(tc.value)) {
				t.Errorf("unwire = %s, %v", wire(again), err)
			}
			if got := literal(tc.value); got != tc.literal {
				t.Errorf("literal = %q, want %q", got, tc.literal)
			}
		})
	}
	if !cellOf(nil).GetAbsent() {
		t.Error("a missing attribute is not absent")
	}
	if v, err := valueOf([]string{kindS}, absentCell); v != nil || err != nil {
		t.Errorf("an absent cell reads as %v, %v", v, err)
	}
}

func TestValueRefused(t *testing.T) {
	tests := map[string]struct {
		kinds []string
		text  string
	}{
		"a number":            {[]string{kindN}, "12abc"},
		"a binary":            {[]string{kindB}, "not base64!"},
		"a boolean":           {[]string{kindBool}, "yes"},
		"a map":               {[]string{kindM}, "[1]"},
		"a list":              {[]string{kindL}, "{}"},
		"a string set":        {[]string{kindSS}, "[1]"},
		"an empty set":        {[]string{kindNS}, "[]"},
		"two JSON values":     {[]string{kindM}, "{} {}"},
		"a number set's text": {[]string{kindNS}, `["1"]`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := valueOf(tc.kinds, text(tc.text)); !errors.Is(err, errInvalid) {
				t.Errorf("err = %v, want errInvalid", err)
			}
		})
	}
}

func TestProjection(t *testing.T) {
	tests := map[string]struct {
		statement string
		names     []string
		from      string
	}{
		"names in order":        {`SELECT "b", a, "c""d" FROM "t"`, []string{"b", "a", `c"d`}, "t"},
		"a star":                {`select * from items where x = 1`, nil, "items"},
		"a path":                {`SELECT a.b, c FROM t`, nil, "t"},
		"a function":            {`SELECT size(a) FROM t`, nil, "t"},
		"comments":              {"-- why\nSELECT /* x */ a FROM t", []string{"a"}, "t"},
		"an index":              {`SELECT a FROM "t"."byDate"`, []string{"a"}, "t"},
		"not a select":          {`UPDATE t SET a = 1`, nil, ""},
		"a string holding FROM": {`SELECT a FROM t WHERE b = 'FROM'`, []string{"a"}, "t"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			names, from := projection(tc.statement)
			if !slices.Equal(names, tc.names) || from != tc.from {
				t.Errorf("projection = %q from %q, want %q from %q", names, from, tc.names, tc.from)
			}
		})
	}
}

func TestCursor(t *testing.T) {
	c := cursor{Hash: "abc", Next: "token/+=", Limit: 40, Skip: 3}
	got, ok := cursorOf(c.token(), "abc")
	if !ok || got != c {
		t.Errorf("cursorOf = %+v, %v; want %+v", got, ok, c)
	}
	if _, ok := cursorOf(c.token(), "other"); ok {
		t.Error("another browse's token was taken")
	}
	if _, ok := cursorOf("not a token", "abc"); ok {
		t.Error("a token that is not one was taken")
	}
}

func TestSortItems(t *testing.T) {
	item := func(v types.AttributeValue) map[string]types.AttributeValue {
		if v == nil {
			return map[string]types.AttributeValue{}
		}
		return map[string]types.AttributeValue{"a": v}
	}
	items := []map[string]types.AttributeValue{
		item(&types.AttributeValueMemberN{Value: "10"}),
		item(nil),
		item(&types.AttributeValueMemberN{Value: "9"}),
		item(&types.AttributeValueMemberN{Value: "-1.5"}),
	}
	sortItems(items, []*dbselectv1.SortKey{dbselectv1.SortKey_builder{Column: proto.String("a")}.Build()})
	var got []string
	for _, i := range items {
		got = append(got, cellOf(i["a"]).GetText())
	}
	if want := []string{"-1.5", "9", "10", ""}; !slices.Equal(got, want) {
		t.Errorf("sorted = %q, want %q", got, want)
	}
}

func TestReadOnlyLoginScript(t *testing.T) {
	d := &DB{info: engine.Info{Database: "eu-west-1"}}
	script, err := d.ReadOnlyLoginScript(t.Context(), engine.Login{Username: "dbselect_ai", Password: "unused"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"aws iam create-user --user-name dbselect_ai", "arn:aws:dynamodb:eu-west-1:*:table/*", "dynamodb:PartiQLSelect"} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	var p policy
	if err := json.Unmarshal([]byte(script[strings.Index(script, "{"):]), &p); err != nil {
		t.Fatalf("the policy is not JSON: %v", err)
	}
	for _, s := range p.Statement {
		for _, action := range strings.Fields(strings.NewReplacer("[", " ", "]", " ", ",", " ", `"`, " ").Replace(jsonText(t, s.Action))) {
			if !slices.Contains(readActions, action) {
				t.Errorf("the policy allows %s, which is not a read", action)
			}
		}
	}
	if _, err := d.ReadOnlyLoginScript(t.Context(), engine.Login{Username: "two words"}); !errors.Is(err, errInvalid) {
		t.Errorf("a name IAM refuses: err = %v", err)
	}
}

func jsonText(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
