package sqlite

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/sshtest"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// farHere is a file opened both ways: by the app's own SQLite, and through this machine's sqlite3.
func farHere(t *testing.T, statements ...string) (near, far *DB, file string) {
	t.Helper()
	shell := shellHere(t)
	near, file = made(t, statements)
	return near, openShellOn(t, engine.Params{File: file, PoolSize: 3}, shell), file
}

// made is a new file the statements were run in.
func made(t *testing.T, statements []string) (*DB, string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "far.db")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	near := openHere(t, file)
	for _, statement := range statements {
		if _, err := near.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return near, file
}

// shellSince reports a sqlite3 of 3.minor or later.
func shellSince(t *testing.T, minor int) bool {
	t.Helper()
	out, err := exec.Command(shellHere(t), "-version").Output()
	if err != nil {
		t.Fatal(err)
	}
	var major, got int
	if _, err := fmt.Sscanf(string(out), "%d.%d", &major, &got); err != nil {
		t.Fatal(err)
	}
	return got >= minor
}

func openHere(t *testing.T, file string) *DB {
	t.Helper()
	db, err := Driver{}.Open(t.Context(), engine.Params{File: file})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(*DB)
}

// failure is what a run was refused with.
func (e events) failure() *dbselectv1.QueryError {
	for _, ev := range e {
		if ev.HasFailed() {
			return ev.GetFailed().GetError()
		}
	}
	return nil
}

// told are a run's columns and rows, and what refused it, without what differs from one run to the next.
func told(e events) string {
	var b strings.Builder
	for _, ev := range e {
		switch {
		case ev.HasColumns():
			for _, c := range ev.GetColumns().GetColumns() {
				fmt.Fprintf(&b, "%q %s|", c.GetName(), c.GetDataType())
			}
		case ev.HasRows():
			for _, r := range ev.GetRows().GetRows() {
				b.WriteString("\n")
				for _, c := range r.GetCells() {
					raw, _ := proto.MarshalOptions{Deterministic: true}.Marshal(c)
					fmt.Fprintf(&b, "%q|", raw)
				}
			}
		case ev.HasFailed():
			b.WriteString("failed " + ev.GetFailed().GetError().GetMessage())
		case ev.HasDone():
			fmt.Fprintf(&b, "\n%d rows", ev.GetDone().GetRowCount())
		}
	}
	return b.String()
}

