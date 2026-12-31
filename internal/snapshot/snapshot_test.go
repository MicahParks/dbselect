package snapshot

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kept is a file of each engine as the format's first version wrote it. None is ever changed or deleted: each
// version of the app reads the files of every version before it.
func kept(t testing.TB) map[string][]byte {
	t.Helper()
	paths, err := filepath.Glob("testdata/format-*/*" + Extension)
	if err != nil || len(paths) == 0 {
		t.Fatalf("no kept file: %v", err)
	}
	out := map[string][]byte{}
	for _, path := range paths {
		text, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(path)] = text
	}
	return out
}

func TestKeptFiles(t *testing.T) {
	files := kept(t)
	for _, engine := range []string{"postgresql", "mysql", "mariadb", "sqlite", "sqlserver", "oracle"} {
		if files["testdata/format-1/"+engine+Extension] == nil {
			t.Errorf("no file of %s is kept", engine)
		}
	}
	for path, text := range files {
		t.Run(path, func(t *testing.T) {
			f, err := Decode(text)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.Tables) == 0 || len(f.Views) == 0 {
				t.Errorf("read %d tables and %d views", len(f.Tables), len(f.Views))
			}
			if !strings.HasPrefix(path, "testdata/format-1/") {
				return
			}
			again, err := Encode(f)
			if err != nil || !bytes.Equal(again, text) {
				t.Errorf("written again, %v:\n%s", err, again)
			}
		})
	}
}

func sample() *File {
	return &File{
		Engine: "postgresql", ServerVersion: "19.1", Schema: "public", Taken: time.Date(2026, 12, 31, 12, 0, 0, 5, time.UTC), SavedBy: "1.2.0",
		Tables: []Relation{
			{Name: "b", Kind: "table", Columns: []Column{{Name: "z", Type: "integer"}, {Name: "a", Type: "text", Nullable: true, Default: "'<é\u2028\x00\\\"'"}},
				Constraints: []Constraint{{Name: "x", Kind: "check", Check: "z > 0"}, {Name: "b_pkey", Kind: "primary_key", Columns: []string{"z"}}},
				Indexes:     []Index{{Name: "i2"}, {Name: "i1", Unique: true}}},
			{Name: "a", Kind: "table", Comment: "one\ntwo\r\n"},
		},
		Views: []Relation{{Name: "v", Kind: "view", Query: "SELECT 1\n  FROM a"}},
	}
}

func TestEncode(t *testing.T) {
	text, err := Encode(sample())
	if err != nil {
		t.Fatal(err)
	}
	// The order is the format's, whatever order the objects come in; the columns keep the table's.
	order := []string{`"dbselect_schema_snapshot": 1`, `"engine"`, `"taken": "2026-12-31T12:00:00Z"`, `"name": "a"`, `"one"`, `"two\r"`, `"name": "b"`, `"name": "z"`, `"name": "a"`,
		`"name": "b_pkey"`, `"name": "x"`, `"name": "i1"`, `"name": "i2"`, `"query": [`, `"SELECT 1"`, `"  FROM a"`}
	at := 0
	for _, want := range order {
		i := strings.Index(string(text[at:]), want)
		if i < 0 {
			t.Fatalf("no %s after byte %d of:\n%s", want, at, text)
		}
		at += i + len(want)
	}
	f, err := Decode(text)
	if err != nil {
		t.Fatal(err)
	}
	if !Same(f, sample()) {
		t.Errorf("read %+v", f)
	}
	later := sample()
	later.Taken, later.SavedBy = time.Now(), "9.0.0"
	if !Same(later, sample()) {
		t.Error("a later date makes another structure")
	}
	later.Tables[0].Columns[0].Nullable = true
	if Same(later, sample()) {
		t.Error("a column that takes NULL is the same structure")
	}
}

