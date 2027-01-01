package across

import (
	"flag"
	"fmt"
	"math/rand/v2"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/mysql"
	"github.com/MicahParks/dbselect/internal/engine/oracle"
	"github.com/MicahParks/dbselect/internal/engine/postgres"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlserver"
)

// server is a database server of the suite's, and who may make a schema there.
type server struct {
	name, env       string
	engine          dbselectv1.Engine
	driver          engine.Driver
	admin, password string
	// types are its own for the columns of a table, in the order of columnsOfTest.
	types []string
}

var testServers = []server{
	{
		name: "postgres", env: "DBSELECT_TEST_DATABASE_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL, driver: postgres.Driver{},
		types: []string{"bigint", "numeric(12,4)", "numeric", "boolean", "varchar(200)", "char(5)", "date", "timestamp(6)", "timestamptz(6)", "uuid", "double precision", "bytea"},
	},
	{
		name: "mysql", env: "DBSELECT_TEST_MYSQL_URL", engine: dbselectv1.Engine_ENGINE_MYSQL, driver: mysql.Driver{}, admin: "root", password: "dbselect",
		types: []string{"bigint", "decimal(12,4)", "decimal(38,10)", "tinyint(1)", "varchar(200)", "char(5)", "date", "datetime(6)", "timestamp(6) NULL", "binary(16)", "double", "varbinary(20)"},
	},
	{
		name: "mariadb", env: "DBSELECT_TEST_MARIADB_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, driver: mysql.Driver{}, admin: "root", password: "dbselect",
		types: []string{"bigint", "decimal(12,4)", "decimal(38,10)", "tinyint(1)", "varchar(200)", "char(5)", "date", "datetime(6)", "timestamp(6) NULL", "uuid", "double", "varbinary(20)"},
	},
	{
		name: "sqlserver", env: "DBSELECT_TEST_SQLSERVER_URL", engine: dbselectv1.Engine_ENGINE_SQLSERVER, driver: sqlserver.Driver{},
		types: []string{"bigint", "decimal(12,4)", "decimal(38,10)", "bit", "nvarchar(200)", "nchar(5)", "date", "datetime2(6)", "datetimeoffset(6)", "uniqueidentifier", "float", "varbinary(20)"},
	},
	{
		name: "oracle", env: "DBSELECT_TEST_ORACLE_URL", engine: dbselectv1.Engine_ENGINE_ORACLE, driver: oracle.Driver{}, admin: "system", password: "dbselect-sys",
		types: []string{"NUMBER(19)", "NUMBER(12,4)", "NUMBER", "NUMBER(1)", "VARCHAR2(200 CHAR)", "CHAR(5 CHAR)", "DATE", "TIMESTAMP(6)", "TIMESTAMP(6) WITH TIME ZONE", "RAW(16)", "BINARY_DOUBLE", "RAW(20)"},
	},
	{
		name: "sqlite", engine: dbselectv1.Engine_ENGINE_SQLITE, driver: sqlite.Driver{},
		types: []string{"bigint", "decimal(12,4)", "numeric", "boolean", "varchar(200)", "char(5)", "date", "datetime", "timestamp", "uuid", "double", "blob"},
	},
}

// columnsOfTest begin with what they are: a number, a text, a date, a UUID, a float, or bytes.
var columnsOfTest = []string{"n1", "n2", "n3", "n4", "t1", "t2", "d1", "d2", "d3", "u1", "f1", "x1"}

const noValue = "\x00"

