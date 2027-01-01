package jsonfile

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSkip(t *testing.T) {
	for name, c := range map[string]struct {
		text string
		end  int
		kind Kind
		err  string
	}{
		"object":           {`{"a":[1,{"b":null}]} x`, 20, Object, ""},
		"empty":            {`{ } `, 3, Object, ""},
		"number":           {`-12.50e+3,`, 9, Number, ""},
		"text":             {` "a\"b\u00e9" `, 13, String, ""},
		"short text":       {`"abc`, 0, 0, ErrShort.Error()},
		"short object":     {`{"a":1`, 0, 0, ErrShort.Error()},
		"short word":       {`tru`, 0, 0, ErrShort.Error()},
		"leading zero":     {`01`, 0, 0, `'1' where the end of a number belongs`},
		"single quotes":    {`{'a':1}`, 0, 0, `'\'' where a name in quotes belongs`},
		"no comma":         {`[1 2]`, 0, 0, `'2' where a comma or ] belongs`},
		"no such escape":   {`"\x"`, 0, 0, `a text holds \x, which is no escape`},
		"line break":       {"\"a\nb\"", 0, 0, "a text is not closed on its line"},
		"NaN":              {`NaN`, 0, 0, `'N' where a value belongs`},
		"too deep":         {strings.Repeat("[", deepest+1), 0, 0, errDeep.Error()},
		"as deep as it is": {strings.Repeat("[", deepest) + strings.Repeat("]", deepest), 2 * deepest, Array, ""},
	} {
		t.Run(name, func(t *testing.T) {
			end, kind, err := Skip([]byte(c.text), 0)
			if c.err != "" {
				if err == nil || err.Error() != c.err {
					t.Fatalf("%v, want %q", err, c.err)
				}
				return
			}
			if err != nil || end != c.end || kind != c.kind {
				t.Errorf("%d, %v, %v; want %d, %v", end, kind, err, c.end, c.kind)
			}
		})
	}
}

// FuzzSkip holds that what is read as JSON is what the standard library takes for it, with the same text and the same
// value once its white space is gone.
func FuzzSkip(f *testing.F) {
	for _, seed := range []string{`{"a":[1,2.5e-3,"x\u00e9\ud83d\ude00\n"],"b":{"c":null}}`, `[true,false]`, `"\ud800"`, "\"\xff\"", `-0`, `1e5`, ` [ ] `} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		end, kind, err := Skip(raw, 0)
		whole := err == nil && Space(raw, end) == len(raw)
		if errors.Is(err, errDeep) {
			return
		}
		if valid := json.Valid(raw); whole != valid {
			t.Fatalf("%q: read %v (%v), valid %v", raw, whole, err, valid)
		}
		if !whole {
			return
		}
		value := raw[Space(raw, 0):end]
		if kind == String {
			var want string
			if err := json.Unmarshal(value, &want); err != nil {
				t.Fatal(err)
			}
			got, ok := AppendText(nil, value)
			if ok && string(got) != want || !utf8.Valid(got) {
				t.Fatalf("%q reads as %q, want %q", value, got, want)
			}
		}
		var want bytes.Buffer
		if err := json.Compact(&want, value); err != nil {
			t.Fatal(err)
		}
		if got := AppendCompact(nil, value); !bytes.Equal(got, want.Bytes()) {
			t.Fatalf("%q is %q, want %q", value, got, want.Bytes())
		}
		if kind == Object {
			n := 0
			if at, err := Members(raw, Space(raw, 0), func(Member) { n++ }); err != nil || at != end {
				t.Fatalf("%q: its members end at %d, not %d: %v", raw, at, end, err)
			}
		}
		// Cut anywhere, it is short or broken, never whole, but for a number.
		if kind != Number && len(value) > 1 {
			if _, _, err := Skip(value[:len(value)-1], 0); !errors.Is(err, ErrShort) {
				t.Fatalf("%q cut: %v", value, err)
			}
		}
	})
}

func TestArrays(t *testing.T) {
	text := `{"meta":{"tags":["a","b"],"n":1},"da\u0074a":{"items":[{"id":1,"in":[1]},{"id":2},7],"none":[]},"paging":[[1],[2]]} `
	got, ended, err := Arrays(strings.NewReader(text), 1<<20)
	if err != nil || !ended {
		t.Fatal(ended, err)
	}
	want := []Inside{
		{Path: "meta.tags", Elements: 2, Ended: true}, {Path: "data.items", Elements: 3, Objects: 2, Ended: true},
		{Path: "data.none", Ended: true}, {Path: "paging", Elements: 2, Ended: true},
	}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, a := range got {
		if text[a.Start-1] != '[' {
			t.Errorf("%s begins at %d", a.Path, a.Start)
		}
		if a.Start = 0; a != want[i] {
			t.Errorf("%+v, want %+v", a, want[i])
		}
	}
	short, ended, err := Arrays(strings.NewReader(text), 60)
	if err != nil || ended || len(short) != 2 || short[1].Elements != 1 || short[1].Ended || !short[0].Ended {
		t.Errorf("%+v, %t, %v", short, ended, err)
	}
}
