package csvfile

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/MicahParks/dbselect/internal/infile"
)

func write(t testing.TB, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.csv")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func open(t testing.TB, data []byte, o Options) *File {
	t.Helper()
	f, err := Open(write(t, data), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// values is a row's as JSON has them: nil where there is none.
func values(r *Row) []*string {
	out := make([]*string, r.Len())
	for i := range out {
		if v := r.Value(i); v != nil {
			out[i] = new(string(v))
		}
	}
	return out
}

func all(t testing.TB, f *File) ([][]*string, error) {
	t.Helper()
	rows, err := f.Rows(t.Context(), 0)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][]*string
	for rows.Next(t.Context()) {
		if r := rows.Row(); r.Number != int64(len(out)) {
			t.Fatalf("row %d is numbered %d", len(out), r.Number)
		}
		out = append(out, values(rows.Row()))
	}
	return out, rows.Err()
}

func text(rows [][]*string) string {
	b, _ := json.Marshal(rows)
	return string(b)
}

// noHeader is a layout of a delimiter alone, for text whose first row is a row.
func noHeader(delimiter byte) Options {
	return Options{Given: Given{Delimiter: &delimiter, Header: new(false)}}
}

// TestImportFixture holds the reader to what an import reads: frontend/app/table/import/csv.test.ts reads the same
// cases.
func TestImportFixture(t *testing.T) {
	data, err := os.ReadFile("testdata/import.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Text, Delimiter string
		Rows                  [][]*string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			got, err := all(t, open(t, []byte(c.Text), noHeader(c.Delimiter[0])))
			if err != nil || text(got) != text(c.Rows) {
				t.Errorf("read %s, %v; want %s", text(got), err, text(c.Rows))
			}
		})
	}
}

func TestEncodings(t *testing.T) {
	const sample = "名前|値\n東京|1\n\"大阪|市\"|2\n"
	utf16Of := func(s string, big bool) []byte {
		var out []byte
		for _, u := range utf16.Encode([]rune(s)) {
			if big {
				out = append(out, byte(u>>8), byte(u))
			} else {
				out = append(out, byte(u), byte(u>>8))
			}
		}
		return out
	}
	must := func(b []byte, err error) []byte {
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	japan := strings.Repeat("ポップ|ソ表|の値\nこれは|能力|です\n", 40)
	china := strings.Repeat("我们的|中国人|在这里\n他是一个|学生|不要\n", 40)
	taiwan := strings.Repeat("我們的|中國人|在這裡\n他是一個|學生|不要\n", 40)
	korea := strings.Repeat("안녕하세요|한국어|입니다\n서울|부산|대구\n", 40)
	west := strings.Repeat("café|Zürich\nnaïve|São Paulo\n", 40)
	tests := map[string]struct {
		data     []byte
		encoding Encoding
		want     string
	}{
		"UTF-8":                        {[]byte(sample), UTF8, sample},
		"UTF-8 with its mark":          {[]byte("\uFEFF" + sample), UTF8, sample},
		"UTF-16 with its mark":         {append([]byte{0xFF, 0xFE}, utf16Of(sample+"😀|3\n", false)...), UTF16LE, sample + "😀|3\n"},
		"UTF-16 big-endian":            {append([]byte{0xFE, 0xFF}, utf16Of(sample, true)...), UTF16BE, sample},
		"UTF-16 without a mark":        {utf16Of("a|b\n1|2\n3|4\n", false), UTF16LE, "a|b\n1|2\n3|4\n"},
		"Windows-1252":                 {must(charmap.Windows1252.NewEncoder().Bytes([]byte(west))), Windows1252, west},
		"Shift JIS, a pipe in a kanji": {must(japanese.ShiftJIS.NewEncoder().Bytes([]byte(japan))), ShiftJIS, japan},
		"EUC-JP":                       {must(japanese.EUCJP.NewEncoder().Bytes([]byte(japan))), EUCJP, japan},
		"GBK":                          {must(simplifiedchinese.GBK.NewEncoder().Bytes([]byte(china))), GB18030, china},
		"Big5":                         {must(traditionalchinese.Big5.NewEncoder().Bytes([]byte(taiwan))), Big5, taiwan},
		"EUC-KR":                       {must(korean.EUCKR.NewEncoder().Bytes([]byte(korea))), EUCKR, korea},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := open(t, tt.data, noHeader('|'))
			got, err := all(t, f)
			want, wantErr := all(t, open(t, []byte(tt.want), Options{Given: Given{Delimiter: new(byte('|')), Header: new(false), Encoding: new(UTF8)}}))
			if f.Layout().Encoding != tt.encoding || err != nil || wantErr != nil || text(got) != text(want) {
				t.Errorf("read as %s: %v, %s; want %s", f.Layout().Encoding, err, text(got[:min(3, len(got))]), text(want[:min(3, len(want))]))
			}
			if s := f.Stats(); s.Unreadable != 0 {
				t.Errorf("%d rows are unreadable", s.Unreadable)
			}
		})
	}
	t.Run("a pipe is a second byte", func(t *testing.T) {
		// 0x83 0x7C is ポ, whose second byte is a pipe.
		if data := must(japanese.ShiftJIS.NewEncoder().Bytes([]byte(japan))); !bytes.Contains(data, []byte{0x83, '|'}) {
			t.Error("the sample holds no such character")
		}
	})
}