// hostile are the values of each column: ones a server may take for another, or round, or order in its own way.
var hostile = [][]string{
	{"0", "-1", "1", "7", "9007199254740993", "9007199254740992", "9223372036854775807", "-9223372036854775808"},
	{"0", "0.5", "1", "1.1", "7", "-12345678.1234", "99999999.9999"},
	{"0", "0.1", "0.5", "1.1", "7", "9007199254740993", "-1", "0.0000000001"},
	{"1", "0"},
	{"", "a", "A", "b", "é", "e", "ß", "ss", "日本", "😀 grin", " a", "trail ", "trail", "it's", `back\slash`, "%_", "Å", "å", "I", "ı", "7", "two\nlines"},
	{"a", "A", "abcde", "é", "x y", "7"},
	{"2026-01-31", "1970-01-01", "2026-03-08", "9999-12-31", "1900-03-01"},
	{"2026-01-31 00:00:00", "2026-01-31 10:00:00", "1999-12-31 23:59:59.999999", "2026-03-08 02:30:00.5", "1970-01-01 00:00:00", "1970-01-01 00:00:00.000001"},
	{"2026-01-31 10:00:00", "2026-03-08 07:30:00", "1999-12-31 23:59:59.999999", "1970-01-02 00:00:00"},
	{"00000000-0000-0000-0000-000000000001", "f47ac10b-58cc-4372-a567-0e02b2c3d479", "01000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff"},
	{"0", "0.1", "-2.5", "1e100", "3.141592653589793", "7"},
	{"", "00", "ff00fe", "5c27", "00ff", "ff"},
}

var literalsOfTest = map[byte][]string{
	'n': {"0", "1", "7", "0.5", "1.1", "-1", "9007199254740993", "9007199254740992.0", "0.1", "-12345678.1234", "1e3", "'7'", "NULL"},
	't': {"'a'", "'A'", "''", "'trail '", "'trail'", "'é'", "'日本'", "'it''s'", "'b'", "'7'", "'I'", `'back\slash'`, "NULL"},
	'd': {"'2026-01-31'", "'2026-01-31 10:00:00'", "'2026-01-31T10:00:00Z'", "'1999-12-31 23:59:59.999999'", "'2026-03-08 09:30:00+02:00'", "'1970-01-01'", "'9999-12-31'"},
	'u': {"'f47ac10b-58cc-4372-a567-0e02b2c3d479'", "'00000000-0000-0000-0000-000000000001'"},
	'f': {"0", "0.1", "1e100", "-2.5", "3", "3.141592653589793", "7"},
	'x': {"x''", "x'00'", "x'ff00fe'", "x'00ff'", "x'ff'"},
}

