package files

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

type dbfField struct {
	name     string
	kind     byte
	width    int
	decimals byte
	flags    byte
}

// dbfOf is a table made by hand: each record its flag and its fields, as they are in the file.
func dbfOf(version, driver byte, fields []dbfField, records ...string) string {
	seven := version&7 == 4
	start, each, width := 32, 32, 1
	if seven {
		start, each = 68, 48
	}
	for _, f := range fields {
		width += f.width
	}
	end := start + each*len(fields) + 1
	if version&0xF0 == 0x30 {
		end += 263
	}
	out := make([]byte, end)
	out[0], out[1], out[2], out[3], out[29] = version, 126, 12, 31, driver
	binary.LittleEndian.PutUint32(out[4:], uint32(len(records)))
	binary.LittleEndian.PutUint16(out[8:], uint16(end))
	binary.LittleEndian.PutUint16(out[10:], uint16(width))
	for i, f := range fields {
		d := out[start+i*each:]
		if seven {
			copy(d[:32], f.name)
			d[32], d[33], d[34] = f.kind, byte(f.width), f.decimals
			continue
		}
		copy(d[:11], f.name)
		d[11], d[16], d[17], d[18] = f.kind, byte(f.width), f.decimals, f.flags
		if f.kind == 'C' && f.width > 255 {
			d[17] = byte(f.width >> 8)
		}
	}
	out[start+each*len(fields)] = 0x0D
	return string(out) + strings.Join(records, "") + "\x1A"
}

func little(n uint32) string { return string(binary.LittleEndian.AppendUint32(nil, n)) }
func be32(n uint32) string   { return string(binary.BigEndian.AppendUint32(nil, n)) }

// blocks puts texts at the places they are given, counted by a block's size.
func blocks(size int, header string, at map[int]string) string {
	out := []byte(header)
	for place, text := range at {
		if need := place*size + len(text); need > len(out) {
			out = append(out, make([]byte, need-len(out))...)
		}
		copy(out[place*size:], text)
	}
	return string(out)
}

func dbfAs(f *dbselectv1.DataFile, encoding string, deleted dbselectv1.DbfDeleted) *dbselectv1.DataFile {
	l := dbselectv1.DbfLayout_builder{Deleted: &deleted}
	if encoding != "" {
		l.Encoding = &encoding
	}
	f.SetDbf(l.Build())
	return f
}