// TestDetectEncoding tells short lists of names and places, which hold no kana and few common words, apart.
func TestDetectEncoding(t *testing.T) {
	texts := map[Encoding][]string{
		ShiftJIS: {"id,名前\n1,東京都渋谷区の顧客\n", "番号,氏名,住所\n1,佐藤,大阪府\n2,鈴木,京都府\n3,高橋,神奈川県横浜市\n", "コード,商品名\n1,ﾎﾟｯﾌﾟ\n2,テレビ\n"},
		EUCJP:    {"id,名前\n1,東京都渋谷区の顧客\n", "番号,氏名,住所\n1,佐藤,大阪府\n2,鈴木,京都府\n3,高橋,神奈川県横浜市\n"},
		GB18030:  {"编号,姓名,城市\n1,张伟,北京\n2,王芳,上海\n3,李娜,广州\n", "产品,价格\n电视机,1999\n洗衣机,2500\n"},
		Big5:     {"編號,姓名,城市\n1,陳大文,台北市\n2,林小明,高雄市\n3,黃美玲,台中市\n", "產品,價格\n電視機,1999\n洗衣機,2500\n"},
		EUCKR:    {"번호,이름,도시\n1,김민준,서울\n2,이서연,부산\n3,박지훈,대구\n", "제품,가격\n텔레비전,1999\n세탁기,2500\n"},
	}
	for encoding, list := range texts {
		for _, text := range list {
			data, err := codecs[encoding].multi.NewEncoder().Bytes([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			if got := open(t, data, Options{}).Layout().Encoding; got != encoding {
				t.Errorf("%s text %q is read as %s", encoding, text[:min(len(text), 40)], got)
			}
		}
	}
}

// TestNarrow is a file of one column, as an export writes one with NULLs in it: no row of it is lost, wherever the
// file is split.
func TestNarrow(t *testing.T) {
	data := "name\n\nAnn\n\n\n\"\"\n" + strings.Repeat("Bob\r\n\r\n", 500) + "\n"
	const rows, empty = 5 + 1000 + 1, 3 + 500 + 1
	for _, piece := range []int64{0, 64, 7} {
		f := open(t, []byte(data), Options{piece: piece})
		got, err := all(t, f)
		if err != nil {
			t.Fatal(err)
		}
		none := 0
		for _, row := range got {
			if len(row) == 1 && row[0] == nil {
				none++
			}
		}
		if s := f.Stats(); len(got) != rows || none != empty || s.Rows != rows || s.Short != 0 || s.Long != 0 {
			t.Errorf("in pieces of %d: %d rows, %d of no value, and %+v", piece, len(got), none, s)
		}
		n := 0
		if err := f.Page(t.Context(), 3, 2, func(r *Row) error { n++; return nil }); err != nil || n != 2 {
			t.Errorf("a page has %d rows, %v", n, err)
		}
		if _, err := f.Select(t.Context(), Query{Order: []Order{{Column: 0}}}, rows-1, 5, func(r *Row) error { n++; return nil }); err != nil || n != 3 {
			t.Errorf("the last page has %d rows, %v", n-2, err)
		}
	}
	f := open(t, []byte("a,b\n\n1,2\n\n"), Options{})
	if got, err := all(t, f); err != nil || len(got) != 1 {
		t.Errorf("a file of two columns has the rows %s, %v", text(got), err)
	}
}

func TestDetect(t *testing.T) {
	tests := map[string]struct {
		text      string
		delimiter byte
		header    bool
	}{
		"commas":                         {"id,name\n1,a\n2,b\n", ',', true},
		"semicolons with decimal commas": {"id;price\n1;2,50\n2;3,75\n", ';', true},
		"tabs":                           {"id\tname\n1\ta, b\n2\tc\n", '\t', true},
		"pipes":                          {"id|name\n1|a\n2|b\n", '|', true},
		"a ragged row does not tell":     {"a,b,c\n1,2,3\n4,5\n6,7,8\n9,10,11\n", ',', true},
		"no header where a number leads": {"1,ann\n2,bob\n", ',', false},
		"a year is a header above text":  {"name,2025\nann,x\n", ',', false},
		"a header of a name and years":   {"name,id,2025\nann,1,4\nbob,2,5\n", ',', true},
		"text alone has a header":        {"name,city\nann,rome\n", ',', true},
		"one column":                     {"name\nann\nbob\n", ',', true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if l := open(t, []byte(tt.text), Options{}).Layout(); l.Delimiter != tt.delimiter || l.Header != tt.header {
				t.Errorf("detected %q, header %v; want %q, %v", l.Delimiter, l.Header, tt.delimiter, tt.header)
			}
		})
	}
}

func TestColumns(t *testing.T) {
	f := open(t, []byte("id,Name,name,,amount,day,at,code,long,wide\n"+
		"1,a,,x,1.50,2026-01-31,2026-01-31 10:20,007,12345678901234567890,0.12345678901234567\n"+
		"-2,,b,,3,2026-02-28,2026-02-28T10:20:30.5Z,008,1,1\n"+
		"30,c,d,\"\",0.30000000000000004,2024-02-29,2024-02-29,1E5,2,1,extra\n"), Options{})
	if err := f.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []Column{{"id", Integer}, {"Name", Text}, {"name_2", Text}, {"column_4", Text}, {"amount", Number}, {"day", Date}, {"at", Timestamp}, {"code", Text}, {"long", Text}, {"wide", Text}, {"extra_1", Text}}
	if got := f.Columns(); !reflect.DeepEqual(got, want) {
		t.Errorf("columns are %v, want %v", got, want)
	}
	s := f.Stats()
	if s.Rows != 3 || s.Fields != 10 || s.Long != 1 || s.Short != 0 || len(s.Problems) != 1 || s.Problems[0] != (Problem{Row: 2, Kind: Long, Fields: 11}) {
		t.Errorf("stats are %+v", s)
	}
}

func TestProblems(t *testing.T) {
	f := open(t, []byte("a,b\n1,2\n3\n4,5,6\nx\xFFy,7\n"), Options{Given: Given{Encoding: new(UTF8)}})
	if err := f.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := f.Stats()
	want := []Problem{{Row: 2, Kind: Long, Fields: 3}, {Row: 1, Kind: Short, Fields: 1}, {Row: 3, Kind: Unreadable, Fields: 2}}
	if s.Rows != 4 || s.Short != 1 || s.Long != 1 || s.Unreadable != 1 || !reflect.DeepEqual(s.Problems, want) {
		t.Errorf("stats are %+v", s)
	}
	rows, _ := all(t, f)
	if *rows[3][0] != "x\uFFFDy" {
		t.Errorf("an unreadable byte is %q", *rows[3][0])
	}
}

// sequential is what the file holds, read by one pass of the tokenizer over all of it.
func sequential(data []byte, l Layout) ([][]*string, error) {
	b := newBuffer(l)
	b.raw = data
	b.mask(0)
	r := Row{b: b}
	var out [][]*string
	for at := 0; at < len(b.view); {
		next, _, err := b.next(at, true)
		if err != nil {
			return nil, err
		}
		if !b.blank() {
			r.scratch = r.scratch[:0]
			out = append(out, values(&r))
		}
		at = next
	}
	return out, nil
}

// messy writes rows of every shape: quoted line breaks everywhere, and stray quotes at the rate given.
func messy(rng *rand.Rand, size, stray int) []byte {
	var b bytes.Buffer
	for b.Len() < size {
		for i := range 5 {
			if i > 0 {
				b.WriteByte(',')
			}
			switch n := rng.IntN(20); {
			case stray > 0 && rng.IntN(stray) == 0:
				b.WriteString(`5" pipe`)
			case n < 3:
				b.WriteString(`"line one` + "\n" + `line, ""two""` + "\r\n" + `three"`)
			case n < 4:
				fmt.Fprintf(&b, `"%s"`, strings.Repeat("long, \n", rng.IntN(3000)))
			case n < 5:
				b.WriteString(`""`)
			case n < 7:
			default:
				fmt.Fprint(&b, rng.IntN(1e9))
			}
		}
		b.WriteString([]string{"\n", "\r\n", "\r"}[rng.IntN(3)])
	}
	return b.Bytes()
}

// TestParallelEqualsOnePass splits files at places a row does not begin, and reads what one pass does.
func TestParallelEqualsOnePass(t *testing.T) {
	tests := map[string]struct {
		stray   int
		guessed bool
	}{
		"quoted line breaks at the splits": {},
		"one stray quote or a few":         {stray: 3000, guessed: true},
		"stray quotes in every piece":      {stray: 40, guessed: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			data := messy(rand.New(rand.NewPCG(1, 2)), 12<<20, tt.stray)
			f := open(t, data, noHeader(','))
			got, err := all(t, f)
			if err != nil {
				t.Fatal(err)
			}
			want, err := sequential(data, f.Layout())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				i := 0
				for i < min(len(got), len(want)) && reflect.DeepEqual(got[i], want[i]) {
					i++
				}
				t.Fatalf("read %d rows, want %d: row %d is %.300s, want %.300s", len(got), len(want), i, text(got[i:min(i+1, len(got))]), text(want[i:min(i+1, len(want))]))
			}
			if s := f.Stats(); s.Rows != int64(len(want)) || !s.Done {
				t.Errorf("counted %d rows, want %d", s.Rows, len(want))
			}
			if again := f.index.again; (again > 0) != tt.guessed {
				t.Errorf("%d guesses were wrong", again)
			}
			for _, from := range []int64{0, 5, 1023, 1024, 30000, int64(len(want)) - 3, int64(len(want)) + 9} {
				var page [][]*string
				if err := f.Page(t.Context(), from, 50, func(r *Row) error {
					page = append(page, values(r))
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				at := min(int(from), len(want))
				if text(page) != text(slices.Clip(append([][]*string(nil), want[at:min(at+50, len(want))]...))) {
					t.Errorf("the page from %d is not the rows there", from)
				}
			}
		})
	}
}

func TestUnclosedQuote(t *testing.T) {
	f := open(t, []byte("a,b\n1,2\n3,\"4\n5,6\n"), Options{})
	var row *RowError
	if err := f.Wait(t.Context()); !errors.As(err, &row) || row.Row != 2 || !errors.Is(err, ErrUnclosed) {
		t.Errorf("the error is %v", err)
	}
	f = open(t, []byte("a,b\n1,2\n3,\"4\n5,6\n"), Options{Given: Given{Quote: new(byte(0))}})
	if rows, err := all(t, f); err != nil || len(rows) != 3 || *rows[1][1] != `"4` {
		t.Errorf("without quoting: %s, %v", text(rows), err)
	}
}

func TestOpenRefuses(t *testing.T) {
	tests := map[string]struct {
		data []byte
		want error
	}{
		"nothing":           {nil, ErrEmpty},
		"a byte order mark": {[]byte("\uFEFF"), ErrEmpty},
		"a program":         {[]byte("\x7fELF\x02\x01\x01\x00\x00\x00\x03\x00>\x00"), ErrNotText},
		"too many columns":  {[]byte(strings.Repeat(",", MaxColumns) + "\n"), nil},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f, err := Open(write(t, tt.data), Options{})
			if err == nil {
				_ = f.Close()
			}
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) {
				t.Errorf("opened with %v", err)
			}
		})
	}
	if _, err := Open(t.TempDir(), Options{}); !errors.Is(err, infile.ErrNotFile) {
		t.Errorf("a folder opened with %v", err)
	}
	f := open(t, []byte("\"5 pipe,a\n1,2\n"), Options{})
	if rows, err := all(t, f); err != nil || f.Layout().Quote != 0 || len(rows) != 1 || f.Columns()[0].Name != `"5 pipe` {
		t.Errorf("a file that quotes nothing: %s, %v", text(rows), err)
	}
}