// A line that starts with a dot is the shell's own command, which runs programs and writes files: a statement must
// leave none for it, whatever it holds.
func TestShellCommands(t *testing.T) {
	near, far, file := farHere(t, "CREATE TABLE t (v)")
	dir := filepath.Dir(file)
	mark := filepath.Join(dir, "ran")
	command := ".shell touch " + mark
	tests := map[string]struct {
		sql string
		// refused is one the app's own SQLite would run.
		refused bool
	}{
		"alone":                                  {sql: command},
		"after a line":                           {sql: "\n" + command},
		"after a comment":                        {sql: "-- a\n/* b */\n" + command},
		"after a statement":                      {sql: "SELECT 1;\n" + command},
		"after a statement and a comment":        {sql: "SELECT 1; -- a\n" + command},
		"in a text":                              {sql: "SELECT '\n" + command + "\n'"},
		"in a text, after a semicolon":           {sql: "SELECT ';\n" + command + "\n'"},
		"in a text, after a carriage return":     {sql: "SELECT ';\r\n" + command + "\r\n'"},
		"in a name":                              {sql: "SELECT 1 AS \";\n" + command + "\n\""},
		"in a bracketed name":                    {sql: "SELECT 1 AS [;\n" + command + "\n]"},
		"in a name in backticks":                 {sql: "SELECT 1 AS `;\n" + command + "\n`"},
		"in a comment":                           {sql: "SELECT 1 /* ;\n" + command + "\n*/"},
		"in a comment never closed":              {sql: "SELECT 1; /*\n" + command + "\n"},
		"after a comment that ends at a slash":   {sql: "SELECT 1 /*/;\n" + command + "\n*/"},
		"after a slash alone":                    {sql: "SELECT 4\n/\n" + command + "\n, 2"},
		"after a go alone":                       {sql: "SELECT 4 AS\ngo\n" + command},
		"after a GO alone and a comment":         {sql: "SELECT 4 AS\nGO -- a\n" + command},
		"in a variable's parentheses":            {sql: "SELECT $a(';\n" + command + "\n'"},
		"in a variable's parentheses, closed":    {sql: "SELECT $a(;\n" + command + "\n)"},
		"after a quote never closed":             {sql: "SELECT 'a;\n" + command},
		"after a trigger that sees no end":       {sql: "CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT 1;\n" + command + "\nEND"},
		"in a trigger, after an end":             {sql: "CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT 1; END;\n" + command},
		"in a trigger, a case's end":             {sql: "CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT CASE WHEN 1 THEN 2; END;\n" + command + "\nEND"},
		"after an explained trigger":             {sql: "EXPLAIN CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT 1; END;\n" + command},
		"after a semicolon and a form feed":      {sql: "SELECT 1;\f\n" + command},
		"after a semicolon and a vertical tab":   {sql: "SELECT 1;\v\n" + command},
		"after a zero byte":                      {sql: "SELECT 1;\x00\n" + command},
		"after a semicolon and a no-break space": {sql: "SELECT 1;\u00a0\n" + command},
		"a comment sign":                         {sql: "#\n" + command},
		"after a hash":                           {sql: "SELECT 1;\n#\n" + command},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			// A console takes one statement as it is given it, with no splitting of it before.
			conn, err := far.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			got, farErr := firsts(conn, tt.sql)
			if _, err := os.Stat(mark); err == nil {
				t.Fatal("the server ran a command out of a statement")
			}
			// The session still answers what it is asked, and not what came before.
			if after, err := firsts(conn, "SELECT 'after'"); err != nil || !slices.Equal(after, []string{"after"}) {
				t.Fatalf("the next statement: %q, %v", after, err)
			}
			nearConn, err := near.db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = nearConn.Close() }()
			if want, err := firsts(nearConn, tt.sql); err == nil && farErr == nil && !slices.Equal(got, want) {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

// firsts are the first column of what one statement returns.
func firsts(conn *sql.Conn, query string) ([]string, error) {
	rows, err := conn.QueryContext(context.Background(), query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		into := make([]any, len(columns))
		values := make([]sql.NullString, len(columns))
		for i := range into {
			into[i] = &values[i]
		}
		if err := rows.Scan(into...); err != nil {
			return nil, err
		}
		out = append(out, values[0].String)
	}
	return out, rows.Err()
}

// The shell adds functions that read and write the server's files, which no statement may call, in any spelling.
func TestShellFunctions(t *testing.T) {
	_, far, file := farHere(t, "CREATE TABLE t (v)")
	dir := filepath.Dir(file)
	mark := filepath.Join(dir, "written")
	tests := map[string]string{
		"writefile":             "SELECT writefile('%s', 'x')",
		"in capitals":           "SELECT WriteFile('%s', 'x')",
		"in double quotes":      `SELECT "writefile"('%s', 'x')`,
		"in brackets":           "SELECT [writefile]('%s', 'x')",
		"in backticks":          "SELECT `writefile`('%s', 'x')",
		"with a space":          "SELECT writefile ('%s', 'x')",
		"with a comment":        "SELECT writefile/**/('%s', 'x')",
		"with a line":           "SELECT writefile -- a\n('%s', 'x')",
		"in a trigger":          "CREATE TRIGGER x AFTER INSERT ON t BEGIN SELECT writefile('%s', 'x'); END",
		"in a default":          "CREATE TABLE u (v DEFAULT (writefile('%s', 'x')))",
		"in a write":            "INSERT INTO t VALUES (writefile('%s', 'x'))",
		"in a SQL text":         "SELECT * FROM sha3_query('SELECT writefile(''%s'', ''x'')')",
		"in a variable":         "SELECT $a('), writefile('%s','x') --')",
		"edit":                  "SELECT edit('x', 'touch %s')",
		"readfile":              "SELECT readfile('/etc/passwd') || '%s'",
		"load_extension":        "SELECT load_extension('%s')",
		"fsdir":                 "SELECT name FROM fsdir('%s')",
		"fsdir, no parenthesis": "SELECT name, '%s' FROM fsdir WHERE path = '/etc'",
		"fsdir in quotes":       `SELECT name, '%s' FROM "fsdir" WHERE path = '/etc'`,
		"fsdir as a text":       "SELECT name, '%s' FROM 'fsdir' WHERE path = '/etc'",
		"zipfile":               "SELECT name FROM zipfile('%s')",
	}
	for name, statement := range tests {
		for _, readOnly := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, read-only %v", name, readOnly), func(t *testing.T) {
				got := run(t, far, engine.ExecParams{SQL: fmt.Sprintf(statement, mark), MaxRows: 1, ReadOnly: readOnly})
				if got.failure() == nil {
					t.Errorf("events = %s: %v", got.kinds(), got)
				}
				if _, err := os.Stat(mark); err == nil {
					t.Error("a statement wrote a file")
				}
			})
		}
	}

	t.Run("a name alone is a name", func(t *testing.T) {
		if got := run(t, far, engine.ExecParams{SQL: "SELECT 1 AS writefile, 'writefile(' AS edit", MaxRows: 1}); got.failure() != nil {
			t.Error(got.failure())
		}
	})
}

// A query an AI client sends is held read-only by the server's sqlite3: every write is SQLite's own to refuse.
func TestShellReadOnly(t *testing.T) {
	_, far, file := farHere(t, "CREATE TABLE t (v)", "INSERT INTO t VALUES ('kept')", "PRAGMA journal_mode = WAL")
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(file), "other.db")
	for _, statement := range []string{
		"INSERT INTO t VALUES ('no')",
		"UPDATE t SET v = 'no'",
		"DELETE FROM t",
		"WITH a AS (SELECT 1) INSERT INTO t SELECT * FROM a",
		"DROP TABLE t",
		"CREATE TABLE u (v)",
		"CREATE TEMP TABLE u (v)",
		"VACUUM",
		"VACUUM INTO '" + other + "'",
		"ATTACH '" + other + "' AS other",
		"PRAGMA user_version = 7",
		"PRAGMA application_id = 7",
	} {
		t.Run(statement, func(t *testing.T) {
			got := run(t, far, engine.ExecParams{SQL: statement, MaxRows: 1, ReadOnly: true})
			if got.failure() == nil && !strings.HasPrefix(statement, "PRAGMA") {
				t.Errorf("events = %s: %v", got.kinds(), got)
			}
			if _, err := os.Stat(other); err == nil {
				t.Error("a read-only statement made a file")
			}
		})
	}
	if after, err := os.ReadFile(file); err != nil || string(after) != string(before) {
		t.Errorf("the file changed: %v", err)
	}

	console, err := far.Console(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	run := func(sql string, readOnly bool) events {
		return runOn(t, console, engine.ExecParams{SQL: sql, MaxRows: 1, ReadOnly: readOnly})
	}
	// A shell whose -safe lets a query write a file is given none to hold.
	held := run("SELECT 1", true).failure()
	if safe := shellSince(t, 40); safe != (held == nil) {
		t.Fatalf("a read-only query: %v, where -safe holds: %v", held, safe)
	}
	if held != nil {
		return
	}
	run("PRAGMA query_only = OFF", true)
	if run("INSERT INTO t VALUES ('no')", true).failure() == nil {
		t.Error("a write followed a query_only taken back")
	}
	if got := run("INSERT INTO t VALUES ('yes')", false).failure(); got != nil {
		t.Errorf("a write after a read-only query: %v", got)
	}
}