func TestDBF(t *testing.T) {
	const (
		show = dbselectv1.DbfDeleted_DBF_DELETED_SHOW
		only = dbselectv1.DbfDeleted_DBF_DELETED_ONLY
	)
	three := []dbfField{{name: "NAME", kind: 'C', width: 8}, {name: "QTY", kind: 'N', width: 5}, {name: "PRICE", kind: 'N', width: 8, decimals: 2}, {name: "SINCE", kind: 'D', width: 8}, {name: "OK", kind: 'L', width: 1}}
	rows := []string{
		" Ann         1    2.5019990402T", "*Bob         2   -0.5019990403F", " J\x81rgen      3 1234.5019990404?", " " + strings.Repeat(" ", 30),
		" Cy      *****  123.4519990230y", " \x81\x82\x83     01234        00000000n",
	}
	notes := []dbfField{{name: "ID", kind: 'N', width: 3}, {name: "NOTES", kind: 'M', width: 10}}
	fox := []dbfField{
		{name: "ID", kind: 'I', width: 4}, {name: "AT", kind: 'T', width: 8}, {name: "COST", kind: 'Y', width: 8}, {name: "RATE", kind: 'B', width: 8, decimals: 2},
		{name: "SHORT", kind: 'V', width: 6}, {name: "BOTH", kind: 'V', width: 6, flags: 2}, {name: "MAYBE", kind: 'C', width: 3, flags: 2},
		{name: "NOTES", kind: 'M', width: 4}, {name: "PHOTO", kind: 'G', width: 4}, {name: "RAW", kind: 'Q', width: 2}, {name: "_NullFlags", kind: '0', width: 1, flags: 5},
	}
	cost, rate := string(binary.LittleEndian.AppendUint64(nil, uint64(123456))), string(binary.LittleEndian.AppendUint64(nil, math.Float64bits(0.1)))
	debt := int64(-5)
	for name, c := range map[string]struct {
		name, text string
		beside     map[string]string
		encoding   string
		deleted    dbselectv1.DbfDeleted
		columns    []string
		want       []string
		issues     []string
		version    string
		detected   string
		from       string
		leftOut    uint64
		missing    string
		promised   uint64
		err        string
	}{
		"dBASE III": {
			text: dbfOf(3, 2, three, rows...), version: "dBASE III", detected: "cp850", from: "the file", leftOut: 1,
			columns: []string{"NAME text", "QTY integer", "PRICE real", "SINCE date", "OK boolean"},
			want: []string{
				"1: 'Ann' '1' '2.50' '1999-04-02' 'true'", "3: 'Jürgen' '3' '1234.50' '1999-04-04' NULL", "4: '' NULL NULL NULL NULL",
				"5: 'Cy' NULL '123.45' NULL 'true' <overflow> <19990230>", "6: 'üéâ' '01234' NULL NULL 'false'",
			},
			issues: []string{"overflow 1: 5 QTY", "bad-date 1: 5 SINCE"},
		},
		"deleted rows shown": {
			text: dbfOf(3, 2, three[:2], " Ann         1", "*Bob         2", " Cy          3"), deleted: show, version: "dBASE III", detected: "cp850", from: "the file", leftOut: 1,
			columns: []string{"deleted boolean", "NAME text", "QTY integer"}, want: []string{"1: 'false' 'Ann' '1'", "2: 'true' 'Bob' '2'", "3: 'false' 'Cy' '3'"},
		},
		"deleted rows only": {
			text: dbfOf(3, 2, []dbfField{{name: "DELETED", kind: 'C', width: 2}}, " a ", "*b ", " c ", "*d "), deleted: only, version: "dBASE III", detected: "cp850", from: "the file", leftOut: 2,
			columns: []string{"deleted_row boolean", "DELETED text"}, want: []string{"2: 'true' 'b'", "4: 'true' 'd'"},
		},
		"no encoding stated": {
			text: dbfOf(3, 0, three[:1], " caf\xE9    "), version: "dBASE III", detected: "windows-1252", columns: []string{"NAME text"}, want: []string{"1: 'café'"},
		},
		"an encoding by choice": {
			text: dbfOf(3, 3, three[:1], " \x8F\xE0\xA8\xA2\xA5\xE2  "), encoding: "cp866", version: "dBASE III", detected: "windows-1252", from: "the file", columns: []string{"NAME text"}, want: []string{"1: 'Привет'"},
		},
		"an encoding from a .cpg file": {
			name: "parcels.dbf", text: dbfOf(3, 0x57, three[:1], " Z\u00fcri   "), beside: map[string]string{"PARCELS.CPG": "UTF-8\r\n", "parcels.shp": "x"},
			version: "dBASE III", detected: "utf-8", from: "PARCELS.CPG", columns: []string{"NAME text"}, want: []string{"1: 'Züri'"},
		},
		"an encoding that is not read": {
			text: dbfOf(3, 0x68, three[:1], " a       "), version: "dBASE III", detected: "windows-1252", columns: []string{"NAME text"}, want: []string{"1: 'a'"}, issues: []string{"encoding 1: "},
		},
		"dBASE III with memos": {
			text:    dbfOf(0x83, 1, notes, "   1         1", "   2          ", "   3         3", "   4        99", "   5     1e9  "),
			beside:  map[string]string{"a.DBT": blocks(512, strings.Repeat("\x00", 512), map[int]string{1: "first\r\nn\xA4te\x1A\x1Agarbage", 3: strings.Repeat("long ", 300) + "\x1A"})},
			version: "dBASE III", detected: "cp437", from: "the file", columns: []string{"ID integer", "NOTES text"},
			want:   []string{"1: '1' 'first\r\nnñte'", "2: '2' NULL", "3: '3' '" + strings.Repeat("long ", 300) + "'", "4: '4' NULL <not in the memo file>", "5: '5' NULL <not in the memo file>"},
			issues: []string{"bad-memo 2: 4 NOTES, 5 NOTES"},
		},
		"dBASE IV with memos": {
			text:    dbfOf(0x8B, 2, notes, "   10000000001", "   2         2"),
			beside:  map[string]string{"a.dbt": blocks(1024, "\x03\x00\x00\x00"+strings.Repeat("\x00", 16)+"\x00\x04\x00\x00", map[int]string{1: "\xFF\xFF\x08\x00" + little(8+7) + "a\x1Ab\x81c d", 2: "\xFF\xFF\x08\x00" + little(9999)})},
			version: "dBASE IV", detected: "cp850", from: "the file", columns: []string{"ID integer", "NOTES text"},
			want: []string{"1: '1' 'a\x1Abüc d'", "2: '2' NULL <not in the memo file>"}, issues: []string{"bad-memo 1: 2 NOTES"},
		},
		"no memo file": {
			name: "customers.dbf", text: dbfOf(0x83, 1, notes, "   1         1", "   2          "), version: "dBASE III", detected: "cp437", from: "the file", missing: "customers.dbt: NOTES",
			columns: []string{"ID integer", "NOTES text"}, want: []string{"1: '1' NULL <no memo file>", "2: '2' NULL"},
		},
		"dBASE 7": {
			text: dbfOf(4, 0, []dbfField{{name: "A name longer than eleven", kind: 'C', width: 3}, {name: "N", kind: 'I', width: 4}, {name: "AUTO", kind: '+', width: 4}, {name: "RATE", kind: 'O', width: 8}, {name: "AT", kind: '@', width: 8}},
				" abc"+be32(1<<31+7)+be32(1<<31+1)+string(binary.BigEndian.AppendUint64(nil, math.Float64bits(2.5)^1<<63))+"12345678",
				" def"+be32(1<<31-7)+be32(1<<31+2)+string(binary.BigEndian.AppendUint64(nil, ^math.Float64bits(-2.5)))+"12345678"),
			version: "dBASE 7", detected: "windows-1252", columns: []string{"A name longer than eleven text", "N integer", "AUTO integer", "RATE real", "AT text"},
			want: []string{"1: 'abc' '7' '1' '2.5' NULL <not read>", "2: 'def' '-7' '2' '-2.5' NULL <not read>"},
		},
		"FoxPro 2 with memos": {
			text:    dbfOf(0xF5, 0x65, append(notes[:2:2], dbfField{name: "PIC", kind: 'G', width: 10}, dbfField{name: "SIZE", kind: 'F', width: 8, decimals: 3}), "   1         8        16    .250"),
			beside:  map[string]string{"a.fpt": blocks(64, be32(20)+"\x00\x00\x00\x40"+strings.Repeat("\x00", 504), map[int]string{8: be32(1) + be32(6) + "\x8F\xE0\xA8\xA2\xA5\xE2", 16: be32(0) + be32(3) + "abc"})},
			version: "FoxPro 2", detected: "cp866", from: "the file", columns: []string{"ID integer", "NOTES text", "PIC text", "SIZE real"},
			want: []string{"1: '1' 'Привет' NULL '.250' <binary, 3 bytes>"},
		},
		"Visual FoxPro": {
			// Bits of the last byte: SHORT varies, BOTH varies, BOTH is NULL, MAYBE is NULL, RAW varies.
			text: dbfOf(0x32, 3, fox,
				" "+little(0xFFFFFFFE)+little(2460371)+little(52200000)+cost+rate+"abc  \x03"+"sixsix"+"   "+little(8)+little(9)+"\x01\x02"+"\x01",
				" "+little(5)+little(0)+little(0)+string(binary.LittleEndian.AppendUint64(nil, uint64(debt)))+rate+"sixsix"+"     \x00"+"xy "+little(0)+little(0)+"\x01\x02"+"\x06",
				" "+little(6)+little(2460371)+little(500)+cost+rate+"     \x00"+"a \x00\x00\x00\x02"+"   "+little(0)+little(0)+"\x01\x01"+"\x1B"),
			beside:  map[string]string{"A.FPT": blocks(64, be32(20)+"\x00\x00\x00\x40"+strings.Repeat("\x00", 504), map[int]string{8: be32(1) + be32(3) + "caf", 9: be32(2) + be32(2048) + strings.Repeat("\x00", 2048)})},
			version: "Visual FoxPro", detected: "windows-1252", from: "the file",
			columns: []string{"ID integer", "AT timestamp", "COST decimal", "RATE real", "SHORT text", "BOTH text", "MAYBE text", "NOTES text", "PHOTO text", "RAW text"},
			want: []string{
				"1: '-2' '2024-03-01 14:30:00' '12.3456' '0.1' 'abc' 'sixsix' '' 'caf' NULL NULL <binary, 2,048 bytes> <binary, 2 bytes>",
				"2: '5' NULL '-0.0005' '0.1' 'sixsix' NULL 'xy' NULL NULL NULL <binary, 2 bytes>",
				"3: '6' '2024-03-01 00:00:00.5' '12.3456' '0.1' '' 'a ' NULL NULL NULL NULL <binary, 1 byte>",
			},
		},
		"a long text": {
			text: dbfOf(3, 1, []dbfField{{name: "LONG", kind: 'C', width: 600}, {name: "N", kind: 'N', width: 2}}, " "+strings.Repeat("x", 600)+" 7"), version: "dBASE III", detected: "cp437", from: "the file",
			columns: []string{"LONG text", "N integer"}, want: []string{"1: '" + strings.Repeat("x", 600) + "' '7'"},
		},
		"cut short": {
			text: dbfOf(3, 1, three[:1], " a       ", " b       ", " c       ")[:32+32+1+9+9+4], version: "dBASE III", detected: "cp437", from: "the file", promised: 3,
			columns: []string{"NAME text"}, want: []string{"1: 'a'", "2: 'b'"},
		},
		"rows past the count": {
			text: strings.TrimSuffix(dbfOf(3, 1, three[:1], " a       "), "\x1A") + " b       \x1A", version: "dBASE III", detected: "cp437", from: "the file",
			columns: []string{"NAME text"}, want: []string{"1: 'a'"}, issues: []string{"extra 1: "},
		},
		"the end where a row is promised": {
			text: dbfOf(3, 1, three[:1], " a       ", "\x1A        "), version: "dBASE III", detected: "cp437", from: "the file", columns: []string{"NAME text"}, want: []string{"1: 'a'"},
			err: "It can't be read past its first 1 row: the mark of the table's end is where the header promises a record.",
		},
		"no rows": {text: dbfOf(3, 1, three[:1]), version: "dBASE III", detected: "cp437", from: "the file", columns: []string{"NAME text"}},
		"digits past a float": {
			text: dbfOf(3, 1, []dbfField{{name: "N", kind: 'N', width: 20}}, "  1234567890123456789", " 98765432109876543210"), version: "dBASE III", detected: "cp437", from: "the file",
			columns: []string{"N decimal"}, want: []string{"1: '1234567890123456789'", "2: '98765432109876543210'"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			folder := t.TempDir()
			for name, text := range c.beside {
				file(t, folder, name, text)
			}
			if c.name == "" {
				c.name = "a.dbf"
			}
			f := file(t, folder, c.name, c.text)
			if c.encoding != "" || c.deleted != 0 {
				f = dbfAs(f, c.encoding, c.deleted)
			}
			db := open(t, f)
			own := strings.TrimSuffix(c.name, ".dbf")
			columns, rows, count := table(t, db, own)
			equal(t, "the columns", columns, c.columns)
			equal(t, "the rows", rows, c.want)
			status, err := db.OpenFile(own)
			if err != nil || status.GetError() != c.err || !count.GetExact() {
				t.Fatalf("%v, %q, %v", err, status.GetError(), count)
			}
			facts := status.GetDbfFacts()
			missing := ""
			if facts.GetMissingMemo() != "" {
				missing = facts.GetMissingMemo() + ": " + strings.Join(facts.GetMemoColumns(), ", ")
			}
			if facts.GetVersion() != c.version || facts.GetEncodingFrom() != c.from || status.GetDetectedDbf().GetEncoding() != c.detected ||
				facts.GetDeletedRows() != c.leftOut || missing != c.missing || facts.GetPromised() != c.promised || facts.GetShapefile() != (c.beside["parcels.shp"] != "") {
				t.Errorf("the file is %v, detected %v", facts, status.GetDetectedDbf())
			}
			problems, err := db.FileProblems(t.Context(), own)
			if err != nil {
				t.Fatal(err)
			}
			var issues []string
			for _, i := range status.GetIssues() {
				var at []string
				for _, p := range problems {
					if p.GetIssue() == i.GetId() {
						at = append(at, fmt.Sprint(p.GetRow(), " ", p.GetColumn()))
					}
				}
				issues = append(issues, fmt.Sprintf("%s %d: %s", i.GetId(), i.GetCount(), strings.Join(at, ", ")))
			}
			equal(t, "the issues", issues, c.issues)
		})
	}
}