func TestChanged(t *testing.T) {
	data := messy(rand.New(rand.NewPCG(3, 4)), 5<<20, 0)
	reads := map[string]func(f *File) error{
		"a page":    func(f *File) error { return f.Page(t.Context(), 0, 10, func(*Row) error { return nil }) },
		"every row": func(f *File) error { _, err := all(t, f); return err },
		"a filter": func(f *File) error {
			_, err := f.Count(t.Context(), Query{Filters: []Filter{{Column: 0, Contains: "1"}}})
			return err
		},
		"a sort": func(f *File) error {
			_, err := f.Select(t.Context(), Query{Order: []Order{{Column: 0}}}, 0, 10, func(*Row) error { return nil })
			return err
		},
		"each row a filter keeps": func(f *File) error {
			return f.Each(t.Context(), Query{Filters: []Filter{{Column: 0, Contains: "1"}}}, func(*Row) error { return nil })
		},
		"distinct values": func(f *File) error { _, _, err := f.Distinct(t.Context(), 0, 10); return err },
	}
	changes := map[string]struct {
		change func(path string) error
		how    string
	}{
		"cut short": {func(path string) error { return os.Truncate(path, 1<<20) }, "was cut short"},
		"grown": {func(path string) error {
			file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				return err
			}
			defer func() { _ = file.Close() }()
			_, err = file.WriteString("1,2\n")
			return err
		}, "was changed"},
		"deleted": {os.Remove, "was moved or deleted"},
		"replaced": {func(path string) error {
			return errors.Join(os.WriteFile(path+"2", data, 0o600), os.Rename(path+"2", path))
		}, "was replaced"},
		"written over": {func(path string) error {
			return errors.Join(os.WriteFile(path, data, 0o600), os.Chtimes(path, time.Time{}, time.Now().Add(time.Hour)))
		}, "was changed"},
	}
	for name, c := range changes {
		for read, do := range reads {
			t.Run(name+", "+read, func(t *testing.T) {
				f := open(t, data, noHeader(','))
				if err := f.Wait(t.Context()); err != nil {
					t.Fatal(err)
				}
				if err := do(f); err != nil {
					t.Fatalf("before the change: %v", err)
				}
				if err := c.change(f.Path()); err != nil {
					t.Fatal(err)
				}
				var changed *ChangedError
				if err := do(f); !errors.As(err, &changed) || changed.How != c.how {
					t.Errorf("after the change: %v", err)
				}
			})
		}
	}
	t.Run("cut short under a read", func(t *testing.T) {
		f := open(t, data, noHeader(','))
		rows, err := f.Rows(t.Context(), 0)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		n := 0
		for rows.Next(t.Context()) {
			if n++; n == 10 {
				if err := os.Truncate(f.Path(), 0); err != nil {
					t.Fatal(err)
				}
			}
		}
		if !errors.As(rows.Err(), new(*ChangedError)) {
			t.Errorf("read %d rows, %v", n, rows.Err())
		}
	})
}