// A path is data: a name holds what a shell reads, and none of it runs, whichever shell the user logs in with.
func TestShellPaths(t *testing.T) {
	shell := shellHere(t)
	logins := map[string][]string{"sh": {"/bin/sh"}}
	for _, name := range []string{"bash", "dash", "zsh", "ksh", "fish", "tcsh", "csh"} {
		if path, err := exec.LookPath(name); err == nil {
			logins[name] = []string{path}
		}
	}
	if path, err := exec.LookPath("busybox"); err == nil {
		logins["busybox"] = []string{path, "sh"}
	}
	names := []string{
		"plain.db", "two words.db", " led by a space", "ends with one ", "it's.db", `"quoted".db`, "$(touch ran).db", "`touch ran`.db",
		"; touch ran;.db", "a && touch ran.db", "a | touch ran", "> ran", "$HOME.db", "${IFS}.db", "-readonly", "-cmd", "--help", "~", "~root", "*", "?", "[a-z].db",
		"!!.db", "!touch.db", "%2e%2e.db", "100%.db", `back\slash.db`, `\0101.db`, `\c.db`, "a\nb.db", "ends with a line\n", "a\ttab.db", "a\rb.db", "é😀.db", "not \xff utf-8.db",
		"a?mode=memory", "a#b.db", "file:x.db", ":memory:", "^a^b.db", "{a,b}.db", "\x01.db", "a=b.db", "dbselect_ ok 1 safe.db",
	}
	for login, args := range logins {
		t.Run(login, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range names {
				file := filepath.Join(dir, name)
				if err := os.WriteFile(file, nil, 0o600); err != nil {
					t.Fatalf("%q: %v", name, err)
				}
				db, err := openFar(t.Context(), engine.Params{File: file}, file, startHere(t, shell, args...))
				if err != nil {
					t.Errorf("%q: %v", name, err)
					continue
				}
				_, err = db.db.ExecContext(t.Context(), "CREATE TABLE made (v)")
				db.Close()
				if err != nil {
					t.Errorf("%q: %v", name, err)
				}
				if stat, err := os.Stat(file); err != nil || stat.Size() == 0 {
					t.Errorf("%q was not the file written: %v", name, err)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if !slices.Contains(names, entry.Name()) {
					t.Errorf("a path made %q", entry.Name())
				}
			}
		})
	}
}