func (s *server) literal(column int, value string) string {
	if value == noValue {
		return "NULL"
	}
	quoted := "'" + strings.ReplaceAll(value, "'", "''") + "'"
	mysql := s.engine == dbselectv1.Engine_ENGINE_MYSQL || s.engine == dbselectv1.Engine_ENGINE_MARIADB
	oracle := s.engine == dbselectv1.Engine_ENGINE_ORACLE
	switch columnsOfTest[column] {
	case "n1", "n2", "n3":
		return value
	case "n4":
		if s.engine == dbselectv1.Engine_ENGINE_POSTGRESQL {
			return map[string]string{"1": "true", "0": "false"}[value]
		}
		return value
	case "f1":
		if oracle {
			return value + "d"
		}
		return value
	case "t1", "t2":
		if mysql {
			return strings.ReplaceAll(quoted, `\`, `\\`)
		}
		if s.engine == dbselectv1.Engine_ENGINE_SQLSERVER {
			return "N" + quoted
		}
	case "d1":
		if oracle {
			return "DATE " + quoted
		}
	case "d2":
		if oracle {
			return "TIMESTAMP " + quoted
		}
	case "d3":
		switch {
		case oracle:
			return "TIMESTAMP '" + value + " +00:00'"
		case !mysql:
			return "'" + value + "+00:00'"
		}
	case "u1":
		digits := strings.ReplaceAll(value, "-", "")
		if oracle {
			return "HEXTORAW('" + digits + "')"
		}
		if s.types[column] == "binary(16)" {
			return "x'" + digits + "'"
		}
	case "x1":
		switch {
		case s.engine == dbselectv1.Engine_ENGINE_POSTGRESQL:
			return `'\x` + value + "'"
		case s.engine == dbselectv1.Engine_ENGINE_SQLSERVER:
			return "0x" + value
		case oracle:
			return "HEXTORAW('" + value + "')"
		}
		return "x'" + value + "'"
	}
	return quoted
}

// reference is a value as the PostgreSQL that the answers are checked against has it, whose text is in the order of
// its bytes: every moment one of UTC, and bytes that stand for a UUID after every one written out.
func (s *server) reference(column int, value string) string {
	oracle := s.engine == dbselectv1.Engine_ENGINE_ORACLE
	if value == noValue || value == "" && oracle {
		return "NULL"
	}
	quoted := "'" + strings.ReplaceAll(value, "'", "''") + "'"
	switch c := columnsOfTest[column]; c {
	case "n1", "n2", "n3", "n4", "f1":
		return value
	case "u1":
		if s.types[column] == "binary(16)" || oracle {
			return "'~" + strings.ReplaceAll(value, "-", "") + "'"
		}
	}
	return quoted
}

var referenceTypes = []string{
	"numeric", "numeric", "numeric", "numeric", `text COLLATE "C"`, `text COLLATE "C"`, "timestamptz", "timestamptz", "timestamptz", `text COLLATE "C"`, "double precision", `text COLLATE "C"`,
}

// place is a schema of the test's own on a server.
type place struct {
	*server
	db     engine.DataComparer
	schema string
}

// open connects to the server as who may make a schema there, by way of another address where by is not nil.
func (s *server) open(t *testing.T, by func(host string) string) engine.DataComparer {
	t.Helper()
	at := os.Getenv(s.env)
	if at == "" {
		t.Skipf("%s is not set", s.env)
	}
	if s.admin != "" {
		at = enginetest.As(t, at, s.admin, s.password)
	}
	if by != nil {
		u, err := url.Parse(at)
		if err != nil {
			t.Fatal(err)
		}
		u.Host = by(u.Host)
		at = u.String()
	}
	db, err := s.driver.Open(t.Context(), engine.Params{URL: at, PoolSize: 4, ConnectTimeout: 20 * time.Second, ApplicationName: "dbselect/test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(engine.DataComparer)
}

func (s *server) place(t *testing.T, schema string) *place {
	t.Helper()
	p := &place{server: s, schema: schema}
	if s.env == "" {
		p.schema, p.db = "main", lite(t).(engine.DataComparer)
		return p
	}
	p.db = s.open(t, nil)
	var drop []string
	create := "CREATE SCHEMA " + schema
	switch s.engine {
	case dbselectv1.Engine_ENGINE_POSTGRESQL:
		drop = []string{"DROP SCHEMA IF EXISTS " + schema + " CASCADE"}
	case dbselectv1.Engine_ENGINE_ORACLE:
		p.schema = strings.ToUpper(schema)
		drop, create = []string{"DROP USER " + p.schema + " CASCADE"}, "CREATE USER "+p.schema+" IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS"
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		for _, of := range []string{"VIEW", "TABLE"} {
			drop = append(drop, "DECLARE @s nvarchar(max) = N''; SELECT @s += N'DROP "+of+" "+schema+".' + QUOTENAME(name) + N';' FROM sys."+strings.ToLower(of)+"s WHERE schema_id = SCHEMA_ID('"+schema+"'); EXEC sp_executesql @s")
		}
		drop = append(drop, "DROP SCHEMA IF EXISTS "+schema)
	default:
		drop, create = []string{"DROP DATABASE IF EXISTS " + schema}, "CREATE DATABASE "+schema
	}
	p.try(drop...)
	p.run(t, create)
	t.Cleanup(func() { p.try(drop...) })
	return p
}

func (p *place) try(statements ...string) {
	for _, st := range statements {
		_ = p.write(st)
	}
}

func (p *place) write(statements ...string) error {
	ctx, cancel := contextFor(time.Minute)
	defer cancel()
	w, err := p.db.DataWriter(ctx)
	if err != nil {
		return err
	}
	defer w.Rollback()
	for _, st := range statements {
		if _, err := w.ExecData(ctx, []engine.DataStatement{{SQL: st}}); err != nil {
			return fmt.Errorf("%.300s: %w", st, err)
		}
	}
	return w.Commit(ctx)
}

func (p *place) run(t *testing.T, statements ...string) {
	t.Helper()
	if err := p.write(statements...); err != nil {
		t.Fatalf("%s: %v", p.name, err)
	}
}

func (p *place) quoted(name string) string {
	if p.engine == dbselectv1.Engine_ENGINE_ORACLE {
		name = strings.ToUpper(name)
	}
	return p.db.DataDialect().Quote(p.schema, name)
}

// fill makes the table t of rows of hostile values, and returns the statements that make the reference's.
func (p *place) fill(t *testing.T, r *rand.Rand, rows int) []string {
	t.Helper()
	made, referenced := p.hostile(r, p.quoted("t"), rows)
	p.run(t, made...)
	return referenced
}

// hostile are the statements that make a table of hostile values, and the reference's.
func (p *place) hostile(r *rand.Rand, table string, rows int) (made, referenced []string) {
	key := "int"
	if p.engine == dbselectv1.Engine_ENGINE_ORACLE {
		key = "NUMBER(10)"
	}
	create, reference := "CREATE TABLE "+table+" (id "+key+" NOT NULL PRIMARY KEY", "CREATE TABLE dbselect_across_ref."+p.name+" (id int PRIMARY KEY"
	for i, c := range columnsOfTest {
		create += ", " + c + " " + p.types[i]
		reference += ", " + c + " " + referenceTypes[i]
	}
	made, referenced = []string{create + ")"}, []string{reference + ")"}
	for id := range rows {
		values, same := []string{fmt.Sprint(id)}, []string{fmt.Sprint(id)}
		for i := range columnsOfTest {
			value := noValue
			if r.IntN(7) > 0 {
				value = pick(r, hostile[i])
			}
			values, same = append(values, p.literal(i, value)), append(same, p.reference(i, value))
		}
		made = append(made, "INSERT INTO "+table+" (id, "+strings.Join(columnsOfTest, ", ")+") VALUES ("+strings.Join(values, ", ")+")")
		referenced = append(referenced, "INSERT INTO dbselect_across_ref."+p.name+" VALUES ("+strings.Join(same, ", ")+")")
	}
	index := func(name, columns string) string {
		if p.engine == dbselectv1.Engine_ENGINE_SQLITE {
			return "CREATE INDEX " + name + " ON t (" + columns + ")"
		}
		if p.engine == dbselectv1.Engine_ENGINE_ORACLE {
			name = p.schema + "." + name
		}
		return "CREATE INDEX " + name + " ON " + table + " (" + columns + ")"
	}
	return append(made, index("by_n1", "n1"), index("by_t1", "t1"), index("by_d1_n2", "d1, n2"), index("by_u1", "u1"), index("by_x1", "x1"), index("by_n3_t2", "n3, t2")), referenced
}

// dumped is a server's table as a dump of it has it.
func dumped(t *testing.T, r *rand.Rand, of string, rows int) (db engine.DB, referenced []string) {
	t.Helper()
	i := slices.IndexFunc(testServers, func(s server) bool { return s.name == of })
	s := testServers[i]
	s.name = of + "_dump"
	p := &place{server: &s, schema: "public"}
	if of == "postgres" {
		made, referenced := p.hostile(r, "public.t", rows)
		return dump(t, strings.Join(made, ";\n")+";\n\n--\n-- PostgreSQL database dump complete\n--\n"), referenced
	}
	made, referenced := p.hostile(r, "`t`", rows)
	return mysqlDump(t, strings.Join(made, ";\n")+";\n\n-- Dump completed on 2026-02-01 10:00:00\n"), referenced
}

var (
	runs    = flag.Int("across.runs", 150, "statements that the fuzz tests make")
	startAt = flag.Uint64("across.seed", 1, "the first statement's seed")
)

// TestServers makes statements that join tables of every server, and holds each answer to the one PostgreSQL gives of
// the same values together, and to the one of the tables read whole.
func TestServers(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 7))
	c := &connections{}
	var reference *place
	made := []string{"DROP SCHEMA IF EXISTS dbselect_across_ref CASCADE", "CREATE SCHEMA dbselect_across_ref"}
	tables := map[string][]string{}
	var names []string
	for i := range testServers {
		p := testServers[i].place(t, "dbselect_across")
		if reference == nil {
			reference = p
		}
		made = append(made, p.fill(t, r, 40)...)
		c.open = append(c.open, Source{ID: p.name, Name: p.name, DB: p.db, Engine: p.db.Info().Engine})
		name := p.name + "." + p.schema + ".t"
		tables[name] = columnsOfTest
		if p.engine != dbselectv1.Engine_ENGINE_SQLITE {
			tables[name] = append(slices.Clone(columnsOfTest), "n1.text", "n2.text", "n3.text")
		}
		names = append(names, name+" ", "dbselect_across_ref."+p.name+" ")
	}
	for _, of := range []string{"postgres", "mysql"} {
		db, referenced := dumped(t, r, of, 40)
		made = append(made, referenced...)
		c.add(t, of+"_dump", db)
		name := of + "_dump.t"
		tables[name] = append(slices.Clone(columnsOfTest), "n1.text", "n2.text", "n3.text")
		names = append(names, name+" ", "dbselect_across_ref."+of+"_dump ")
	}
	t.Cleanup(func() { reference.try("DROP SCHEMA IF EXISTS dbselect_across_ref CASCADE") })
	reference.run(t, made...)
	asReference := strings.NewReplacer(names...)
	hex := regexp.MustCompile(`x('[0-9a-f]*')`)
	digits := regexp.MustCompile(`"(n\d)\.text"`)
	d := Open(c)

	var mu sync.Mutex
	var compared, lookedUp, filtered int
	var asked []string
	parallel := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for n := range *runs {
		parallel <- struct{}{}
		wg.Go(func() {
			defer func() { <-parallel }()
			seed := *startAt + uint64(n)
			s := &statements{Rand: rand.New(rand.NewPCG(seed, 1)), tables: tables, literals: literalsOfTest}
			sql := s.next()
			sent, unsent, err := each(t, d, sql)
			if err != nil {
				t.Errorf("seed %d: %s: %v", seed, sql, err)
				return
			}
			if got, want := sent.sorted(), unsent.sorted(); !slices.Equal(got, want) {
				t.Errorf("seed %d: %s\n%s\nreads %v", seed, sql, apart(got, want), sent.reads)
				return
			}
			mu.Lock()
			for _, r := range sent.reads {
				if r.GetByKeys() {
					lookedUp++
				}
				if strings.Contains(r.GetSql(), "WHERE") {
					filtered++
				}
			}
			mu.Unlock()
			// The values shown are another test's: what rows they are is this one's.
			ids := idsOnly(sql)
			got, err := ask(t, c, ids)
			if err != nil {
				t.Errorf("seed %d: %s: %v", seed, ids, err)
				return
			}
			console, err := reference.db.Console(t.Context())
			if err != nil {
				t.Error(err)
				return
			}
			defer console.Close()
			if _, err := answer(t.Context(), console, engine.ExecParams{SQL: "SET TIME ZONE 'UTC'"}); err != nil {
				t.Error(err)
				return
			}
			same := digits.ReplaceAllString(hex.ReplaceAllString(asReference.Replace(ids), "$1"), "$1::numeric")
			want, err := answer(t.Context(), console, engine.ExecParams{SQL: same, MaxRows: 1 << 20, CountAll: true})
			if want != nil && want.failed.GetMessage() == noFullJoin {
				mu.Lock()
				asked = append(asked, fmt.Sprintf("seed %d: %s", seed, ids))
				mu.Unlock()
				same = hashable(same)
				want, err = answer(t.Context(), console, engine.ExecParams{SQL: same, MaxRows: 1 << 20, CountAll: true})
			}
			if err != nil {
				t.Errorf("seed %d: the reference: %s: %v", seed, same, err)
				return
			}
			if got, want := got.sorted(), want.sorted(); !slices.Equal(got, want) {
				t.Errorf("seed %d: %s\n%s", seed, ids, apart(got, want))
				return
			}
			mu.Lock()
			compared++
			mu.Unlock()
		})
	}
	wg.Wait()
	t.Logf("%d of %d answers compared with the reference's, %d reads by keys, %d with a condition", compared, *runs, lookedUp, filtered)
	slices.Sort(asked)
	t.Logf("PostgreSQL refused %d as they stood (%s), and answered them with a condition added that is always true:\n%s", len(asked), noFullJoin, strings.Join(asked, "\n"))
	if compared < *runs || lookedUp == 0 || filtered == 0 {
		t.Error("too little was tried")
	}
}

// noFullJoin is what PostgreSQL says of a FULL JOIN whose condition it can neither merge nor hash by, such as one with
// an OR. SQLite answers it.
const noFullJoin = "FULL JOIN is only supported with merge-joinable or hash-joinable join conditions"

var fullJoin = regexp.MustCompile(`( FULL JOIN \S+ +([a-z]) ON )(.*?)( (?:LEFT |RIGHT |FULL )?JOIN | WHERE |$)`)

// hashable is a made statement with a condition in each FULL JOIN that holds for every two rows and can be hashed by, so
// that PostgreSQL takes the rest beside it.
func hashable(sql string) string {
	for from := 0; ; {
		at := fullJoin.FindStringSubmatchIndex(sql[from:])
		if at == nil {
			return sql
		}
		for i := range at {
			at[i] += from
		}
		alias := sql[at[4]:at[5]]
		with := sql[at[2]:at[3]] + "coalesce(a.id, 0) * 0 = coalesce(" + alias + ".id, 0) * 0 AND (" + sql[at[6]:at[7]] + ")"
		from = at[2] + len(with)
		sql = sql[:at[2]] + with + sql[at[7]:]
	}
}

var selectList = regexp.MustCompile(`^SELECT (.*?) FROM `)

// idsOnly selects the keys of a made statement's rows alone.
func idsOnly(sql string) string {
	var ids []string
	for _, c := range strings.Split(selectList.FindStringSubmatch(sql)[1], ", ") {
		if strings.HasSuffix(c, ".id") {
			ids = append(ids, c)
		}
	}
	return selectList.ReplaceAllLiteralString(sql, "SELECT "+strings.Join(ids, ", ")+" FROM ")
}

// apart tells how two sorted answers differ.
func apart(got, want []string) string {
	less := func(a, b []string) []string {
		left := map[string]int{}
		for _, r := range b {
			left[r]++
		}
		var out []string
		for _, r := range a {
			if left[r]--; left[r] < 0 {
				out = append(out, r)
			}
		}
		return out[:min(len(out), 8)]
	}
	return fmt.Sprintf("%d rows for %d: too many are %q, and missing %q", len(got), len(want), less(got, want), less(want, got))
}

// kept is a value of a type of an engine's own, as a statement across connections has it.
type kept struct {
	engine, declared, literal string
	// want is the value shown, and digits the same number's with all of its digits. refused is what reading it says.
	want, digits, refused string
}

var keptValues = []kept{
	{engine: "postgres", declared: "numeric", literal: "12345678901234567890.123456789", refused: `read "v.text" in its place`, digits: "12345678901234567890.123456789"},
	{engine: "postgres", declared: "numeric(20,2)", literal: "10.50", want: "10.5", digits: "10.50"},
	{engine: "postgres", declared: "numeric", literal: "'NaN'", refused: "has no number for", digits: "NaN"},
	{engine: "postgres", declared: "double precision", literal: "'NaN'", refused: "has no number for", digits: "NaN"},
	{engine: "postgres", declared: "double precision", literal: "'-infinity'", want: "-Inf"},
	{engine: "postgres", declared: "real", literal: "0.1", want: "0.10000000149011612", digits: "0.1"},
	{engine: "postgres", declared: "money", literal: "'12.34'"},
	{engine: "postgres", declared: "timestamp", literal: "'infinity'", want: "infinity"},
	{engine: "postgres", declared: "timestamptz", literal: "'2026-07-01 12:00:00+05:30'", want: "2026-07-01 06:30:00Z"},
	{engine: "postgres", declared: "date", literal: "'0044-03-15 BC'", want: "0044-03-15 BC"},
	{engine: "postgres", declared: "time", literal: "'24:00:00'", want: "24:00:00"},
	{engine: "postgres", declared: "timetz", literal: "'12:00:00+02'"},
	{engine: "postgres", declared: "interval", literal: "'1 mon 2 days'"},
	{engine: "postgres", declared: "jsonb", literal: `'{"b": 1, "a": [1.50, null]}'`, want: `{"a": [1.50, null], "b": 1}`},
	{engine: "postgres", declared: "integer[]", literal: "'{1,2,NULL}'"},
	{engine: "postgres", declared: "inet", literal: "'10.0.0.1/8'"},
	{engine: "postgres", declared: "bytea", literal: `'\x0001ff'`, want: `\x0001ff`},
	{engine: "postgres", declared: "uuid", literal: "'F47AC10B-58CC-4372-A567-0E02B2C3D479'", want: "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
	{engine: "mysql", declared: "bigint unsigned", literal: "18446744073709551615", refused: "has no number for", digits: "18446744073709551615"},
	{engine: "mysql", declared: "bigint unsigned", literal: "9223372036854775807", want: "9223372036854775807"},
	{engine: "mysql", declared: "decimal(65,30)", literal: "12345678901234567890123456789012345.123456789012345678901234567891", refused: "has no number for", digits: "12345678901234567890123456789012345.123456789012345678901234567891"},
	{engine: "mysql", declared: "datetime", literal: "'0000-00-00 00:00:00'", want: "0000-00-00 00:00:00"},
	{engine: "mysql", declared: "date", literal: "'2026-00-00'", want: "2026-00-00"},
	{engine: "mysql", declared: "time(3)", literal: "'-838:59:59.000'", want: "-838:59:59"},
	{engine: "mysql", declared: "year", literal: "2026", want: "2026"},
	{engine: "mysql", declared: "bit(9)", literal: "b'100000001'"},
	{engine: "mysql", declared: "enum('a','B')", literal: "'B'", want: "B"},
	{engine: "mysql", declared: "float", literal: "0.1", want: "0.10000000149011612"},
	{engine: "mysql", declared: "json", literal: `'{"a": 1.5}'`, want: `{"a": 1.5}`},
	{engine: "mysql", declared: "varchar(10) character set latin1", literal: "'é'", want: "é"},
	{engine: "mariadb", declared: "uuid", literal: "'f47ac10b-58cc-4372-a567-0e02b2c3d479'", want: "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
	{engine: "mariadb", declared: "inet6", literal: "'::1'"},
	{engine: "sqlserver", declared: "decimal(38,10)", literal: "1234567890123456789012345678.0123456789", refused: "has no number for", digits: "1234567890123456789012345678.0123456789"},
	{engine: "sqlserver", declared: "money", literal: "12.3456", want: "12.3456", digits: "12.3456"},
	{engine: "sqlserver", declared: "datetimeoffset(7)", literal: "'2026-07-01 12:00:00.1234567 +05:30'", want: "2026-07-01 06:30:00.1234567Z"},
	{engine: "sqlserver", declared: "datetime", literal: "'2026-07-01T12:00:00.997'", want: "2026-07-01 12:00:00.997"},
	{engine: "sqlserver", declared: "smalldatetime", literal: "'2026-07-01T12:34:00'", want: "2026-07-01 12:34:00"},
	{engine: "sqlserver", declared: "uniqueidentifier", literal: "'F47AC10B-58CC-4372-A567-0E02B2C3D479'", want: "f47ac10b-58cc-4372-a567-0e02b2c3d479"},
	{engine: "sqlserver", declared: "xml", literal: "'<a b=\"1\"/>'"},
	{engine: "sqlserver", declared: "sql_variant", literal: "5", refused: "which a query across connections does not read"},
	{engine: "sqlserver", declared: "nchar(4)", literal: "N'é'", want: "é"},
	{engine: "oracle", declared: "NUMBER", literal: "1234567890123456789012345678901234567.5", refused: "has no number for", digits: "1234567890123456789012345678901234567.5"},
	{engine: "oracle", declared: "NUMBER", literal: "1E-130"},
	{engine: "oracle", declared: "VARCHAR2(10)", literal: "''", want: "NULL"},
	{engine: "oracle", declared: "DATE", literal: "TO_DATE('2026-07-01 12:34:56', 'YYYY-MM-DD HH24:MI:SS')", want: "2026-07-01 12:34:56"},
	{engine: "oracle", declared: "DATE", literal: "TO_DATE('-0044-03-15', 'SYYYY-MM-DD')"},
	{engine: "oracle", declared: "TIMESTAMP WITH LOCAL TIME ZONE", literal: "TIMESTAMP '2026-07-01 12:00:00 +05:30'", want: "2026-07-01 06:30:00Z"},
	{engine: "oracle", declared: "BINARY_FLOAT", literal: "0.1f", want: "0.10000000149011612"},
	{engine: "oracle", declared: "BINARY_DOUBLE", literal: "BINARY_DOUBLE_NAN", refused: "has no number for"},
	{engine: "oracle", declared: "CLOB", literal: "'long'", want: "long"},
	{engine: "oracle", declared: "BOOLEAN", literal: "TRUE", want: "1"},
	{engine: "oracle", declared: "INTERVAL DAY TO SECOND", literal: "INTERVAL '1 02:03:04.5' DAY TO SECOND"},
	{engine: "sqlite", declared: "numeric", literal: "'12345678901234567890.5'"},
	{engine: "sqlite", declared: "text", literal: "'2026-01-31'", want: "2026-01-31"},
	{engine: "sqlite", declared: "blob", literal: "'text'", want: "text"},
	{engine: "sqlite", declared: "integer", literal: "x'00ff'", want: `\x00ff`},
	{engine: "sqlite", declared: "real", literal: "0.1", want: "0.1"},
}

// TestKeptValues reads a value of each type whole, or is refused it by name.
func TestKeptValues(t *testing.T) {
	c := &connections{}
	places := map[string]*place{}
	for i := range testServers {
		p := testServers[i].place(t, "dbselect_across_kept")
		places[p.name] = p
		c.open = append(c.open, Source{ID: p.name, Name: p.name, DB: p.db, Engine: p.db.Info().Engine})
	}
	for i, k := range keptValues {
		p := places[k.engine]
		name := fmt.Sprintf("k%d", i)
		p.run(t, "CREATE TABLE "+p.quoted(name)+" (v "+k.declared+")")
		insert := []string{"INSERT INTO " + p.quoted(name) + " VALUES (" + k.literal + ")"}
		if k.engine == "mysql" {
			// A strict session refuses a zero date.
			insert = []string{"SET SESSION sql_mode = ''", insert[0], "SET SESSION sql_mode = DEFAULT"}
		}
		p.run(t, insert...)
	}
	for i, k := range keptValues {
		t.Run(k.engine+" "+k.declared+" "+k.literal, func(t *testing.T) {
			p := places[k.engine]
			table := k.engine + "." + p.schema + ".k" + fmt.Sprint(i)
			out, err := ask(t, c, "SELECT v FROM "+table)
			switch {
			case k.refused != "":
				if err == nil || !strings.Contains(err.Error(), k.refused) {
					t.Errorf("got %v, %v, want it refused: %s", out.rows, err, k.refused)
				}
			case err != nil:
				t.Error(err)
			case k.want == "":
				t.Logf("%s is %q", k.literal, out.rows)
			case !slices.Equal(out.rows, []string{k.want}):
				t.Errorf("got %q, want %q", out.rows, k.want)
			}
			if k.digits != "" {
				where := ""
				if k.digits != "NaN" {
					same := k.digits + ".000"
					if strings.Contains(k.digits, ".") {
						same = k.digits + "000"
					}
					where = ` WHERE "v.text" = '` + same + `'`
				}
				if out, err := ask(t, c, `SELECT "v.text" FROM `+table+where); err != nil || !slices.Equal(out.rows, []string{k.digits}) {
					t.Errorf("its digits are %v, %v, want %s", out.rows, err, k.digits)
				}
			}
			// The value finds its own row, by a condition sent and by a lookup.
			if k.refused == "" && k.want != "NULL" {
				for _, sql := range []string{"SELECT count(*) FROM " + table + " a JOIN " + table + " b ON a.v = b.v", "SELECT count(*) FROM " + table + " WHERE v IS NOT NULL"} {
					if out, err := ask(t, c, sql); err != nil || !slices.Equal(out.rows, []string{"1"}) {
						t.Errorf("%s: %v, %v", sql, out.rows, err)
					}
				}
			}
		})
	}
}