// TestDBFEncodings holds each encoding that is offered to what it reads.
func TestDBFEncodings(t *testing.T) {
	folder := t.TempDir()
	for name, c := range map[string]struct{ bytes, want string }{
		"cp437": {"\x81\xA4\xE1", "üñß"}, "cp850": {"\x81\xB5\xE1", "üÁß"}, "cp852": {"\xA5\x88\x9F", "ąłč"}, "cp865": {"\x9B\x9D\x86", "øØå"}, "cp866": {"\x80\xEF\xF0", "АяЁ"},
		"windows-1250": {"\xB9\xB3\xE8", "ąłč"}, "windows-1251": {"\xC0\xFF\xA8", "АяЁ"}, "windows-1252": {"\xFC\x80\x9C", "ü€œ"}, "windows-1253": {"\xE1\xF9", "αω"},
		"windows-1254": {"\xFD\xF0", "ığ"}, "windows-1255": {"\xE0\xFA", "את"}, "windows-1256": {"\xC7\xED", "اي"}, "windows-1257": {"\xE0\xF0", "ąš"}, "windows-1258": {"\xD0\xF5", "Đơ"},
		"iso-8859-1": {"\xFC\xF1", "üñ"}, "utf-8": {"\u00fc\u20ac", "ü€"}, "shift_jis": {"\x93\xFA\x96\x7B", "日本"}, "euc-jp": {"\xC6\xFC\xCB\xDC", "日本"},
		"gb18030": {"\xD6\xD0\xCE\xC4", "中文"}, "big5": {"\xA4\xA4\xA4\xE5", "中文"}, "euc-kr": {"\xC7\xD1\xB1\xDB", "한글"},
	} {
		t.Run(name, func(t *testing.T) {
			text := dbfOf(3, 0, []dbfField{{name: "T", kind: 'C', width: 8}}, " "+c.bytes+strings.Repeat(" ", 8-len(c.bytes)))
			_, rows, _ := table(t, open(t, dbfAs(file(t, folder, name+".dbf", text), name, 0)), name)
			equal(t, "the rows", rows, []string{"1: '" + c.want + "'"})
		})
	}
	f := file(t, folder, "a.dbf", dbfOf(3, 0, []dbfField{{name: "T", kind: 'C', width: 8}}, " a       "))
	if _, err := (Driver{}).Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{dbfAs(f, "utf-16le", 0)}}); err == nil || !strings.Contains(err.Error(), `"utf-16le" is not an encoding a dBASE file is read in`) {
		t.Errorf("an encoding of two bytes a character: %v", err)
	}
}

