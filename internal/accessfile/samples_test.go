package accessfile

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode/utf16"
)

// samplesVar names a folder of Access files, samples, and one of what Jackcess read in each, out: a line a cell's row,
// as facts writes them. passwords.txt has the name of each file that has a password, a tab, and the password.
const samplesVar = "DBSELECT_ACCESS_SAMPLES"

// TestSamples reads files as Jackcess does, every cell of every table.
func TestSamples(t *testing.T) {
	root := os.Getenv(samplesVar)
	if root == "" {
		t.Skip(samplesVar + " is not set")
	}
	passwords := map[string]string{}
	if f, err := os.Open(filepath.Join(root, "samples", "passwords.txt")); err == nil {
		for s := bufio.NewScanner(f); s.Scan(); {
			name, password, _ := strings.Cut(s.Text(), "\t")
			passwords[name] = password
		}
		_ = f.Close()
	}
	files, err := os.ReadDir(filepath.Join(root, "samples"))
	if err != nil {
		t.Fatal(err)
	}
	same, own, off, partly, refused := 0, 0, 0, 0, map[string]int{}
	for _, e := range files {
		name := e.Name()
		if name == "passwords.txt" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join(root, "out", name+".txt"))
			if err != nil {
				t.Fatal(err)
			}
			want := tableFacts(string(b))
			f, err := Open(t.Context(), filepath.Join(root, "samples", name), passwords[name])
			if err != nil {
				refused[err.Error()]++
				t.Logf("refused: %v", err)
				if !strings.Contains(string(b), "FILEERR") && passwords[name] != "" {
					t.Errorf("Jackcess opens it")
				}
				return
			}
			defer func() { _ = f.Close() }()
			for _, p := range f.Problems {
				t.Errorf("problem: %s", p)
			}
			got, problems := f.facts(t.Context(), t)
			for _, p := range problems {
				t.Log(p)
			}
			for table, text := range want {
				seen, raw := got[table], strings.Contains(text, rawValue)
				if raw {
					seen, text = ofUnknownType.ReplaceAllLiteralString(seen, rawValue), unsupported.ReplaceAllLiteralString(strings.ReplaceAll(text, " UNSUPPORTED\n", " MULTI_VALUE\n"), rawValue)
				}
				if seen == text {
					switch {
					case raw:
						partly++
					case table != "queries":
						if same++; !strings.HasPrefix(table, `"sys:`) {
							own++
						}
					}
					continue
				}
				off++
				t.Errorf("%s differs: %s", table, firstDifference(seen, text))
			}
			for table := range got {
				if _, ok := want[table]; !ok {
					t.Errorf("Jackcess has no table %s", table)
				}
			}
		})
	}
	t.Logf("%d tables the same, %d of them the customer's, %d more but for columns of an unknown type, %d not, files refused: %v", same, own, partly, off, refused)
}

// rawValue is what Jackcess gives of a value whose type it does not know, which this package refuses.
const rawValue = "?com.healthmarketscience.jackcess.impl.ColumnImpl$RawData"

var ofUnknownType = regexp.MustCompile(`bad the column \S+ is of a type of Access's that dbSelect does not know \(\d+\)`)

var unsupported = regexp.MustCompile(`\?UnsupportedValue\(.*\}`)

// calculatedScale is what Jackcess assumes of a calculated number, whose own bytes say it.
var calculatedScale = regexp.MustCompile(` p=\d+ s=\d+`)

func firstDifference(got, want string) string {
	g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
	for i := range max(len(g), len(w)) {
		a, b := "nothing", "nothing"
		if i < len(g) {
			a = g[i]
		}
		if i < len(w) {
			b = w[i]
		}
		if a != b {
			at := 0
			for at < min(len(a), len(b)) && a[at] == b[at] {
				at++
			}
			cut := func(s string) string { return s[max(0, at-40):min(len(s), at+160)] }
			return fmt.Sprintf("line %d, byte %d:\n got %s\nwant %s", i, at, cut(a), cut(b))
		}
	}
	return "nothing"
}