func TestShellRefusals(t *testing.T) {
	shell := shellHere(t)
	dir := t.TempDir()
	write := func(name, content string, mode os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	empty := write("empty.db", "", 0o600)
	fake := func(says string) string { return write("sqlite3-"+says, "#!/bin/sh\necho "+says+"\n", 0o700) }
	tests := map[string]struct {
		shell, file, want, code string
		login                   []string
	}{
		"no file":            {file: filepath.Join(dir, "typo.db"), want: "there is no file at " + dir + "/typo.db on the server"},
		"a directory":        {file: dir, want: "is a directory"},
		"not a database":     {file: write("notes.txt", strings.Repeat("not a database\n", 400), 0o600), want: "file is not a database", code: "SQLITE_NOTADB"},
		"another user's":     {file: "~root/app.db", want: "names another user's home directory"},
		"a zero byte":        {file: "a\x00b", want: "zero byte"},
		"no sqlite3":         {shell: "none", file: empty, want: "the server has no sqlite3 this user can run"},
		"too old":            {shell: fake("3.7.17"), file: empty, want: "the server's sqlite3 is 3.7.17, and dbSelect needs 3.31 or later"},
		"no shell":           {login: []string{"/bin/echo", "This account is not available."}, file: empty, want: "ran no command for this user"},
		"a silent shell":     {login: []string{"/bin/true"}, file: empty, want: "it said nothing"},
		"a file by its home": {file: "typo.db", want: "there is no file at typo.db"},
	}
	if os.Geteuid() != 0 {
		tests["not readable"] = struct {
			shell, file, want, code string
			login                   []string
		}{file: write("secret.db", "", 0), want: "this user may not read"}
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			path, login := shell, []string{"/bin/sh"}
			switch tt.shell {
			case "":
			case "none":
				if _, err := os.Stat("/usr/bin/sqlite3"); err == nil {
					t.Skip("this machine's own PATH has a sqlite3")
				}
				path = ""
			default:
				path = tt.shell
			}
			if tt.login != nil {
				login = tt.login
			}
			db, err := openFar(t.Context(), engine.Params{File: tt.file}, tt.file, startHere(t, path, login...))
			if err == nil {
				db.Close()
				t.Fatal("it opened")
			}
			said := Driver{}.Describe(err)
			if said == nil || !strings.Contains(said.GetMessage(), tt.want) || said.GetCode() != tt.code {
				t.Errorf("err = %v", said)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "typo.db")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a mistyped path made a file: %v", err)
	}
}

// What an undo keeps, and what a comparison of data reads, is each value to its last byte.
func TestShellKeptValues(t *testing.T) {
	near, far, _ := farHere(t, "CREATE TABLE v (id INTEGER PRIMARY KEY, a, r REAL, n NUMERIC, d DATE)")
	r := rand.New(rand.NewPCG(5, 6))
	for _, value := range []any{nil, "", "a\x00b", "it's\r\n", []byte{0, 1}, int64(1 << 62), 1e300, 5e-324, 0.1, -0.2185508824144140, "ieee754(1,2)"} {
		if _, err := near.db.ExecContext(t.Context(), "INSERT INTO v (a, r, n, d) VALUES (?, ?, ?, ?)", value, value, value, value); err != nil {
			t.Fatal(err)
		}
	}
	for range 300 {
		f := (r.Float64() - 0.5) * math.Pow(10, float64(r.IntN(600)-300))
		if _, err := near.db.ExecContext(t.Context(), "INSERT INTO v (a, r) VALUES (?, ?)", f, f); err != nil {
			t.Fatal(err)
		}
	}
	read := func(db *DB, kept bool) []string {
		table, err := db.DataTable(t.Context(), Schema, "v")
		if err != nil {
			t.Fatal(err)
		}
		columns := table.Columns
		if kept {
			for i, c := range columns {
				columns[i] = *c.Exact
			}
		}
		reader, err := db.DataReader(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		var out []string
		err = reader.ReadData(t.Context(), engine.DataStatement{SQL: "SELECT " + dataDialect.ReadColumns(columns) + " FROM v ORDER BY id"}, columns, func(row [][]byte) error {
			out = append(out, fmt.Sprintf("%q", row))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, kept := range []bool{true, false} {
		got, want := read(far, kept), read(near, kept)
		for i := range want {
			if at(got, i) != want[i] {
				t.Errorf("kept %v\n got %s\nwant %s", kept, at(got, i), want[i])
			}
		}
	}
}

// A named parameter is written into the text the shell is sent, and nothing may tell it from one SQLite binds.
func TestShellParameters(t *testing.T) {
	near, far, file := farHere(t, "CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT, n NUMERIC, b)",
		"INSERT INTO t (v, n, b) VALUES ('b', 2, 2), ('a', 1, '1'), ('2', 3, NULL)", "CREATE TABLE x (y)")
	ran := filepath.Join(filepath.Dir(file), "ran")
	auto := dbselectv1.ParameterType_PARAMETER_TYPE_AUTO
	str := dbselectv1.ParameterType_PARAMETER_TYPE_TEXT
	tests := map[string]struct {
		sql, value string
		kind       dbselectv1.ParameterType
		since      int
		// own is a refusal in the transport's own words.
		own bool
	}{
		"a column's name":             {sql: "SELECT :v, upper(:v), 1 + :v AS c", value: "2"},
		"a column's name, of no rows": {sql: "SELECT :v, upper(:v) WHERE 0", value: "it's"},
		"a value like the text sent":  {sql: "SELECT :v", value: "CASE WHEN 1 THEN 1 END", kind: str},
		"an order is no column":       {sql: "SELECT v FROM t ORDER BY :v, id", value: "1"},
		"a group is no column":        {sql: "SELECT count(*), v FROM t GROUP BY :v", value: "2"},
		"an order past the columns":   {sql: "SELECT v FROM t ORDER BY :v, id", value: "9"},
		"a table":                     {sql: "SELECT * FROM :v", value: "x", kind: str},
		"a table, after a case":       {sql: "SELECT CASE WHEN 1 THEN 2 END FROM :v", value: "x", kind: str},
		"a table, after more bytes":   {sql: "/* ü */ SELECT 'ü' FROM :v", value: "x", kind: str},
		"a table, after a value":      {sql: "SELECT :v FROM :v", value: "x", kind: str},
		"a name":                      {sql: "SELECT 1 AS :v", value: "x", kind: str},
		"a name with no AS":           {sql: "SELECT 1 :v", value: "x", kind: str},
		"a column":                    {sql: "SELECT v FROM t WHERE :v = 'v'", value: "v", kind: str},
		"a list":                      {sql: "SELECT v FROM t WHERE v IN :v", value: "a", kind: str},
		"a list of one":               {sql: "SELECT v FROM t WHERE v IN (:v)", value: "a", kind: str},
		"a pragma":                    {sql: "PRAGMA user_version = :v", value: "7"},
		"a mistake after it":          {sql: "SELECT :v, nope FROM t", value: "é"},
		"a mistake around it":         {sql: "SELECT nope, :v FROM t", value: "é"},
		"a syntax error after it":     {sql: "SELECT :v FROM FROM t", value: "é"},
		"a text column":               {sql: "SELECT id FROM t WHERE v = :v", value: "2"},
		"a number's column":           {sql: "SELECT id FROM t WHERE n = :v", value: "2", kind: str},
		"a column of no type":         {sql: "SELECT id FROM t WHERE b = :v", value: "2", kind: str},
		"a column of no type, number": {sql: "SELECT id FROM t WHERE b = :v", value: "2"},
		"a word that touches it":      {sql: "SELECT id FROM t ORDER BY id LIMIT:v", value: "1"},
		"a sign":                      {sql: "SELECT -:v, - :v, 1-:v", value: "-2"},
		"the least number":            {sql: "SELECT :v, typeof(:v)", value: "-9223372036854775808"},
		"a real":                      {sql: "SELECT :v, typeof(:v)", value: "5.0"},
		"a limit":                     {sql: "SELECT id FROM t ORDER BY id LIMIT :v OFFSET :v", value: "1"},
		"a limit of text":             {sql: "SELECT id FROM t ORDER BY id LIMIT :v", value: "x", kind: str},
		"a pattern":                   {sql: "SELECT id FROM t WHERE v LIKE :v ESCAPE 'z' COLLATE NOCASE", value: "%A", kind: str},
		"a collation":                 {sql: "SELECT :v COLLATE NOCASE = 'A', :v IS NULL, :v BETWEEN :v AND :v", value: "a", kind: str},
		"a window's frame":            {sql: "SELECT sum(n) OVER (ORDER BY id ROWS :v PRECEDING) FROM t", value: "1"},
		"a function's place":          {sql: "SELECT value FROM json_each(:v)", value: "[1,2]", kind: str, since: 38},
		"beside a column's text":      {sql: "SELECT v FROM (SELECT v FROM t UNION ALL SELECT :v) WHERE v = 2", value: "2", kind: str, since: 41},
		"beside a column's number":    {sql: "SELECT n FROM (SELECT n FROM t UNION ALL SELECT :v) WHERE n = '2'", value: "2", since: 41},
		"a line of the shell's":       {sql: "SELECT :v", value: "';\n.shell touch " + ran + "\n"},
		"a carriage return":           {sql: "SELECT :v, length(:v), hex(:v)", value: "a\r\nb\r"},
		"two statements":              {sql: "SELECT 1; SELECT :v", value: "2"},
		"in a text and a comment":     {sql: "SELECT ':v' /* :v */, 2 AS \":v\", :v", value: "2"},
		"an unnamed one beside it":    {sql: "SELECT ?, :v", value: "2"},
		"a numbered one beside it":    {sql: "SELECT ?1, :v", value: "2"},
		"another's sign beside it":    {sql: "SELECT @v, $v, :v", value: "2"},
		"a check":                     {sql: "CREATE TABLE u (a CHECK (a > :v))", value: "2", own: true},
		"a view":                      {sql: "CREATE VIEW u AS SELECT :v AS a", value: "2", own: true},
		"a trigger":                   {sql: "CREATE TRIGGER u AFTER INSERT ON t BEGIN DELETE FROM t WHERE id = :v; END", value: "2"},
		"a default":                   {sql: "ALTER TABLE t ADD COLUMN u DEFAULT (:v)", value: "2", own: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if tt.since > 0 && !shellSince(t, tt.since) {
				t.Skip("an earlier SQLite answers this in its own way")
			}
			kind := cmp.Or(tt.kind, auto)
			p := engine.ExecParams{SQL: tt.sql, MaxRows: 10, AskParameters: true, Parameters: []*dbselectv1.QueryParameter{enginetest.Param("v", kind, tt.value)}}
			want, got := run(t, near, p), run(t, far, p)
			g, w := got.failure(), want.failure()
			if tt.own {
				if g == nil || w == nil || !strings.HasPrefix(g.GetHint(), "This kind of statement takes no parameters") {
					t.Errorf("got  %v\nwant %v", g, w)
				}
				return
			}
			if told(got) != told(want) {
				t.Errorf("got  %s\nwant %s", told(got), told(want))
			}
			position := w.GetPosition()
			if strings.HasPrefix(w.GetMessage(), "no such column") && !shellSince(t, 39) {
				position = 0
			}
			if g.GetPosition() != position || g.GetHint() != w.GetHint() {
				t.Errorf("got  %v\nwant %v", g, w)
			}
		})
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("a value ran a command")
	}
	made := engine.ExecParams{SQL: "CREATE TABLE u AS SELECT :v", MaxRows: 1, AskParameters: true, Parameters: []*dbselectv1.QueryParameter{enginetest.Param("v", str, "x")}}
	if run(t, far, made).failure() == nil {
		t.Error("a table was made with a column named by the text sent")
	}
}

func TestShellColumns(t *testing.T) {
	_, far, _ := farHere(t, "CREATE TABLE v (id INTEGER PRIMARY KEY, a)", "INSERT INTO v VALUES (1, 2)")
	for _, where := range []string{"", " WHERE 0"} {
		got := run(t, far, engine.ExecParams{SQL: "SELECT id, id, a AS id, a FROM v" + where, MaxRows: 1})
		var names []string
		for _, c := range got[1].GetColumns().GetColumns() {
			names = append(names, c.GetName())
		}
		if !slices.Equal(names, []string{"id", "id", "id", "a"}) {
			t.Errorf("columns%s = %q", where, names)
		}
	}
}

// A file its user may only read opens read-only, and a file on a server is not dumped with this machine's sqlite3.
func TestShellInfo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes every file")
	}
	tests := map[string]struct {
		file, dir os.FileMode
		link      bool
		readOnly  bool
	}{
		"its own":              {file: 0o600, dir: 0o700},
		"a file only read":     {file: 0o400, dir: 0o700, readOnly: true},
		"a directory the same": {file: 0o600, dir: 0o500, readOnly: true},
		"a link beside others": {file: 0o600, dir: 0o700, link: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			near, file := made(t, []string{"CREATE TABLE t (v)", "INSERT INTO t VALUES (1)"})
			near.Close()
			dir := filepath.Dir(file)
			if err := errors.Join(os.Chmod(file, tt.file), os.Chmod(dir, tt.dir)); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			if tt.link {
				links := t.TempDir()
				link := filepath.Join(links, "linked.db")
				if err := errors.Join(os.Symlink(file, link), os.Chmod(links, 0o500)); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(links, 0o700) })
				file = link
			}
			db := openShellOn(t, engine.Params{File: file, PoolSize: 2}, shellHere(t))
			if db.Info().ReadOnly != tt.readOnly {
				t.Errorf("read-only = %v", db.Info().ReadOnly)
			}
			if n, err := db.Count(t.Context(), Schema, "t", nil, ""); err != nil || n != 1 {
				t.Errorf("rows = %d: %v", n, err)
			}
			if got := run(t, db, engine.ExecParams{SQL: "INSERT INTO t VALUES (2)", MaxRows: 1}); (got.failure() != nil) != tt.readOnly {
				t.Errorf("a write: %v", got.failure())
			}
			if engine.Has(db, dbselectv1.Capability_CAPABILITY_DUMP_RESTORE) {
				t.Error("it is offered a dump")
			}
			if _, err := db.PlanDump(engine.ToolTarget{Params: engine.Params{File: file, SSH: &sshtunnel.Params{}}}, nil); !errors.Is(err, engine.ErrUnsupported) {
				t.Errorf("a dump: %v", err)
			}
		})
	}
}