func TestDBFRefused(t *testing.T) {
	folder := t.TempDir()
	whole := dbfOf(3, 1, []dbfField{{name: "A", kind: 'C', width: 8}}, " a       ")
	with := func(at int, b ...byte) string {
		out := []byte(whole)
		copy(out[at:], b)
		return string(out)
	}
	locked := []byte(dbfOf(0x8B, 1, []dbfField{{name: "A", kind: 'C', width: 8}}, " a       "))
	locked[15] = 1
	for name, c := range map[string]struct{ text, want string }{
		"text":               {"a,b\n1,2\n" + strings.Repeat("x", 80), "it is not a dBASE table: it does not begin as one"},
		"short":              {"\x03", "it is not a dBASE table: it does not begin as one"},
		"dBASE II":           {with(0, 2), "it is a dBASE II table, which is not read"},
		"encrypted":          {string(locked), "it is encrypted by dBASE and can't be read"},
		"no such month":      {with(2, 13), "it is not a dBASE table: it does not begin as one"},
		"cut in its header":  {with(8, 0xFF, 0xFF), "it is cut short inside its header"},
		"no fields":          {with(32, 0x0D), "its header names no column"},
		"no columns at all":  {"\x03\x5f\x01\x01\x01\x00\x00\x00\x21\x00\x01" + strings.Repeat("\x00", 21) + "\r ", "its header names no column"},
		"records of nothing": {with(10, 0, 0), "it is not a dBASE table: it does not begin as one"},
		"wide columns":       {with(10, 5, 0), "its header is damaged: its columns are wider than its records of 5 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Driver{}.Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{file(t, folder, "a.dbf", c.text)}})
			if err == nil || !strings.HasSuffix(err.Error(), "was not opened: "+c.want) {
				t.Errorf("%v, want %s", err, c.want)
			}
		})
	}
	if _, err := (Driver{}).Open(t.Context(), engine.Params{Files: []*dbselectv1.DataFile{file(t, folder, "a.dbf", with(4, 0xFF, 0xFF, 0xFF, 0xFF))}}); err != nil {
		t.Errorf("a file that promises four billion rows: %v", err)
	}
}