func TestFilters(t *testing.T) {
	f := open(t, []byte("id,name,amount,day\n"+
		"1,Ann,10.50,2026-01-01\n"+
		"2,\"Bob, \"\"B\"\"\",9,2026-01-31\n"+
		"3,,100,2026-02-01\n"+
		"4,\"\",,\n"+
		"5,ÉMILE,-3,2025-12-31\n"), Options{})
	tests := map[string]struct {
		filters []Filter
		want    []string
	}{
		"text in any case":       {[]Filter{{Column: 1, Contains: "aNN"}}, []string{"1"}},
		"text that is not ASCII": {[]Filter{{Column: 1, Contains: "ém"}}, []string{"5"}},
		"a quote":                {[]Filter{{Column: 1, Contains: `"b"`}}, []string{"2"}},
		"any column":             {[]Filter{{Column: AnyColumn, Contains: "26-01"}}, []string{"1", "2"}},
		"not across two columns": {[]Filter{{Column: AnyColumn, Contains: "1,Ann"}}, nil},
		"a number by its value":  {[]Filter{{Column: 2, In: []string{"10.5"}}}, []string{"1"}},
		"no value":               {[]Filter{{Column: 1, Null: true}}, []string{"3"}},
		"empty text":             {[]Filter{{Column: 1, In: []string{""}}}, []string{"4"}},
		"a value or none":        {[]Filter{{Column: 1, In: []string{"Ann"}, Null: true}}, []string{"1", "3"}},
		"numbers between":        {[]Filter{{Column: 2, Min: "9", Max: "50"}}, []string{"1", "2"}},
		"numbers from":           {[]Filter{{Column: 2, Min: "10.5"}}, []string{"1", "3"}},
		"days between":           {[]Filter{{Column: 3, From: "2026-01-01", To: "2026-01-31"}}, []string{"1", "2"}},
		"two at once":            {[]Filter{{Column: 3, From: "2026-01-01"}, {Column: 2, Max: "10"}}, []string{"2"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var got []string
			n, err := f.Select(t.Context(), Query{Filters: tt.filters, Key: name}, 0, 100, func(r *Row) error {
				got = append(got, string(r.Value(0)))
				return nil
			})
			if err != nil || !slices.Equal(got, tt.want) || n != int64(len(tt.want)) {
				t.Errorf("kept %v of %d, %v; want %v", got, n, err, tt.want)
			}
			got = nil
			err = f.Each(t.Context(), Query{Filters: tt.filters}, func(r *Row) error { got = append(got, string(r.Value(0))); return nil })
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("each of %v, %v; want %v", got, err, tt.want)
			}
		})
	}
}