// tableFacts cuts what is known of a file by its tables, and leaves out what this package does not say.
func tableFacts(text string) map[string]string {
	built := map[string]*strings.Builder{}
	add := func(name, text string) {
		if built[name] == nil {
			built[name] = &strings.Builder{}
		}
		built[name].WriteString(text)
	}
	name := ""
	var queries []string
	apart := false
	for line := range strings.Lines(text) {
		if strings.HasPrefix(line, "TABLE ") {
			name = strings.TrimSpace(strings.TrimPrefix(line, "TABLE "))
			add(name, "")
			continue
		}
		if line[0] != ' ' {
			if name = ""; strings.HasPrefix(line, "QUERY ") {
				if !strings.HasPrefix(line, `QUERY "~`) {
					queries = append(queries, line)
				}
			}
			continue
		}
		if name == "" || strings.HasPrefix(name, `"sys:`) && (strings.HasPrefix(line, "  ") || strings.HasPrefix(line, " COMPLEX")) {
			continue
		}
		// What Access says of a column whose values are apart is with those, and not read.
		if strings.HasPrefix(line, " COLUMN") {
			apart = strings.Contains(line, " COMPLEX_TYPE ")
		}
		if apart && strings.HasPrefix(line, "  PROP") {
			continue
		}
		if strings.HasPrefix(line, " COLUMN") && strings.HasSuffix(line, " calc\n") {
			line = calculatedScale.ReplaceAllString(line, "")
		}
		// Microsoft Money writes a day past Access's last one for no day at all.
		add(name, strings.ReplaceAll(line, "w10000-02-28 00:00:00.000000000", "bad "+errNoDate.Error()))
	}
	slices.Sort(queries)
	add("queries", strings.Join(queries, ""))
	out := map[string]string{}
	for name, b := range built {
		out[name] = b.String()
	}
	return out
}

var jackcessTypes = map[Type]string{
	Boolean: "BOOLEAN", Byte: "BYTE", Integer: "INT", Long: "LONG", Currency: "MONEY", Single: "FLOAT", Double: "DOUBLE", DateTime: "SHORT_DATE_TIME",
	Binary: "BINARY", ShortText: "TEXT", OLE: "OLE", LongText: "MEMO", GUID: "GUID", Decimal: "NUMERIC", BigBinary: "BIG_BINARY", Complex: "COMPLEX_TYPE",
	BigInteger: "BIG_INT", DateTimeExtended: "EXT_DATE_TIME",
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, c := range utf16.Encode([]rune(s)) {
		switch {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(byte(c))
		case c < 0x20 || c > 0x7e:
			fmt.Fprintf(&b, "\\u%04x", c)
		default:
			b.WriteByte(byte(c))
		}
	}
	return b.String() + `"`
}

func binary16(b []byte) string {
	if len(b) > 512 {
		return fmt.Sprintf("#%d:%x", len(b), sha256.Sum256(b))
	}
	return fmt.Sprintf("x%x", b)
}

func fact(c *Column, v Value) string {
	switch v.Kind {
	case Null:
		return "-"
	case Whole:
		switch c.Type {
		case Boolean:
			return []string{"f", "t"}[v.Whole]
		case Complex:
			return fmt.Sprintf("c%d", v.Whole)
		}
		return fmt.Sprintf("i%d", v.Whole)
	case Real:
		if c.Type == Single {
			return fmt.Sprintf("f%x", math.Float32bits(float32(v.Real)))
		}
		return fmt.Sprintf("d%x", math.Float64bits(v.Real))
	case Number:
		return "n" + string(v.Bytes)
	case Text:
		if c.Type == GUID {
			return quote("{" + strings.ToUpper(string(v.Bytes)) + "}")
		}
		return quote(string(v.Bytes))
	case Bytes:
		return binary16(v.Bytes)
	case Moment:
		text := string(v.Bytes)
		if len(text) < 10 || text[4] != '-' {
			text = "1899-12-30 " + text
		}
		whole, part, _ := strings.Cut(text, ".")
		return "w" + whole + "." + (part + "000000000")[:9]
	}
	return "bad " + v.Err.Error()
}