// TestDBFSmallMemos reads every memo of a file of many small ones, each of which is read past its end.
func TestDBFSmallMemos(t *testing.T) {
	folder := t.TempDir()
	records, want, memos := make([]string, 200), make([]string, 200), map[int]string{}
	for i := range records {
		text := fmt.Sprintf("%d %s", i, strings.Repeat("m", 600))
		memos[1+2*i] = text + "\x1A\x1A"
		records[i], want[i] = fmt.Sprintf(" %10d", 1+2*i), fmt.Sprintf("%d: '%s'", i+1, text)
	}
	file(t, folder, "a.dbt", blocks(512, "\x00", memos))
	db := open(t, file(t, folder, "a.dbf", dbfOf(0x83, 1, []dbfField{{name: "NOTE", kind: 'M', width: 10}}, records...)))
	_, rows, _ := table(t, db, "a")
	equal(t, "the rows", rows, want)
}

// TestDBFShared holds a file whose every row names one great memo to reading no more than the memo file holds.
func TestDBFShared(t *testing.T) {
	folder := t.TempDir()
	records := make([]string, 3000)
	for i := range records {
		records[i] = "          1"
	}
	file(t, folder, "a.fpt", be32(2)+"\x00\x00\x40\x00"+strings.Repeat("\x00", 0x4000-8)+be32(1)+be32(4<<20)+strings.Repeat("x", 4<<20))
	db := open(t, file(t, folder, "a.dbf", dbfOf(0xF5, 3, []dbfField{{name: "M", kind: 'M', width: 10}}, records...)))
	_, rows, _ := table(t, db, "a")
	given := 0
	for _, r := range rows {
		given += min(1, strings.Count(r, "x"))
	}
	if len(rows) != 1000 || given == 0 || given > 2 {
		t.Errorf("%d rows, %d with the memo", len(rows), given)
	}
}