// Every value reads as the app's own SQLite reads it, in each encoding a database has.
func TestShellValues(t *testing.T) {
	queries := []string{
		"SELECT * FROM v ORDER BY id",
		"SELECT * FROM v WHERE 0",
		"SELECT id, a AS 'it''s', a AS \"two\nlines\", a AS \"é, 'x'\" FROM v ORDER BY 1",
		"SELECT a, typeof(a), length(a), hex(a) FROM v WHERE typeof(a) <> 'real' ORDER BY id",
		"WITH w AS (SELECT a FROM v) SELECT * FROM w ORDER BY 1",
		"VALUES (1, 'a'), (2, NULL)",
		"SELECT 1 AS n -- a comment",
		"SELECT count(*), max(id) FROM v",
		"SELECT no_such FROM v",
		"SELECT a FROM v ORDER BY",
		"SELECT 'é' FORM v",
		"PRAGMA table_info(v)",
		"SELECT a || 'x' || a FROM v WHERE typeof(a) = 'text' ORDER BY id",
	}
	for _, encoding := range []string{"UTF-8", "UTF-16le", "UTF-16be"} {
		t.Run(encoding, func(t *testing.T) {
			statements := []string{"PRAGMA encoding = '" + encoding + "'", "CREATE TABLE v (id INTEGER PRIMARY KEY, a)"}
			if encoding != "UTF-8" && !shellSince(t, 40) {
				near, file := made(t, statements)
				near.Close()
				if _, err := openFar(t.Context(), engine.Params{File: file}, file, startHere(t, shellHere(t), "/bin/sh")); err == nil || !strings.Contains(err.Error(), "UTF-16") {
					t.Fatalf("err = %v", err)
				}
				return
			}
			near, far, _ := farHere(t, statements...)
			for i, value := range []any{
				nil, "", "a", "it's", `"`, "a\nb", "a\r\nb", "\r", "\r\n", "a\x00b", "\x00", "a\x00\r\n'b\x00", "é\x00😀", "\ufeff\x00", "\ufeffa",
				"'", "''", ",", "NULL", "x'00'", "#dbselect_", "\n#", "\x1b[31m\x7f\x01", "\\n", "%s", strings.Repeat("long ' text\n", 20000),
				int64(0), int64(-1), int64(1<<63 - 1), int64(-1 << 63), 1.5, 0.1, 1e15, 1e16, 1e17, 1e18, 123456789012345.6, 1e-5, 0.0001, -0.00012345, 1e300, 5e-324, 1.7976931348623157e308,
				[]byte{}, []byte{0, 1, 0xff}, []byte("\ufefftext"),
			} {
				if _, err := near.db.ExecContext(t.Context(), "INSERT INTO v VALUES (?, ?)", int64(i), value); err != nil {
					t.Fatal(err)
				}
			}
			for _, infinite := range []string{"9e999", "-9e999"} {
				if _, err := near.db.ExecContext(t.Context(), "INSERT INTO v (a) VALUES ("+infinite+")"); err != nil {
					t.Fatal(err)
				}
			}
			for _, query := range queries {
				p := engine.ExecParams{SQL: query, MaxRows: 100}
				got, want := strings.Split(told(run(t, far, p)), "\n"), strings.Split(told(run(t, near, p)), "\n")
				for i := range max(len(got), len(want)) {
					if i >= len(got) || i >= len(want) || got[i] != want[i] {
						t.Errorf("%s\n got %.300s\nwant %.300s", query, at(got, i), at(want, i))
					}
				}
			}
		})
	}
}

