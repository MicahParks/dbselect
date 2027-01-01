package datacompare_test

import (
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// server is one a test compares with another.
type server struct {
	name string
	// env names its URL, empty for SQLite, whose databases are files.
	env string
	// older is a version beside its engine's newest.
	older  bool
	engine dbselectv1.Engine
	// admin and password sign in who may make a schema, the URL's own user where empty.
	admin, password string
	lacks           []string
}

var servers = []server{
	{name: "postgres", env: "DBSELECT_TEST_DATABASE_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL},
	{name: "mysql", env: "DBSELECT_TEST_MYSQL_URL", engine: dbselectv1.Engine_ENGINE_MYSQL, admin: "root", password: "dbselect"},
	{name: "mariadb", env: "DBSELECT_TEST_MARIADB_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect"},
	{name: "sqlite", engine: dbselectv1.Engine_ENGINE_SQLITE},
	{name: "sqlserver", env: "DBSELECT_TEST_SQLSERVER_URL", engine: dbselectv1.Engine_ENGINE_SQLSERVER},
	{name: "oracle", env: "DBSELECT_TEST_ORACLE_URL", engine: dbselectv1.Engine_ENGINE_ORACLE, admin: "system", password: "dbselect-sys"},

	{name: "postgres14", older: true, env: "DBSELECT_TEST_POSTGRES14_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL},
	{name: "postgres15", older: true, env: "DBSELECT_TEST_POSTGRES15_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL},
	{name: "postgres16", older: true, env: "DBSELECT_TEST_POSTGRES16_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL},
	{name: "postgres17", older: true, env: "DBSELECT_TEST_POSTGRES17_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL},
	{name: "postgres18", older: true, env: "DBSELECT_TEST_POSTGRES18_URL", engine: dbselectv1.Engine_ENGINE_POSTGRESQL},
	{name: "mysql80", older: true, env: "DBSELECT_TEST_MYSQL80_URL", engine: dbselectv1.Engine_ENGINE_MYSQL, admin: "root", password: "dbselect"},
	{name: "mariadb106", older: true, env: "DBSELECT_TEST_MARIADB106_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect", lacks: []string{"uuid"}},
	{name: "mariadb1011", older: true, env: "DBSELECT_TEST_MARIADB1011_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect"},
	{name: "mariadb114", older: true, env: "DBSELECT_TEST_MARIADB114_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect"},
	{name: "sqlserver2019", older: true, env: "DBSELECT_TEST_SQLSERVER2019_URL", engine: dbselectv1.Engine_ENGINE_SQLSERVER},
	{name: "sqlserver2022", older: true, env: "DBSELECT_TEST_SQLSERVER2022_URL", engine: dbselectv1.Engine_ENGINE_SQLSERVER},
	{name: "oracle21", older: true, env: "DBSELECT_TEST_ORACLE21_URL", engine: dbselectv1.Engine_ENGINE_ORACLE, admin: "system", password: "dbselect-sys", lacks: []string{"boolean"}},
	{name: "oracle18", older: true, env: "DBSELECT_TEST_ORACLE18_URL", engine: dbselectv1.Engine_ENGINE_ORACLE, admin: "system", password: "dbselect-sys", lacks: []string{"boolean", "json", "read-only"}},
}

func (s server) set() bool { return s.env == "" || os.Getenv(s.env) != "" }

func (s server) oracle() bool { return s.engine == dbselectv1.Engine_ENGINE_ORACLE }

// place is a schema of its own on a server.
type place struct {
	server
	url    string
	db     engine.DataComparer
	schema string
	// catalog is held to change the server's tables, where a read of its catalog can deadlock with that.
	catalog *sync.RWMutex
}

// turns hold how many tests beside each other may use an Oracle, whose listener refuses more connections than it has
// processes.
var turns sync.Map

// turn waits until the servers have room for the test, which holds it to its end. Its parent must hold none.
func turn(t *testing.T, on ...server) {
	var envs []string
	for _, s := range on {
		if s.oracle() && !slices.Contains(envs, s.env) {
			envs = append(envs, s.env)
		}
	}
	slices.Sort(envs)
	for _, env := range envs {
		room, _ := turns.LoadOrStore(env, make(chan struct{}, 4))
		room.(chan struct{}) <- struct{}{}
		t.Cleanup(func() { <-room.(chan struct{}) })
	}
}

// catalogs hold a lock for each SQL Server: the tests that run beside each other share its one database, whose
// catalog one reads as another makes and drops tables.
var catalogs sync.Map

// lockedCatalog reads the catalog while no other test changes it.
type lockedCatalog struct {
	engine.DataComparer
	lock *sync.RWMutex
}

func (l lockedCatalog) SchemaDiagram(ctx context.Context, schema string) (*dbselectv1.SchemaDiagram, error) {
	l.lock.RLock()
	defer l.lock.RUnlock()
	return l.DataComparer.SchemaDiagram(ctx, schema)
}

func (l lockedCatalog) DataTable(ctx context.Context, schema, name string) (engine.DataTable, error) {
	l.lock.RLock()
	defer l.lock.RUnlock()
	return l.DataComparer.DataTable(ctx, schema, name)
}

func (l lockedCatalog) Referencing(ctx context.Context, schema, name string) ([]engine.ForeignKey, error) {
	l.lock.RLock()
	defer l.lock.RUnlock()
	return l.DataComparer.Referencing(ctx, schema, name)
}

func (l lockedCatalog) LastNumber(schema, table, column string, read func(engine.DataStatement, int) ([][]byte, error)) (last, step string, ok bool, err error) {
	return l.DataComparer.(engine.KeyCounter).LastNumber(schema, table, column, read)
}

// changing holds the server's catalog until what it returns is called.
func (p place) changing() func() {
	if p.catalog == nil {
		return func() {}
	}
	p.catalog.Lock()
	return p.catalog.Unlock
}

// open connects to the place again, with a parameter of its own in the URL or read-only.
func (p place) open(t *testing.T, param string, readOnly bool) engine.DataComparer {
	t.Helper()
	url := p.url
	if param != "" {
		if strings.Contains(url, "?") {
			url += "&" + param
		} else {
			url += "?" + param
		}
	}
	all := drivers.All(nil)
	driver := all[p.engine]
	if driver == nil {
		driver = all[dbselectv1.Engine_ENGINE_MYSQL]
	}
	db, err := driver.Open(t.Context(), engine.Params{URL: url, PoolSize: 2, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test", ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(engine.DataComparer)
}

func (s server) place(t *testing.T, name string) place {
	t.Helper()
	p := place{server: s, schema: "dbselect_dc_" + name}
	if s.env == "" {
		p.schema, p.url = "main", "sqlite://"+filepath.Join(t.TempDir(), name+".db")
		if err := os.WriteFile(strings.TrimPrefix(p.url, "sqlite://"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		p.db = p.open(t, "", false)
		return p
	}
	p.url = os.Getenv(s.env)
	if s.admin != "" {
		p.url = enginetest.As(t, p.url, s.admin, s.password)
	}
	p.db = p.open(t, "", false)
	if s.engine == dbselectv1.Engine_ENGINE_SQLSERVER {
		lock, _ := catalogs.LoadOrStore(s.env, new(sync.RWMutex))
		p.catalog = lock.(*sync.RWMutex)
		p.db = lockedCatalog{DataComparer: p.db, lock: p.catalog}
	}
	var drop, create []string
	switch s.engine {
	case dbselectv1.Engine_ENGINE_POSTGRESQL:
		drop, create = []string{"DROP SCHEMA IF EXISTS %s CASCADE"}, []string{"CREATE SCHEMA %s"}
	case dbselectv1.Engine_ENGINE_ORACLE:
		p.schema = strings.ToUpper(p.schema)
		drop, create = []string{"DROP USER %s CASCADE"}, []string{
			"CREATE USER %s IDENTIFIED BY dbselect QUOTA UNLIMITED ON USERS",
			// The listener counts the connections it has opened, and learns of those that closed once a minute: unless it
			// is told, it refuses the next long before the server is full.
			"ALTER SYSTEM REGISTER",
		}
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		drop = []string{`DECLARE @s nvarchar(max) = N'';
SELECT @s += N'ALTER TABLE ' + QUOTENAME(OBJECT_SCHEMA_NAME(parent_object_id)) + N'.' + QUOTENAME(OBJECT_NAME(parent_object_id)) + N' DROP CONSTRAINT ' + QUOTENAME(name) + N';' FROM sys.foreign_keys WHERE schema_id = SCHEMA_ID('%[1]s');
SELECT @s += N'DROP TABLE %[1]s.' + QUOTENAME(name) + N';' FROM sys.tables WHERE schema_id = SCHEMA_ID('%[1]s');
EXEC sp_executesql @s`, "DROP SCHEMA IF EXISTS %s"}
		create = []string{"CREATE SCHEMA %s"}
	default:
		drop, create = []string{"DROP DATABASE IF EXISTS %s"}, []string{"CREATE DATABASE %s"}
	}
	named := func(statements []string) []string {
		out := make([]string, len(statements))
		for i, st := range statements {
			if out[i] = strings.ReplaceAll(st, "%[1]s", p.schema); out[i] == st {
				out[i] = strings.ReplaceAll(st, "%s", p.schema)
			}
		}
		return out
	}
	p.drop(t, named(drop))
	defer p.changing()()
	enginetest.Exec(t, p.db, named(create)...)
	t.Cleanup(func() { p.drop(t, named(drop)) })
	return p
}

// drop runs each statement whole, where a console would split one at its semicolons, and lets the database refuse
// it: the schema may not be there.
func (p place) drop(t *testing.T, statements []string) {
	t.Helper()
	defer p.changing()()
	ctx := context.WithoutCancel(t.Context())
	w, err := p.db.DataWriter(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Rollback()
	for _, st := range statements {
		if _, err := w.ExecData(ctx, []engine.DataStatement{{SQL: st}}); err != nil {
			return
		}
	}
	if err := w.Commit(ctx); err != nil {
		t.Error(err)
	}
}

// table is a table's name as the place's SQL says it.
func (p place) table(name string) string { return p.db.DataDialect().Quote(p.schema, p.fold(name)) }

func (p place) fold(name string) string {
	if p.oracle() {
		return strings.ToUpper(name)
	}
	return name
}

// run commits the statements, {s} in each the place's schema.
func (p place) run(t *testing.T, statements ...string) {
	t.Helper()
	defer p.changing()()
	w, err := p.db.DataWriter(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Rollback()
	for chunk := range slices.Chunk(statements, 200) {
		batch := make([]engine.DataStatement, len(chunk))
		for i, st := range chunk {
			batch[i].SQL = strings.ReplaceAll(st, "{s}", p.db.DataDialect().Quote(p.schema))
		}
		if done, err := w.ExecData(t.Context(), batch); err != nil {
			t.Fatalf("%s: %.400s: %v", p.name, batch[min(len(done), len(batch)-1)].SQL, err)
		}
	}
	if err := w.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (p place) count(t *testing.T, query string) int {
	t.Helper()
	r, err := p.db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	return p.countOn(t, r, query)
}

func (p place) countOn(t *testing.T, r interface {
	ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func(values [][]byte) error) error
}, query string) int {
	t.Helper()
	query = strings.ReplaceAll(query, "{s}", p.db.DataDialect().Quote(p.schema))
	n := -1
	err := r.ReadData(t.Context(), engine.DataStatement{SQL: query}, []engine.DataColumn{{}}, func(row [][]byte) error {
		_, err := fmt.Sscan(string(row[0]), &n)
		return err
	})
	if err != nil {
		t.Fatalf("%s: %s: %v", p.name, query, err)
	}
	return n
}

// field is a column every engine has, as its values are said to each.
type field struct {
	name, kind string
	values     []string
	// loose is a column whose values the test does not look up by a literal: a float of 32 bits, JSON, or a LOB.
	loose bool
}

// null is a field's NULL.
const null = "\x00null"

var fields = []field{
	{name: "big", kind: "bigint", values: []string{"0", "-1", "9007199254740993", "9223372036854775807", "-9223372036854775808"}},
	{name: "dec", kind: "decimal", values: []string{"0", "0.5", "-12345678.1234", "99999999.9999", "1.1", "7"}},
	{name: "dbl", kind: "double", values: []string{"0", "0.1", "-2.5", "1e100", "1.7976931348623157e308", "3.141592653589793", "123456789.12345679"}},
	{name: "flt", kind: "float", loose: true, values: []string{"0", "0.1", "-3.5", "1.5e30", "16777216", "3.1415927"}},
	{name: "flag", kind: "boolean", values: []string{"true", "false"}},
	{name: "txt", kind: "varchar", values: []string{"", "a", "A", "é", "ß", "日本", "😀 grin", " lead", "trail ", "it's", `back\slash\`, "two\nlines", "%_", "null", "tab\there", strings.Repeat("long ", 39) + "end"}},
	{name: "fix", kind: "char", values: []string{"a", "abcde", "é", "x y"}},
	{name: "lng", kind: "text", loose: true, values: []string{"", "short", strings.Repeat("Ünï ", 500), "a\r\nb", `{"not": "json"`}},
	{name: "bin", kind: "blob", loose: true, values: []string{"", "00", "ff00fe", "5c27", strings.Repeat("ab00", 700)}},
	{name: "day", kind: "date", values: []string{"2026-01-31", "1970-01-01", "9999-12-31", "1600-02-29"}},
	{name: "clock", kind: "time", values: []string{"00:00:00", "23:59:59.999999", "12:30:00.5"}},
	{name: "at", kind: "timestamp", values: []string{"2026-01-31 10:00:00", "1999-12-31 23:59:59.999999", "1753-01-01 00:00:00", "2026-03-08 02:30:00.5"}},
	{name: "moment", kind: "instant", values: []string{"2026-06-15 12:00:00.123456", "1970-01-02 00:00:00", "2037-12-31 23:59:59", "2026-03-08 07:30:00"}},
	{name: "uid", kind: "uuid", values: []string{"00000000-0000-0000-0000-000000000001", "f47ac10b-58cc-4372-a567-0e02b2c3d479", "01000000-0000-0000-0000-000000000000", "ffffffff-ffff-ffff-ffff-ffffffffffff"}},
	{name: "doc", kind: "json", loose: true, values: []string{`{"a": 1, "b": [true, null, "x"]}`, `[]`, `{"b": 1, "a": 2.5}`, `{"k": "é \"q\" \\ /", "n": -0.25}`, `{"big": 12345678901234567}`}},
}

// kinds are the types each engine keeps a field in.
var kinds = map[dbselectv1.Engine]map[string]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: {
		"int": "integer", "bigint": "bigint", "decimal": "numeric(12,4)", "double": "double precision", "float": "real", "boolean": "boolean",
		"varchar": "varchar(200)", "char": "char(5)", "text": "text", "blob": "bytea", "date": "date", "time": "time(6)", "timestamp": "timestamp(6)",
		"instant": "timestamptz(6)", "uuid": "uuid", "json": "jsonb", "bytes": "bytea",
	},
	dbselectv1.Engine_ENGINE_MYSQL: {
		"int": "int", "bigint": "bigint", "decimal": "decimal(12,4)", "double": "double", "float": "float", "boolean": "bit(1)",
		"varchar": "varchar(200)", "char": "char(5)", "text": "longtext", "blob": "longblob", "date": "date", "time": "time(6)", "timestamp": "datetime(6)",
		"instant": "timestamp(6) NULL", "uuid": "binary(16)", "json": "json", "bytes": "varbinary(20)",
	},
	dbselectv1.Engine_ENGINE_MARIADB: {
		"int": "int", "bigint": "bigint", "decimal": "decimal(12,4)", "double": "double", "float": "float", "boolean": "tinyint(1)",
		"varchar": "varchar(200)", "char": "char(5)", "text": "longtext", "blob": "longblob", "date": "date", "time": "time(6)", "timestamp": "datetime(6)",
		"instant": "timestamp(6) NULL", "uuid": "uuid", "json": "json", "bytes": "varbinary(20)",
	},
	dbselectv1.Engine_ENGINE_SQLITE: {
		"int": "integer", "bigint": "bigint", "decimal": "decimal(12,4)", "double": "double", "float": "real", "boolean": "boolean",
		"varchar": "varchar(200)", "char": "char(5)", "text": "text", "blob": "blob", "date": "date", "time": "time", "timestamp": "datetime",
		"instant": "timestamp", "uuid": "uuid", "json": "json", "bytes": "blob",
	},
	dbselectv1.Engine_ENGINE_SQLSERVER: {
		"int": "int", "bigint": "bigint", "decimal": "decimal(12,4)", "double": "float", "float": "real", "boolean": "bit",
		"varchar": "nvarchar(200)", "char": "nchar(5)", "text": "nvarchar(max)", "blob": "varbinary(max)", "date": "date", "time": "time(6)", "timestamp": "datetime2(6)",
		"instant": "datetimeoffset(6)", "uuid": "uniqueidentifier", "json": "nvarchar(max)", "bytes": "varbinary(20)",
	},
	dbselectv1.Engine_ENGINE_ORACLE: {
		"int": "NUMBER(10)", "bigint": "NUMBER(19)", "decimal": "NUMBER(12,4)", "double": "BINARY_DOUBLE", "float": "BINARY_FLOAT", "boolean": "BOOLEAN",
		"varchar": "VARCHAR2(200 CHAR)", "char": "CHAR(5 CHAR)", "text": "CLOB", "blob": "BLOB", "date": "DATE", "timestamp": "TIMESTAMP(6)",
		"instant": "TIMESTAMP(6) WITH TIME ZONE", "uuid": "RAW(16)", "json": "JSON", "bytes": "RAW(20)",
	},
}

// typed is the server's type for a kind, empty where it has none.
func (s server) typed(kind string) string {
	if slices.Contains(s.lacks, kind) {
		return map[string]string{"uuid": "char(36)", "boolean": "NUMBER(1)", "json": "CLOB"}[kind]
	}
	return kinds[s.engine][kind]
}

// literal says a value in the server's own SQL, as the test spells it: never through the code it proves.
func (s server) literal(kind, value string) string {
	if value == null {
		return "NULL"
	}
	quoted := "'" + strings.ReplaceAll(value, "'", "''") + "'"
	mysql := s.engine == dbselectv1.Engine_ENGINE_MYSQL || s.engine == dbselectv1.Engine_ENGINE_MARIADB
	switch kind {
	case "int", "bigint", "decimal":
		return value
	case "double", "float":
		if s.oracle() {
			return value + map[string]string{"double": "d", "float": "f"}[kind]
		}
		return value
	case "boolean":
		if s.engine == dbselectv1.Engine_ENGINE_POSTGRESQL || s.typed(kind) == "BOOLEAN" {
			return value
		}
		return map[string]string{"true": "1", "false": "0"}[value]
	case "varchar", "char", "text", "json":
		if mysql {
			return strings.ReplaceAll(quoted, `\`, `\\`)
		}
		if s.engine == dbselectv1.Engine_ENGINE_SQLSERVER {
			return "N" + quoted
		}
	case "uuid":
		if s.typed(kind) == "binary(16)" {
			return "x'" + strings.ReplaceAll(value, "-", "") + "'"
		}
		if s.oracle() {
			return "HEXTORAW('" + strings.ReplaceAll(value, "-", "") + "')"
		}
	case "blob", "bytes":
		switch {
		case s.engine == dbselectv1.Engine_ENGINE_POSTGRESQL:
			return `'\x` + value + "'"
		case s.engine == dbselectv1.Engine_ENGINE_SQLSERVER:
			return "0x" + value
		case s.oracle() && len(value) > 4000:
			return "TO_BLOB(HEXTORAW('" + value + "'))"
		case s.oracle():
			return "HEXTORAW('" + value + "')"
		}
		return "x'" + value + "'"
	case "date":
		if s.oracle() {
			return "DATE " + quoted
		}
	case "timestamp":
		if s.oracle() {
			return "TIMESTAMP " + quoted
		}
	case "instant":
		if s.oracle() {
			return "TIMESTAMP '" + value + " +00:00'"
		}
		if s.engine == dbselectv1.Engine_ENGINE_POSTGRESQL || s.engine == dbselectv1.Engine_ENGINE_SQLSERVER {
			return "'" + value + " +00:00'"
		}
	}
	return quoted
}

// record is a row of the fields' values.
type record map[string]string

func (p place) create(name string, shared []field) string {
	columns := []string{"id " + p.typed("int") + " NOT NULL PRIMARY KEY"}
	for _, f := range shared {
		columns = append(columns, f.name+"_ "+p.typed(f.kind))
	}
	return "CREATE TABLE " + p.table(name) + " (" + strings.Join(columns, ", ") + ")"
}

func (p place) insert(name string, shared []field, id int, r record) string {
	columns, values := []string{"id"}, []string{fmt.Sprint(id)}
	for _, f := range shared {
		columns, values = append(columns, f.name+"_"), append(values, p.literal(f.kind, r[f.name]))
	}
	return "INSERT INTO " + p.table(name) + " (" + strings.Join(columns, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")"
}

func compare(t *testing.T, source, target place, specs ...datacompare.Spec) *datacompare.Result {
	t.Helper()
	plan, err := datacompare.NewPlan(t.Context(), datacompare.Side{DB: source.db, Schema: source.schema}, datacompare.Side{DB: target.db, Schema: target.schema}, specs, len(specs) > 0)
	if err != nil {
		t.Fatal(err)
	}
	return compared(t, plan)
}

func compared(t *testing.T, plan *datacompare.Plan) *datacompare.Result {
	t.Helper()
	for {
		r, err := plan.Compare(t.Context(), nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		// Oracle reads no table in a snapshot for a few seconds after it is made.
		if !slices.ContainsFunc(r.Tables, func(r *datacompare.TableResult) bool {
			return r.Err != nil && strings.Contains(r.Err.Error(), "ORA-01466")
		}) {
			return r
		}
		select {
		case <-t.Context().Done():
			t.Fatal(t.Context().Err())
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// counts are a table's inserts, updates, deletes, and rows alike.
type counts [4]uint64

func tally(t *testing.T, r *datacompare.TableResult) counts {
	t.Helper()
	if r.Table.Why != "" {
		t.Fatalf("%s was not compared: %s", r.Table.Target.Name, r.Table.Why)
	}
	if r.Err != nil {
		t.Fatalf("%s: %v", r.Table.Target.Name, r.Err)
	}
	return counts{r.Count(datacompare.Insert), r.Count(datacompare.Update), r.Count(datacompare.Delete), r.Same}
}

// every is all of a table's differences of the kinds.
func every(r *datacompare.Result, table int, kinds ...datacompare.Kind) datacompare.TableSelection {
	out := datacompare.TableSelection{Table: table}
	for _, k := range kinds {
		out.Picks[k] = datacompare.Pick{All: true, Rows: r.Tables[table].Count(k)}
	}
	return out
}

// everything selects all that was found.
func everything(r *datacompare.Result) datacompare.Selection {
	sel := datacompare.Selection{Sequences: true}
	for i, table := range r.Tables {
		if table.Table.Why == "" && table.Err == nil {
			sel.Tables = append(sel.Tables, every(r, i, datacompare.Insert, datacompare.Update, datacompare.Delete))
		}
	}
	return sel
}

// eachPair runs test for every ordered pair of the engines, and for each older version with itself and with
// PostgreSQL's newest both ways. fill makes a source's tables, once for all its pairs; none reads anything else of it.
func eachPair(t *testing.T, side string, fill func(source place) []string, test func(t *testing.T, source place, target server)) {
	t.Parallel()
	sources := make([]place, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		if s.set() {
			wg.Go(func() {
				p := s.place(t, side+"_"+s.name)
				p.run(t, fill(p)...)
				sources[i] = p
			})
		}
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	for _, target := range servers {
		for i, source := range servers {
			if (source.older || target.older) && source.name != target.name && source.name != "postgres" && target.name != "postgres" {
				continue
			}
			t.Run(source.name+" to "+target.name, func(t *testing.T) {
				for _, s := range []server{source, target} {
					if !s.set() {
						t.Skipf("%s is not set", s.env)
					}
				}
				t.Parallel()
				turn(t, source, target)
				test(t, sources[i], target)
			})
		}
	}
}

// fate is what TestPairs plants at a row: it is missing in the target, only there, changed in one column, or alike.
func fate(id int) datacompare.Kind {
	return []datacompare.Kind{datacompare.Insert, datacompare.Delete, datacompare.Update, datacompare.Update, datacompare.Update, alike, alike, alike}[id%8]
}

const alike = datacompare.Kind(3)

// TestPairs plants differences in a table of every type two engines share, finds exactly those, syncs, and finds
// none left; and then asks the target for each row by literals of its own.
func TestPairs(t *testing.T) {
	random := rand.New(rand.NewPCG(7, 31))
	pick := func(random *rand.Rand, f field) string {
		if random.IntN(8) == 0 {
			return null
		}
		return f.values[random.IntN(len(f.values))]
	}
	rows := make([]record, 160)
	for id := range rows {
		rows[id] = record{}
		for _, f := range fields {
			rows[id][f.name] = pick(random, f)
		}
	}
	has := func(p server) []field {
		return slices.DeleteFunc(slices.Clone(fields), func(f field) bool { return p.typed(f.kind) == "" })
	}
	fill := func(source place) []string {
		out := []string{source.create("every", has(source.server))}
		for id, r := range rows {
			if fate(id) != datacompare.Delete {
				out = append(out, source.insert("every", has(source.server), id, r))
			}
		}
		return out
	}
	eachPair(t, "a", fill, func(t *testing.T, source place, to server) {
		target := to.place(t, "b_"+source.name+"_"+to.name)
		shared := slices.DeleteFunc(has(source.server), func(f field) bool { return to.typed(f.kind) == "" })
		emptyNull := source.oracle() || to.oracle()
		same := func(f field, a, b string) bool {
			if emptyNull {
				if a == "" {
					a = null
				}
				if b == "" {
					b = null
				}
			}
			return a == b
		}
		random := rand.New(rand.NewPCG(7, uint64(len(source.name)*31+len(to.name))))
		out := []string{target.create("every", has(to))}
		var planted counts
		for id, r := range rows {
			planted[fate(id)]++
			there := record{}
			for _, f := range has(to) {
				there[f.name] = null
			}
			for _, f := range shared {
				there[f.name] = r[f.name]
			}
			switch fate(id) {
			case datacompare.Insert:
				continue
			case datacompare.Update:
				f := shared[(id/8*3+id%8-2)%len(shared)]
				for same(f, there[f.name], r[f.name]) {
					there[f.name] = pick(random, f)
				}
			}
			out = append(out, target.insert("every", has(to), id, there))
		}
		target.run(t, out...)

		r := compare(t, source, target)
		left := 0
		for _, c := range r.Tables[0].Table.Columns {
			if c.Why != "" {
				left++
			}
		}
		if want := len(has(source.server)) + len(has(to)) - 2*len(shared); left != want {
			t.Errorf("%d columns were left out, and not %d", left, want)
		}
		if got := tally(t, r.Tables[0]); got != planted {
			for _, row := range r.Tables[0].Shown(datacompare.Update) {
				var id int
				_, _ = fmt.Sscan(row.Target[0].Text, &id)
				if fate(id) != datacompare.Update || len(row.Changed) != 1 {
					logChanged(t, r.Tables[0], row)
				}
			}
			t.Fatalf("found %v, planted %v", got, planted)
		}
		synced, err := r.Sync(t.Context(), everything(r), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := synced.Tables[0]; got.Written != [3]uint64(planted[:3]) || got.New != 0 {
			t.Errorf("wrote %+v, planted %v", got, planted)
		}
		r = compare(t, source, target)
		if got := tally(t, r.Tables[0]); got != (counts{3: planted[0] + planted[1] + planted[3]}) {
			for _, row := range r.Tables[0].Shown(datacompare.Update) {
				logChanged(t, r.Tables[0], row)
			}
			t.Fatalf("after the sync, found %v", got)
		}

		reader, err := target.db.DataReader(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		for id, r := range rows {
			if fate(id) == datacompare.Delete {
				continue
			}
			wheres := []string{fmt.Sprintf("id = %d", id)}
			for _, f := range shared {
				switch v := r[f.name]; {
				case emptyNull && !to.oracle() && (v == null || v == "") && slices.Contains([]string{"varchar", "text", "blob"}, f.kind):
					// Oracle says one for the other, so the target keeps which it had.
					wheres = append(wheres, "("+f.name+"_ IS NULL OR "+f.name+"_ = "+target.literal(f.kind, "")+")")
				case v == null || (emptyNull && v == ""):
					wheres = append(wheres, f.name+"_ IS NULL")
				case !f.loose:
					wheres = append(wheres, f.name+"_ = "+target.literal(f.kind, v))
				}
			}
			query := "SELECT COUNT(*) FROM " + target.table("every") + " WHERE "
			if target.countOn(t, reader, query+strings.Join(wheres, " AND ")) == 1 {
				continue
			}
			for _, w := range wheres[1:] {
				if target.countOn(t, reader, query+wheres[0]+" AND "+w) != 1 {
					t.Errorf("the target does not hold row %d with %.200s", id, w)
				}
			}
		}
	})
}

func logChanged(t *testing.T, r *datacompare.TableResult, row datacompare.Row) {
	t.Helper()
	for _, c := range row.Changed {
		t.Logf("row %s, %s: %.80q and %.80q", row.Target[0].Text, r.Table.Compared()[c].Target.Name, row.Source[c].Text, row.Target[c].Text)
	}
}

// TestKeys compares tables keyed by each type a database sorts its own way.
func TestKeys(t *testing.T) {
	random := rand.New(rand.NewPCG(11, 13))
	letters := []rune("aBcZz_-10éÉ日本😀\uFFFDøÅ~ .'")
	keys := map[string]func(i int) string{
		"varchar": func(i int) string {
			var b strings.Builder
			for range random.IntN(5) {
				b.WriteRune(letters[random.IntN(len(letters))])
			}
			// The number keeps two keys apart in a collation that ignores case or accents.
			return fmt.Sprintf("%s%d", b.String(), i)
		},
		"uuid": func(int) string {
			raw := make([]byte, 16)
			for i := range raw {
				raw[i] = byte(random.UintN(256))
			}
			// MariaDB takes no UUID of a version there is not.
			raw[6], raw[8] = raw[6]&0x0f|0x40, raw[8]&0x3f|0x80
			h := hex.EncodeToString(raw)
			return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
		},
		"char":      func(i int) string { return fmt.Sprintf("%02d", i) + strings.Repeat("é", random.IntN(4)) },
		"decimal":   func(i int) string { return fmt.Sprintf("%d.%d", i*(1-2*(i%2)), 1+random.IntN(9)) },
		"timestamp": func(i int) string { return fmt.Sprintf("%d-01-02 03:04:05.%d", 1800+i*7, 1+random.IntN(9)) },
		"instant":   func(i int) string { return fmt.Sprintf("%d-01-02 03:04:05.%d", 1971+i%60, i+1) },
		"date":      func(i int) string { return fmt.Sprintf("%d-03-04", 1700+i*3) },
		"bytes": func(i int) string {
			raw := make([]byte, 1+random.IntN(6))
			for i := range raw {
				raw[i] = byte(random.UintN(256))
			}
			return hex.EncodeToString(append(raw, byte(i), 1))
		},
	}
	made := map[string][]string{}
	for kind, make := range keys {
		for i := range 90 {
			made[kind] = append(made[kind], make(i))
		}
	}
	names := slices.Sorted(maps.Keys(keys))
	// Of every three rows, one is the target's alone, one the source's alone, and one both have, half of them alike.
	fill := func(p place, target bool) []string {
		var out []string
		for _, kind := range names {
			typed := strings.TrimSuffix(p.typed(kind), " NULL")
			if p.oracle() && kind == "instant" {
				// Oracle keys no TIMESTAMP WITH TIME ZONE.
				typed = "TIMESTAMP(6) WITH LOCAL TIME ZONE"
			}
			table := p.table("by_" + kind)
			out = append(out, "CREATE TABLE "+table+" (k "+typed+" NOT NULL, n "+p.typed("int")+" NOT NULL, v "+p.typed("int")+", PRIMARY KEY (k, n))")
			for i, k := range made[kind] {
				v := i
				if target {
					v += i % 2
				}
				if (target && i%3 != 1) || (!target && i%3 != 0) {
					out = append(out, fmt.Sprintf("INSERT INTO %s (k, n, v) VALUES (%s, %d, %d)", table, p.literal(kind, k), i%3, v))
				}
			}
		}
		return out
	}
	eachPair(t, "c", func(source place) []string { return fill(source, false) }, func(t *testing.T, source place, to server) {
		target := to.place(t, "d_"+source.name+"_"+to.name)
		target.run(t, fill(target, true)...)
		r := compare(t, source, target)
		for _, table := range r.Tables {
			if got := tally(t, table); got != (counts{30, 15, 30, 15}) {
				t.Errorf("%s: found %v", table.Table.Target.Name, got)
			}
		}
		if t.Failed() {
			return
		}
		if _, err := r.Sync(t.Context(), everything(r), nil); err != nil {
			t.Fatal(err)
		}
		for _, table := range compare(t, source, target).Tables {
			if got := tally(t, table); got != (counts{3: 60}) {
				t.Errorf("%s, after the sync: found %v", table.Table.Target.Name, got)
			}
		}
	})
}