// TestDBFParallel reads a file of many pieces, some of its rows deleted, by its numbers.
func TestDBFParallel(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	const count = 60_000
	var records []string
	live, sum := []int{}, 0
	for i := range count {
		mark, n := " ", rng.IntN(1000)
		if rng.IntN(5) == 0 {
			mark = "*"
		} else {
			live, sum = append(live, i+1), sum+n
		}
		records = append(records, fmt.Sprintf("%s%8d%-60s%5d", mark, i+1, "r\x81w "+strconv.Itoa(i+1), n))
	}
	path := filepath.Join(t.TempDir(), "big.dbf")
	text := dbfOf(3, 2, []dbfField{{name: "ID", kind: 'N', width: 8}, {name: "WHAT", kind: 'C', width: 60}, {name: "N", kind: 'N', width: 5}}, records...)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	db := open(t, dbselectv1.DataFile_builder{Path: &path}.Build())
	_, _, total := table(t, db, "big")
	if total.GetValue() != uint64(len(live)) {
		t.Fatalf("%d rows, want %d", total.GetValue(), len(live))
	}
	for range 50 {
		at := rng.IntN(len(live))
		place, found, err := db.FindRow(t.Context(), "big", uint64(live[at]))
		if err != nil || !found || place != uint64(at) {
			t.Fatalf("row %d is at %d, %v, %v, want %d", live[at], place, found, err, at)
		}
		page, _, err := db.Rows(t.Context(), engine.RowsParams{Schema: "main", Name: "big", Offset: uint64(at), Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		row := page.GetRows()[0]
		if row.GetNumber() != uint64(live[at]) || row.GetCells()[0].GetText() != strconv.Itoa(live[at]) || row.GetCells()[1].GetText() != "rüw "+strconv.Itoa(live[at]) {
			t.Fatalf("place %d holds %v, want row %d", at, row, live[at])
		}
	}
	n, err := db.Count(t.Context(), "main", "big", nil, fmt.Sprintf("(SELECT sum(N) FROM big) = %d", sum))
	if err != nil || n != uint64(len(live)) {
		t.Errorf("SQL's sum is not %d: %d, %v", sum, n, err)
	}
}

func TestPreviewDBF(t *testing.T) {
	var records []string
	for i := range 500 {
		records = append(records, fmt.Sprintf(" %-8d", i))
	}
	records[400] = " caf\x82    "
	plain := dbfOf(3, 1, []dbfField{{name: "T", kind: 'C', width: 8}}, records[:100]...)
	for name, c := range map[string]struct {
		text, want string
		rows       int
	}{
		"a letter outside ASCII": {dbfOf(3, 1, []dbfField{{name: "T", kind: 'C', width: 8}}, records...), "401 café", 1},
		"none":                   {plain, "1 0", 20},
	} {
		t.Run(name, func(t *testing.T) {
			f := file(t, t.TempDir(), "a.dbf", c.text)
			preview, err := previewDBF(t.Context(), f.GetPath(), nil, 20)
			if err != nil || len(preview.GetResult().GetRows()) != c.rows {
				t.Fatalf("%v, %v", preview, err)
			}
			if r := preview.GetResult().GetRows()[0]; fmt.Sprint(r.GetNumber(), " ", r.GetCells()[0].GetText()) != c.want {
				t.Errorf("the first row is %v, want %s", r, c.want)
			}
		})
	}
}