// shuffled is a file of rows in a random order, each its place, a number, text, and a value few have.
func shuffled(rows int) []byte {
	rng := rand.New(rand.NewPCG(5, 6))
	var b bytes.Buffer
	b.WriteString("id,amount,name,kind\n")
	for i := range rows {
		amount := fmt.Sprintf("%.2f", rng.Float64()*2000-1000)
		if i%97 == 0 {
			amount = ""
		}
		fmt.Fprintf(&b, "%d,%s,\"name %d, of a row\",%c\n", i, amount, rng.IntN(rows/3), 'a'+rng.IntN(4))
	}
	return b.Bytes()
}

// TestSort pages a sort that fits in memory, and one that does not, and compares both with Go's own.
func TestSort(t *testing.T) {
	const count = 150000
	data := shuffled(count)
	rows, err := sequential(data, Layout{Delimiter: ',', Quote: '"', Encoding: UTF8})
	if err != nil {
		t.Fatal(err)
	}
	rows = rows[1:]
	value := func(r []*string, i int) string {
		if r[i] == nil {
			return ""
		}
		return *r[i]
	}
	orders := map[string]struct {
		order   []Order
		filters []Filter
		compare func(a, b []*string) int
		keep    func(r []*string) bool
	}{
		"by number": {order: []Order{{Column: 1}}, compare: func(a, b []*string) int {
			x, okX := number(value(a, 1))
			y, okY := number(value(b, 1))
			if okX != okY {
				if okX {
					return 1
				}
				return -1
			}
			return x.compare(y)
		}},
		"by text, last first": {order: []Order{{Column: 2, Descending: true}}, compare: func(a, b []*string) int { return -strings.Compare(value(a, 2), value(b, 2)) }},
		"by two columns, filtered": {
			order: []Order{{Column: 3}, {Column: 0, Descending: true}}, filters: []Filter{{Column: 2, Contains: "NAME 1"}},
			compare: func(a, b []*string) int {
				x, _ := number(value(a, 0))
				y, _ := number(value(b, 0))
				return cmpOr(strings.Compare(value(a, 3), value(b, 3)), -x.compare(y))
			},
			keep: func(r []*string) bool { return strings.Contains(value(r, 2), "name 1") },
		},
	}
	for name, o := range orders {
		want := [][]*string{}
		for _, r := range rows {
			if o.keep == nil || o.keep(r) {
				want = append(want, r)
			}
		}
		slices.SortStableFunc(want, o.compare)
		for size, memory := range map[string]int64{"in memory": 0, "in parts": 2 << 20} {
			t.Run(name+", "+size, func(t *testing.T) {
				f := open(t, data, Options{Memory: memory})
				q := Query{Order: o.order, Filters: o.filters, Key: name}
				for _, from := range []int{0, 100, len(want) / 2, len(want) - 20, len(want) + 5} {
					got := [][]*string{}
					n, err := f.Select(t.Context(), q, int64(from), 50, func(r *Row) error {
						got = append(got, values(r))
						return nil
					})
					at := min(from, len(want))
					if err != nil || n != int64(len(want)) || text(got) != text(append([][]*string{}, want[at:min(at+50, len(want))]...)) {
						t.Fatalf("the page from %d of %d: %v", from, n, err)
					}
				}
				if n, err := f.Count(t.Context(), q); err != nil || n != int64(len(want)) {
					t.Errorf("counted %d, %v", n, err)
				}
				if parts := len(f.queries.kept[0].sorted.parts); (parts > 1) != (memory != 0) {
					t.Errorf("sorted in %d parts", parts)
				}
				at := 0
				var numbers, there []int64
				err := f.Each(t.Context(), q, func(r *Row) error {
					if text([][]*string{values(r)}) != text(want[at:at+1]) {
						return fmt.Errorf("row %d is not the one there", at)
					}
					numbers = append(numbers, r.Number)
					at++
					return nil
				})
				if err != nil || at != len(want) {
					t.Errorf("read %d rows in order, %v; want %d", at, err, len(want))
				}
				_, err = f.Select(t.Context(), q, 0, len(want), func(r *Row) error { there = append(there, r.Number); return nil })
				if err != nil || !slices.Equal(numbers, there) {
					t.Errorf("the rows in order are not numbered as they are: %v", err)
				}
			})
		}
	}
}

