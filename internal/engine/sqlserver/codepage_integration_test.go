package sqlserver

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bakfile"
)

// pagedCollations are one collation of each code page that SQL Server has, and noLetter what it reads for a pair of bytes
// that is no character of the page.
var pagedCollations = map[int]struct{ collation, noLetter string }{
	437: {"SQL_Latin1_General_CP437_CI_AS", ""}, 850: {"SQL_Latin1_General_CP850_CI_AS", ""}, 874: {"Thai_CI_AS", ""},
	932: {"Japanese_CI_AS", "・"}, 936: {"Chinese_PRC_CI_AS", "?"}, 949: {"Korean_Wansung_CI_AS", "?"}, 950: {"Chinese_Taiwan_Stroke_CI_AS", "?"},
	1250: {"Polish_CI_AS", ""}, 1251: {"Cyrillic_General_CI_AS", ""}, 1252: {"Latin1_General_CI_AS", ""}, 1253: {"Greek_CI_AS", ""}, 1254: {"Turkish_CI_AS", ""},
	1255: {"Hebrew_CI_AS", ""}, 1256: {"Arabic_CI_AS", ""}, 1257: {"Lithuanian_CI_AS", ""}, 1258: {"Vietnamese_CI_AS", ""},
}

// TestCodePages reads every character of every code page from the server and from its backup, those a customer defined
// among them, and writes every character there is to each: what the app says a page holds comes back, and nothing else.
func TestCodePages(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, _, url string) {
		db, run, take := backedUp(t, url, "dbselect_codepages")
		run(`SELECT n INTO numbers FROM (SELECT TOP (65536) CONVERT(INT, ROW_NUMBER() OVER (ORDER BY (SELECT NULL))) - 1 AS n
			FROM sys.all_columns a CROSS JOIN sys.all_columns b) numbered`)
		for _, number := range slices.Sorted(maps.Keys(pagedCollations)) {
			page := pagedCollations[number]
			run(fmt.Sprintf("CREATE TABLE read_%d (b VARBINARY(2), v VARCHAR(2) COLLATE %s)", number, page.collation))
			run(fmt.Sprintf("INSERT INTO read_%d SELECT CONVERT(BINARY(1), n), CONVERT(BINARY(1), n) FROM numbers WHERE n < 256", number))
			if page.noLetter != "" {
				// Under 81 a byte begins no pair.
				run(fmt.Sprintf("INSERT INTO read_%d SELECT CONVERT(BINARY(2), n), CONVERT(BINARY(2), n) FROM numbers WHERE n >= 0x8100", number))
			}
			run(fmt.Sprintf("CREATE TABLE written_%d (n INT PRIMARY KEY, v VARCHAR(4) COLLATE %s)", number, page.collation))
			run(fmt.Sprintf("INSERT INTO written_%d SELECT n, NCHAR(n) FROM numbers WHERE n NOT BETWEEN 0xD800 AND 0xDFFF", number))
		}
		read := map[string]string{}
		for _, number := range slices.Sorted(maps.Keys(pagedCollations)) {
			page := pagedCollations[number]
			wrong := 0
			fails := func(format string, args ...any) {
				if wrong++; wrong <= 5 {
					t.Errorf("code page %d: "+format, append([]any{number}, args...)...)
				}
			}
			rows, err := db.QueryContext(t.Context(), fmt.Sprintf("SELECT CONVERT(VARCHAR(4), b, 2), v, CONVERT(NVARCHAR(4), v) FROM read_%d", number))
			if err != nil {
				t.Fatal(err)
			}
			scan(t, rows, func(b, v, server string) {
				read[fmt.Sprintf("read_%d %s", number, b)] = v
				// A byte that begins a pair is no character alone, and a zero is no second byte.
				if v != server && (v != "\uFFFD" || strings.TrimSuffix(server, "\x00") != page.noLetter) {
					fails("%s is read as %+q, and the server reads %+q", b, v, server)
				}
			})
			has := holds(number)
			rows, err = db.QueryContext(t.Context(), fmt.Sprintf("SELECT CONVERT(VARCHAR(8), n), v, CONVERT(NVARCHAR(4), v) FROM written_%d", number))
			if err != nil {
				t.Fatal(err)
			}
			scan(t, rows, func(n, v, server string) {
				var r rune
				if _, err := fmt.Sscan(n, &r); err != nil {
					t.Fatal(err)
				}
				if kept := server == string(r); kept != has(r) || kept && v != server {
					fails("%U comes back as %+q, and is said to be held: %v", r, v, has(r))
				}
			})
		}

		d, err := bakfile.Open(t.Context(), take("full", 1, "NO_COMPRESSION"), bakfile.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		wrong, compared := 0, 0
		for _, table := range d.Tables {
			if !strings.HasPrefix(table.Name, "read_") {
				continue
			}
			rows, err := table.Scan(t.Context(), 0)
			if err != nil {
				t.Fatal(err)
			}
			for rows.Next(t.Context()) {
				b, err := rows.Value(0)
				if err != nil {
					t.Fatal(err)
				}
				at := table.Name + " " + strings.ToUpper(hex.EncodeToString(b.Bytes))
				v, err := rows.Value(1)
				if err != nil {
					t.Fatal(err)
				}
				compared++
				if string(v.Bytes) != read[at] {
					if wrong++; wrong <= 10 {
						t.Errorf("%s is %+q in the backup, and %+q on the server", at, v.Bytes, read[at])
					}
				}
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			rows.Close()
		}
		if compared != len(read) {
			t.Errorf("the backup has %d texts of %d", compared, len(read))
		}
	})
}

func scan(t *testing.T, rows *sql.Rows, each func(a, b, c string)) {
	t.Helper()
	defer rows.Close()
	for rows.Next() {
		var a, b, c string
		if err := rows.Scan(&a, &b, &c); err != nil {
			t.Fatal(err)
		}
		each(a, b, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}