func TestDecode(t *testing.T) {
	text, err := Encode(sample())
	if err != nil {
		t.Fatal(err)
	}
	whole := string(text)
	replace := func(old, new string) string {
		if !strings.Contains(whole, old) {
			t.Fatalf("no %s in the file", old)
		}
		return strings.Replace(whole, old, new, 1)
	}
	for name, tt := range map[string]struct {
		text, want string
		line       int
		newer      bool
	}{
		"empty":               {text: "", want: "cut short"},
		"other JSON":          {text: `{"tables": []}`, want: "not a schema snapshot"},
		"a list":              {text: `[]`, want: "another kind", line: 1},
		"not JSON":            {text: "Table users {\n}", want: "invalid", line: 1},
		"cut in half":         {text: whole[:len(whole)/2], want: "cut short"},
		"cut at the end":      {text: strings.TrimSpace(whole)[:len(strings.TrimSpace(whole))-1], want: "cut short"},
		"two files":           {text: whole + whole, want: "after"},
		"newer":               {text: replace(`"dbselect_schema_snapshot": 1`, `"dbselect_schema_snapshot": 3, "grants": []`), want: "format 3, and this version reads up to format 1", newer: true},
		"format 0":            {text: replace(`"dbselect_schema_snapshot": 1`, `"dbselect_schema_snapshot": 0`), want: "no format 0"},
		"unknown key":         {text: replace(`"nullable": true`, `"nulable": true`), want: "unknown key nulable", line: 1 + strings.Count(whole[:strings.Index(whole, `"nullable"`)], "\n")},
		"key in another case": {text: replace(`"engine"`, `"Engine"`), want: "unknown key Engine", line: 3},
		"key twice":           {text: replace(`"engine": "postgresql",`, `"engine": "postgresql", "engine": "mysql",`), want: "the key engine is given twice", line: 3},
		"another type":        {text: replace(`"nullable": true`, `"nullable": "yes"`), want: "nullable", line: 1 + strings.Count(whole[:strings.Index(whole, `"nullable"`)], "\n")},
		"text of numbers":     {text: replace(`"SELECT 1"`, `7`), want: "text is a string"},
		"unknown kind":        {text: replace(`"kind": "view"`, `"kind": "synonym"`), want: `"synonym"`},
		"table twice":         {text: replace(`"name": "a"`, `"name": "b"`), want: "a table b is in it twice"},
		"no name":             {text: replace(`"name": "v"`, `"name": ""`), want: "a view has no name"},
		"no schema":           {text: replace(`"schema": "public"`, `"schema": ""`), want: "schema"},
		"not UTF-8":           {text: whole + "\xff", want: "UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := Decode([]byte(tt.text))
			var refused *Error
			if !errors.As(err, &refused) || f != nil {
				t.Fatalf("got %v, %v", f, err)
			}
			if !strings.Contains(refused.Message, tt.want) || refused.Newer != tt.newer || tt.line > 0 && refused.Line != tt.line {
				t.Errorf("got line %d, newer %v, %q; want line %d, %q", refused.Line, refused.Newer, refused.Message, tt.line, tt.want)
			}
		})
	}
	if _, err := Decode(make([]byte, MaxSize+1)); err == nil || !strings.Contains(err.Error(), "larger than 64 MB") {
		t.Errorf("too large: %v", err)
	}
}

// FuzzDecode holds any text to being refused with an *Error or read as a snapshot, which is then written and read to
// the same bytes.
func FuzzDecode(f *testing.F) {
	for _, text := range kept(f) {
		f.Add(text)
		f.Add(text[:len(text)/2])
	}
	if text, err := Encode(sample()); err == nil {
		f.Add(text)
	}
	f.Fuzz(func(t *testing.T, text []byte) {
		file, err := Decode(text)
		if err != nil {
			var refused *Error
			if file != nil || !errors.As(err, &refused) || refused.Message == "" {
				t.Fatalf("got %v, %v", file, err)
			}
			return
		}
		once, err := Encode(file)
		if err != nil {
			t.Fatal(err)
		}
		again, err := Decode(once)
		if err != nil {
			t.Fatalf("%v in:\n%s", err, once)
		}
		if twice, err := Encode(again); err != nil || !bytes.Equal(once, twice) {
			t.Fatalf("written twice, %v:\n%s\n%s", err, once, twice)
		}
	})
}