func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return "nothing"
}

// A float reads as the app's own SQLite writes it, every digit kept, so a row found by one is found.
func TestShellReals(t *testing.T) {
	near, far, _ := farHere(t, "CREATE TABLE f (id INTEGER PRIMARY KEY, v REAL)")
	tx, err := near.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 4000 {
		f := r.Float64() - 0.5
		switch i % 6 {
		case 0:
			f = math.Round(f*1e9) / 1e3
		case 1:
			f = math.Round(f * 1e18)
		case 2:
			f = f * math.Pow(10, float64(r.IntN(600)-300))
		case 3:
			f = float64(r.IntN(1000)+1) * math.Pow(10, float64(r.IntN(40)-20))
		case 4:
			f = math.Float64frombits(r.Uint64())
		}
		if _, err := tx.Exec("INSERT INTO f (v) VALUES (?)", f); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	read := engine.ExecParams{SQL: "SELECT v FROM f ORDER BY id", MaxRows: 5000}
	got, want := strings.Split(told(run(t, far, read)), "\n"), strings.Split(told(run(t, near, read)), "\n")
	if len(got) != len(want) {
		t.Fatalf("%d rows, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got %q, want %q", got[i], want[i])
		}
	}
}

// A program on the server writes the file while it is open here: neither loses a row, and one that waits too long is
// told the file is locked.
func TestShellBesideAWriter(t *testing.T) {
	for _, mode := range []string{"WAL", "DELETE"} {
		t.Run(mode, func(t *testing.T) {
			// Each waits out a busy file's five seconds.
			t.Parallel()
			near, far, _ := farHere(t, "PRAGMA journal_mode = "+mode, "CREATE TABLE t (id INTEGER PRIMARY KEY, who TEXT, n INTEGER)",
				"INSERT INTO t VALUES (1, 'shared', 0)")
			const each = 20
			once := func(db *DB, who string) error {
				tx, err := db.db.BeginTx(context.Background(), nil)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback() }()
				if _, err := tx.Exec("INSERT INTO t (who, n) VALUES (?, 1)", who); err != nil {
					return err
				}
				if _, err := tx.Exec("UPDATE t SET n = n + 1 WHERE id = 1"); err != nil {
					return err
				}
				return tx.Commit()
			}
			write := func(db *DB, who string, done chan<- error) {
				for wrote := 0; wrote < each; {
					err := once(db, who)
					switch {
					case err == nil:
						wrote++
					case describe(err).GetCode() != "SQLITE_BUSY":
						done <- fmt.Errorf("%s: %w", who, err)
						return
					}
				}
				done <- nil
			}
			done := make(chan error, 2)
			go write(near, "app", done)
			go write(far, "here", done)
			for range 2 {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			}
			for name, db := range map[string]*DB{"near": near, "far": far} {
				var n, rows int
				var sound string
				if err := db.db.QueryRowContext(t.Context(), "SELECT n, (SELECT COUNT(*) FROM t WHERE who <> 'shared') FROM t WHERE id = 1").Scan(&n, &rows); err != nil || n != 2*each || rows != 2*each {
					t.Errorf("%s: n = %d, rows = %d: %v", name, n, rows, err)
				}
				if err := db.db.QueryRowContext(t.Context(), "PRAGMA integrity_check").Scan(&sound); err != nil || sound != "ok" {
					t.Errorf("%s: integrity = %q: %v", name, sound, err)
				}
			}

			held, err := near.db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := held.Exec("INSERT INTO t (who) VALUES ('uncommitted')"); err != nil {
				t.Fatal(err)
			}
			if n, err := far.Count(t.Context(), Schema, "t", nil, "who = 'uncommitted'"); err != nil || n != 0 {
				t.Errorf("the app's uncommitted rows seen = %d: %v", n, err)
			}
			started := time.Now()
			got := run(t, far, engine.ExecParams{SQL: "INSERT INTO t (who) VALUES ('waits')", MaxRows: 1})
			if got.failure().GetCode() != "SQLITE_BUSY" || time.Since(started) < busyFor/2 {
				t.Errorf("a write beside another, after %s: %v", time.Since(started), got.failure())
			}
			if err := held.Rollback(); err != nil {
				t.Fatal(err)
			}
			if got := run(t, far, engine.ExecParams{SQL: "INSERT INTO t (who) VALUES ('waits')", MaxRows: 1}).failure(); got != nil {
				t.Errorf("a write after the other: %v", got)
			}
		})
	}
}