func cmpOr(a, b int) int {
	if a != 0 {
		return a
	}
	return b
}

func TestDistinct(t *testing.T) {
	const count = 60000
	data := shuffled(count)
	rows, err := sequential(data, Layout{Delimiter: ',', Quote: '"', Encoding: UTF8})
	if err != nil {
		t.Fatal(err)
	}
	for column := range 4 {
		counts := map[string]int64{}
		for _, r := range rows[1:] {
			v := "\x00"
			if r[column] != nil {
				v = *r[column]
			}
			counts[v]++
		}
		var want []ValueCount
		for v, n := range counts {
			if v == "\x00" {
				want = append(want, ValueCount{Null: true, Rows: n})
			} else {
				want = append(want, ValueCount{Text: v, Rows: n})
			}
		}
		slices.SortFunc(want, ValueCount.compare)
		for _, memory := range []int64{0, 1 << 20} {
			got, n, err := open(t, data, Options{Memory: memory}).Distinct(t.Context(), column, 100)
			if err != nil || n != int64(len(want)) || !reflect.DeepEqual(got, want[:min(100, len(want))]) {
				t.Errorf("column %d in %d bytes: %d values, %v; want %d", column, memory, n, err, len(want))
			}
		}
	}
}

func TestCancel(t *testing.T) {
	f := open(t, shuffled(50000), Options{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Count(ctx, Query{Filters: []Filter{{Column: 0, Contains: "1"}}}); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled count: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Error(err)
	}
	if _, err := f.Rows(t.Context(), 0); err == nil {
		t.Error("a closed file is read")
	}
}

// FuzzRead reads any bytes in small pieces as one pass does: rows or an error, and never a panic.
func FuzzRead(f *testing.F) {
	f.Add([]byte("a,b\n1,\"2\n3\"\n"), byte(','), uint8(0))
	f.Add([]byte("a\"b\"\r\r\n\"\"x\",\"\n"), byte(','), uint8(3))
	f.Add([]byte("\x83|\x83\"|\n\x81"), byte('|'), uint8(7))
	f.Fuzz(func(t *testing.T, data []byte, delimiter byte, encoding uint8) {
		e := Encodings[int(encoding)%len(Encodings)]
		file, err := Open(write(t, data), Options{Given: Given{Delimiter: &delimiter, Encoding: &e, Header: new(false)}, piece: 16})
		if err != nil {
			return
		}
		defer func() { _ = file.Close() }()
		got, err := all(t, file)
		mark := int(file.start)
		want, wantErr := sequential(data[mark:mark+int(file.end-file.start)], file.Layout())
		if (err == nil) != (wantErr == nil) && !errors.Is(err, errTooLong) {
			t.Fatalf("read with %v, and in one pass with %v", err, wantErr)
		}
		if err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("read %d rows, and %d in one pass", len(got), len(want))
		}
	})
}