func (f *File) facts(ctx context.Context, tb testing.TB) (map[string]string, []string) {
	out := map[string]string{}
	var problems []string
	objects, err := f.objects(ctx)
	if err != nil {
		tb.Fatal(err)
	}
	children := map[*Table]map[int]*Table{}
	for _, t := range f.Tables {
		if t.Of != nil {
			if children[t.Of] == nil {
				children[t.Of] = map[int]*Table{}
			}
			children[t.Of][t.OfColumn] = t
		}
	}
	one := func(label string, t *Table) {
		var b strings.Builder
		for _, c := range t.Columns {
			kind := jackcessTypes[c.Type]
			if kind == "" {
				kind = "UNSUPPORTED_VARLEN"
				if c.fixed {
					kind = "UNSUPPORTED_FIXEDLEN"
				}
				problems = append(problems, fmt.Sprintf("%s.%s is of type %d", label, c.Name, c.Type))
			}
			fmt.Fprintf(&b, " COLUMN %s %s len=%d", quote(c.Name), kind, int16(c.stored))
			if c.Type == Decimal && !c.Calculated {
				fmt.Fprintf(&b, " p=%d s=%d", c.Precision, c.Scale)
			}
			if c.Auto {
				b.WriteString(" auto")
			}
			if c.Calculated {
				b.WriteString(" calc")
			}
			if c.Hyperlink {
				b.WriteString(" link")
			}
			b.WriteString("\n")
		}
		for _, i := range t.Indexes {
			fmt.Fprintf(&b, " INDEX %s", quote(i.Name))
			for _, word := range []struct {
				is   bool
				text string
			}{{i.Primary, " pk"}, {i.Unique, " unique"}, {i.Required, " required"}, {i.IgnoresNulls, " ignorenulls"}, {i.Relationship, " fk"}} {
				if word.is {
					b.WriteString(word.text)
				}
			}
			for _, c := range i.Columns {
				way := "+"
				if c.Descending {
					way = "-"
				}
				b.WriteString(" " + quote(t.Columns[c.Column].Name) + way)
			}
			b.WriteString("\n")
		}
		rows, err := t.Rows(ctx, 0)
		if err != nil {
			out[quote(label)] = "ERR " + err.Error()
			return
		}
		n := 0
		var complex [][]Value
		for rows.Next(ctx) {
			b.WriteString(" ROW")
			var row []Value
			for i := range t.Columns {
				v := rows.Value(i)
				b.WriteString(" " + fact(&t.Columns[i], v))
				if t.Columns[i].Type == Complex {
					row = append(row, v)
				}
			}
			complex = append(complex, row)
			b.WriteString("\n")
			n++
		}
		if err := rows.Err(); err != nil {
			fmt.Fprintf(&b, " ROWERR %v\n", err)
		}
		if int64(n) != t.Count() {
			tb.Errorf("%s: %d rows read of %d counted", label, n, t.Count())
		}
		fmt.Fprintf(&b, " COUNT %d declared %d\n", n, t.Declared)
		if int64(n) != t.Declared {
			tb.Logf("%s: %d rows, and it says %d", label, n, t.Declared)
		}
		nth := 0
		for i := range t.Columns {
			if t.Columns[i].Type != Complex {
				continue
			}
			child := children[t][i]
			if child == nil {
				continue
			}
			fmt.Fprintf(&b, " COMPLEX %s %s\n", quote(t.Columns[i].Name), []string{"", "ATTACHMENT", "MULTI_VALUE", "VERSION_HISTORY", "UNSUPPORTED"}[child.Role])
			values := map[int64][]string{}
			rows, err := child.Rows(ctx, 0)
			if err != nil {
				tb.Error(err)
				return
			}
			at := map[string]int{}
			for i, c := range child.Columns {
				at[strings.ToLower(c.Name)] = i
			}
			for rows.Next(ctx) {
				of := rows.Value(child.Link).Whole
				line := fmt.Sprintf("  VALUE %d %d", of, rows.Value(0).Whole)
				order := []string{}
				switch child.Role {
				case Attachments:
					order = []string{"filename", "filetype", "fileurl", "filetimestamp", "fileflags", "filedata"}
				default:
					for i := 2; i < len(child.Columns); i++ {
						order = append(order, strings.ToLower(child.Columns[i].Name))
					}
				}
				for _, name := range order {
					text := fact(&child.Columns[at[name]], rows.Value(at[name]))
					if name == "fileflags" {
						if text = strings.TrimPrefix(text, "i"); text == "-" {
							text = "null"
						}
					}
					line += " " + text
				}
				values[of] = append(values[of], line)
			}
			if err := rows.Err(); err != nil {
				tb.Error(err)
			}
			for _, row := range complex {
				if row[nth].Kind == Null {
					continue
				}
				lines := values[row[nth].Whole]
				slices.Sort(lines)
				for _, line := range lines {
					b.WriteString(line + "\n")
				}
			}
			nth++
		}
		out[quote(label)] = b.String()
	}
	for _, t := range f.Tables {
		if t.Of == nil {
			one(t.Name, t)
			lines := strings.Split(out[quote(t.Name)], "\n")
			for i := len(t.Columns) - 1; i >= 0; i-- {
				if t.Columns[i].Type == Complex {
					continue
				}
				lines = slices.Insert(lines, i+1, propertyFacts(f, objects, t.Name, &t.Columns[i])...)
			}
			out[quote(t.Name)] = strings.Join(lines, "\n")
		}
	}
	for _, o := range objects {
		if o.kind != objectTable || o.flags&flagSystem == 0 {
			continue
		}
		t, err := f.table(o.name, o.page(), nil)
		if err != nil {
			tb.Errorf("%s: %v", o.name, err)
			continue
		}
		one("sys:"+o.name, t)
	}
	var queries []string
	kinds := map[string]string{"Pass-Through": "PASSTHROUGH", "Crosstab": "CROSS_TAB"}
	for _, q := range f.Queries {
		kind := kinds[q.Kind]
		if kind == "" {
			kind = strings.ToUpper(strings.ReplaceAll(q.Kind, " ", "_"))
		}
		queries = append(queries, "QUERY "+quote(q.Name)+" "+kind+" "+quote(q.SQL)+"\n")
		if q.Err != nil {
			tb.Errorf("query %s: %v", q.Name, q.Err)
		}
	}
	slices.Sort(queries)
	out["queries"] = strings.Join(queries, "")
	return out, problems
}

func propertyFacts(f *File, objects []object, table string, c *Column) []string {
	var out []string
	for _, o := range objects {
		if o.kind != objectTable || o.name != table || o.flags&flagSystem != 0 {
			continue
		}
		props, err := f.properties(o.props)
		if err != nil {
			return []string{err.Error()}
		}
		of := props.of(c.Name)
		for _, name := range []string{"Required", "AllowZeroLength", "DefaultValue", "ValidationRule", "ValidationText", "Description", "Expression"} {
			p, ok := of[strings.ToLower(name)]
			if !ok {
				continue
			}
			var buf []byte
			v, err := f.value(&Column{Type: p.kind}, p.b, &buf, false)
			if err != nil {
				v = Value{Kind: Bad, Err: err}
			}
			out = append(out, "  PROP "+name+" "+fact(&Column{Type: p.kind}, v))
		}
	}
	return out
}

func TestNotAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.mdb")
	for name, content := range map[string]string{"empty": "", "text": strings.Repeat("hello ", 1000), "only a head": "\x00\x01\x00\x00Standard Jet DB\x00\x01" + strings.Repeat("\x00", 40)} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(t.Context(), path, ""); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