// A session that drops rolls back what it had not committed, says so, and never runs the rest of its transaction on
// another session.
func TestShellLost(t *testing.T) {
	near, far, file := farHere(t, "CREATE TABLE t (v)")
	kill := func(t *testing.T, conn *sql.Conn) {
		t.Helper()
		if err := conn.Raw(func(c any) error {
			s := c.(*farConn).s
			s.p.Signal(t.Context(), "KILL", s.pid)
			<-s.p.Exited()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(t *testing.T) uint64 {
		t.Helper()
		n, err := near.Count(t.Context(), Schema, "t", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}

	watched := func(t *testing.T) (*DB, func()) {
		t.Helper()
		start, last := startHere(t, shellHere(t), "/bin/sh"), (*here)(nil)
		db, err := openFar(t.Context(), engine.Params{File: file}, file, func(ctx context.Context, command string) (process, error) {
			p, err := start(ctx, command)
			if err == nil && command == shellCommand {
				last = p.(*here)
			}
			return p, err
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		return db, func() {
			last.Signal(t.Context(), "KILL", last.cmd.Process.Pid)
			<-last.Exited()
		}
	}

	t.Run("in a transaction", func(t *testing.T) {
		conn, err := far.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		tx, err := conn.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec("INSERT INTO t VALUES ('lost')"); err != nil {
			t.Fatal(err)
		}
		kill(t, conn)
		if _, err := tx.Exec("INSERT INTO t VALUES ('alone')"); !errors.Is(err, engine.ErrConnectionLost) || !strings.Contains(err.Error(), "rolled back") {
			t.Errorf("the next statement: %v", err)
		}
		if err := tx.Commit(); err == nil {
			t.Error("the commit of a lost transaction succeeded")
		}
		if n := rows(t); n != 0 {
			t.Errorf("%d rows were kept", n)
		}
	})

	t.Run("in a console's transaction", func(t *testing.T) {
		db, kill := watched(t)
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		runOn(t, console, engine.ExecParams{SQL: "BEGIN", MaxRows: 1})
		runOn(t, console, engine.ExecParams{SQL: "INSERT INTO t VALUES ('lost')", MaxRows: 1})
		kill()
		got := runOn(t, console, engine.ExecParams{SQL: "INSERT INTO t VALUES ('alone')", MaxRows: 1})
		if !strings.Contains(got.failure().GetMessage(), "rolled back") {
			t.Errorf("events = %s: %v", got.kinds(), got)
		}
		if lost := console.(interface{ Lost() bool }).Lost(); !lost {
			t.Error("the console goes on")
		}
		if n := rows(t); n != 0 {
			t.Errorf("%d rows were kept", n)
		}
	})

	t.Run("as it commits", func(t *testing.T) {
		if _, err := near.db.ExecContext(t.Context(), "CREATE TABLE read AS SELECT 1 AS v UNION ALL SELECT 2"); err != nil {
			t.Fatal(err)
		}
		// Rows being read keep the file, which the commit waits for.
		reading, err := near.db.QueryContext(t.Context(), "SELECT v FROM read")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = reading.Close() }()
		if !reading.Next() {
			t.Fatal(reading.Err())
		}
		db, kill := watched(t)
		done := make(chan error, 1)
		go func() {
			_, err := db.ApplyDDL(t.Context(), []engine.Statement{engine.DDL("CREATE TABLE unheard (v)")})
			done <- err
		}()
		for {
			if _, err := os.Stat(file + "-journal"); err == nil {
				break
			}
			select {
			case err := <-done:
				t.Fatalf("the change is over: %v", err)
			case <-time.After(time.Millisecond):
			}
		}
		time.Sleep(busyFor / 10)
		kill()
		if err := <-done; !errors.Is(err, engine.ErrCommitUnheard) {
			t.Errorf("the commit: %v", err)
		}
	})

	t.Run("idle, outside one", func(t *testing.T) {
		conn, err := far.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		kill(t, conn)
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := far.db.ExecContext(t.Context(), "INSERT INTO t VALUES ('kept')"); err != nil {
			t.Errorf("a write on another session: %v", err)
		}
		if n := rows(t); n != 1 {
			t.Errorf("%d rows", n)
		}
	})
}

// The whole way: a login, a command given to the user's shell, and the file at its other end.
func TestOverSSH(t *testing.T) {
	near, file := made(t, []string{"CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)", "INSERT INTO t VALUES (1, 'a')"})
	bin := t.TempDir()
	shell, err := filepath.Abs(shellHere(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shell, filepath.Join(bin, "sqlite3")); err != nil {
		t.Fatal(err)
	}
	home := filepath.Dir(file)
	server := sshtest.NewServer(t)
	server.Run(10, []string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home}, "/bin/sh")
	host, port := server.Use(t)
	driver := Driver{Tunnels: sshtunnel.NewTunnels(slog.New(slog.DiscardHandler))}
	params := engine.Params{File: "~/" + filepath.Base(file), SSH: &sshtunnel.Params{Host: host, Port: port}}
	opened, err := driver.Open(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	db := opened.(*DB)
	if info := db.Info(); info.SSHHost != host || info.File != params.File {
		t.Errorf("info = %+v", info)
	}
	if got := run(t, db, engine.ExecParams{SQL: "SELECT v FROM t", MaxRows: 1}); got.failure() != nil || got[2].GetRows().GetRows()[0].GetCells()[0].GetText() != "a" {
		t.Errorf("events = %s: %v", got.kinds(), got)
	}
	if server.Logins() != 1 {
		t.Errorf("logins = %d", server.Logins())
	}

	t.Run("a cancel stops the statement on the server", func(t *testing.T) {
		done := make(chan events, 1)
		go func() {
			var out events
			_ = engine.Run(context.Background(), db, engine.ExecParams{QueryID: "forever", SQL: "WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n) SELECT COUNT(*) FROM n", MaxRows: 1},
				func(e *dbselectv1.ExecuteQueryResponse) error { out = append(out, e); return nil })
			done <- out
		}()
		for !db.Cancel("forever") {
			time.Sleep(10 * time.Millisecond)
		}
		select {
		case got := <-done:
			if got.failure().GetMessage() != "the statement was cancelled" {
				t.Errorf("events = %s: %v", got.kinds(), got)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the cancel did not stop it")
		}
	})

	t.Run("a dropped login rolls back, and the next statement logs in again", func(t *testing.T) {
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		runOn(t, console, engine.ExecParams{SQL: "BEGIN", MaxRows: 1})
		runOn(t, console, engine.ExecParams{SQL: "INSERT INTO t (v) VALUES ('lost')", MaxRows: 1})
		server.Drop()
		if got := runOn(t, console, engine.ExecParams{SQL: "INSERT INTO t (v) VALUES ('alone')", MaxRows: 1}); !strings.Contains(got.failure().GetMessage(), "rolled back") {
			t.Errorf("events = %s: %v", got.kinds(), got)
		}
		if n, err := near.Count(t.Context(), Schema, "t", nil, ""); err != nil || n != 1 {
			t.Errorf("%d rows were kept: %v", n, err)
		}
		if n, err := db.Count(t.Context(), Schema, "t", nil, ""); err != nil || n != 1 {
			t.Errorf("a count on a new login = %d: %v", n, err)
		}
	})

	t.Run("a server that runs no command", func(t *testing.T) {
		server.Run(0, nil)
		if db, err := driver.Open(t.Context(), params); err == nil {
			db.Close()
			t.Error("it opened")
		} else if !strings.Contains(err.Error(), "opened no session") {
			t.Error(err)
		}
	})
}

// Whatever a statement holds, the shell reads it as one, and answers as the app's own SQLite does.
func TestShellAnswersAnyText(t *testing.T) {
	near, far, file := farHere(t, "CREATE TABLE t (v)")
	mark := filepath.Join(filepath.Dir(file), "ran")
	parts := []string{
		"'", "''", `"`, "`", "[", "]", ";", "\n", "\r\n", "\r", "\t", " ", "--", "/*", "*/", "/", "*", "(", ")", ",", "$a", "$a(", ":a", "@a", "#", "?", ".", "\n.shell touch " + mark + "\n", "\n/\n", "\ngo\n", "\nGO;",
		"SELECT", "SELECT 1", "CREATE", "TRIGGER", "TEMP", "BEGIN", "END", "EXPLAIN", "CASE", "x", "1", "é", "'a'", "AS", "FROM t", "WITH", "\\", "VALUES (1)", "\n#", "x'00'", ";;", "\f", "\v",
	}
	conns := make([]*sql.Conn, 2)
	for i, db := range []*DB{near, far} {
		conn, err := db.db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		conns[i] = conn
	}
	r := rand.New(rand.NewPCG(3, 4))
	ran := 0
	for n := range 4000 {
		var b strings.Builder
		if r.IntN(2) == 0 {
			b.WriteString("SELECT ")
		}
		for range 1 + r.IntN(9) {
			b.WriteString(parts[r.IntN(len(parts))])
			if r.IntN(3) == 0 {
				b.WriteByte(' ')
			}
		}
		query := b.String()
		if strings.HasPrefix(strings.ToUpper(strings.TrimSpace(query)), "BEGIN") {
			continue
		}
		want, nearErr := firsts(conns[0], query)
		got, farErr := firsts(conns[1], query)
		if _, err := os.Stat(mark); err == nil {
			t.Fatalf("%q ran a command", query)
		}
		if farErr == nil {
			ran++
			if nearErr != nil || !slices.Equal(got, want) {
				t.Errorf("%q = %q, want %q, %v", query, got, want, nearErr)
			}
		}
		if after, err := firsts(conns[1], fmt.Sprintf("SELECT %d", n)); err != nil || !slices.Equal(after, []string{fmt.Sprint(n)}) {
			t.Fatalf("after %q: %q, %v", query, after, err)
		}
	}
	if ran < 50 {
		t.Errorf("only %d statements ran", ran)
	}
}
