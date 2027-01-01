package convert_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// server is one a test converts from or to.
type server struct {
	name string
	// env names its URL, empty for SQLite, whose databases are files.
	env string
	// older is a version beside its engine's newest.
	older  bool
	engine dbselectv1.Engine
	// admin and password sign in who may make a schema, the URL's own user where empty.
	admin, password string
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
	{name: "mariadb106", older: true, env: "DBSELECT_TEST_MARIADB106_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect"},
	{name: "mariadb1011", older: true, env: "DBSELECT_TEST_MARIADB1011_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect"},
	{name: "mariadb114", older: true, env: "DBSELECT_TEST_MARIADB114_URL", engine: dbselectv1.Engine_ENGINE_MARIADB, admin: "root", password: "dbselect"},
	{name: "sqlserver2019", older: true, env: "DBSELECT_TEST_SQLSERVER2019_URL", engine: dbselectv1.Engine_ENGINE_SQLSERVER},
	{name: "sqlserver2022", older: true, env: "DBSELECT_TEST_SQLSERVER2022_URL", engine: dbselectv1.Engine_ENGINE_SQLSERVER},
	{name: "oracle21", older: true, env: "DBSELECT_TEST_ORACLE21_URL", engine: dbselectv1.Engine_ENGINE_ORACLE, admin: "system", password: "dbselect-sys"},
	{name: "oracle18", older: true, env: "DBSELECT_TEST_ORACLE18_URL", engine: dbselectv1.Engine_ENGINE_ORACLE, admin: "system", password: "dbselect-sys"},
}

func (s server) set() bool { return s.env == "" || os.Getenv(s.env) != "" }

// place is a schema of its own on a server.
type place struct {
	server
	url    string
	db     engine.Converter
	schema string
}

// rooms hold how many tests beside each other may use a server: one a SQL Server, whose catalog one reads as another
// changes it, and few an Oracle, whose listener refuses more connections than it has processes.
var rooms sync.Map

// turn waits until the servers have room for the test, which holds it to its end. Its parent must hold none.
func turn(t *testing.T, on ...server) {
	size := map[dbselectv1.Engine]int{dbselectv1.Engine_ENGINE_SQLSERVER: 1, dbselectv1.Engine_ENGINE_ORACLE: 3}
	var envs []string
	for _, s := range on {
		if size[s.engine] > 0 && !slices.Contains(envs, s.env) {
			rooms.LoadOrStore(s.env, make(chan struct{}, size[s.engine]))
			envs = append(envs, s.env)
		}
	}
	slices.Sort(envs)
	for _, env := range envs {
		room, _ := rooms.Load(env)
		room.(chan struct{}) <- struct{}{}
		t.Cleanup(func() { <-room.(chan struct{}) })
	}
}

func (s server) open(t *testing.T, url string, readOnly bool) engine.Converter {
	t.Helper()
	all := drivers.All(nil)
	driver := all[s.engine]
	if driver == nil {
		driver = all[dbselectv1.Engine_ENGINE_MYSQL]
	}
	db, err := driver.Open(t.Context(), engine.Params{URL: url, PoolSize: 4, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test", ReadOnly: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db.(engine.Converter)
}

func (s server) place(t *testing.T, name string) place {
	t.Helper()
	p := place{server: s, schema: "dbselect_cv_" + name}
	if s.env == "" {
		p.schema, p.url = "main", "sqlite://"+filepath.Join(t.TempDir(), name+".db")
		if err := os.WriteFile(strings.TrimPrefix(p.url, "sqlite://"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		p.db = p.open(t, p.url, false)
		return p
	}
	p.url = os.Getenv(s.env)
	if s.admin != "" {
		p.url = enginetest.As(t, p.url, s.admin, s.password)
	}
	p.db = p.open(t, p.url, false)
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
SELECT @s += N'DROP VIEW %[1]s.' + QUOTENAME(name) + N';' FROM sys.views WHERE schema_id = SCHEMA_ID('%[1]s');
SELECT @s += N'DROP TABLE %[1]s.' + QUOTENAME(name) + N';' FROM sys.tables WHERE schema_id = SCHEMA_ID('%[1]s');
SELECT @s += N'DROP TYPE %[1]s.' + QUOTENAME(name) + N';' FROM sys.types WHERE is_user_defined = 1 AND schema_id = SCHEMA_ID('%[1]s');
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
	enginetest.Exec(t, p.db, named(create)...)
	t.Cleanup(func() { p.drop(t, named(drop)) })
	return p
}

// drop runs each statement whole, where a console would split one at its semicolons, and lets the database refuse
// it: the schema may not be there.
func (p place) drop(t *testing.T, statements []string) {
	t.Helper()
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

// try commits the statements, {s} in each the place's schema.
func (p place) try(ctx context.Context, statements ...string) error {
	w, err := p.db.DataWriter(ctx)
	if err != nil {
		return err
	}
	defer w.Rollback()
	for _, st := range statements {
		st = strings.ReplaceAll(st, "{s}", p.db.DataDialect().Quote(p.schema))
		if _, err := w.ExecData(ctx, []engine.DataStatement{{SQL: st}}); err != nil {
			return fmt.Errorf("%s: %.300s: %w", p.name, st, err)
		}
	}
	return w.Commit(ctx)
}

func (p place) run(t *testing.T, statements ...string) {
	t.Helper()
	if err := p.try(t.Context(), statements...); err != nil {
		t.Fatal(err)
	}
}

// text is the first value a query of the place's gives, as the test's own proof beside the app's.
func (p place) text(t *testing.T, query string) string {
	t.Helper()
	r, err := p.db.DataReader(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := "none"
	query = strings.ReplaceAll(query, "{s}", p.db.DataDialect().Quote(p.schema))
	err = r.ReadData(t.Context(), engine.DataStatement{SQL: query}, []engine.DataColumn{{}}, func(row [][]byte) error {
		if out = "NULL"; row[0] != nil {
			out = string(row[0])
		}
		return nil
	})
	if err != nil {
		t.Fatalf("%s: %s: %v", p.name, query, err)
	}
	return out
}

// from is what a conversion reads: a place, or a file.
type from interface{ source() convert.Source }

func (p place) source() convert.Source { return convert.Source{DB: p.db, Schema: p.schema} }

func (p place) side() convert.Side { return convert.Side{DB: p.db, Schema: p.schema} }

// fill makes the engine's own fixture.
func (p place) fill(t *testing.T) {
	t.Helper()
	p.run(t, fixtures[p.engine]...)
	for _, statements := range newer[p.engine] {
		if err := p.try(t.Context(), statements...); err != nil {
			t.Logf("not on %s: %v", p.name, err)
		}
	}
}

// young is a table Oracle has only just made, which it reads in no snapshot for a few seconds.
func young(err error) bool { return strings.Contains(err.Error(), "ORA-01466") }

// settled plans the conversion and answers whatever its values say as a person would: a type that holds them where
// one is offered, else the first choice.
func settled(t *testing.T, source from, target place, spec convert.Spec) *convert.Plan {
	t.Helper()
	for range 20 {
		plan, err := convert.NewPlan(t.Context(), source.source(), target.side(), spec)
		if err != nil {
			t.Fatal(err)
		}
		if spec.Tables == nil {
			for _, table := range plan.Tables {
				spec.Tables = append(spec.Tables, convert.TableSpec{Source: table.Source})
			}
		}
		again := false
		var places []int
		for i, table := range plan.Tables {
			for _, why := range table.Problems {
				t.Logf("%s: %s", table.Source, why)
				if strings.Contains(why, "one name") {
					if !again {
						again = true
						rename(&spec.Tables[i], table, why)
					}
				} else {
					t.Errorf("%s: %s", table.Source, why)
				}
			}
			places = append(places, i)
		}
		if again {
			continue
		}
		err = plan.Check(t.Context(), places, func(int, uint64) {}, func(i int, c *convert.Checked) error {
			if c.Err != nil && young(c.Err) {
				again = true
				time.Sleep(time.Second)
				return nil
			}
			if c.Err != nil {
				t.Errorf("%s was not checked: %v", c.Table.Source, c.Err)
			}
			for _, f := range c.Findings {
				t.Logf("%s.%s %s: %s in %d rows, as %.60q; %q or %v", c.Table.Source, f.Column, f.Name, issues[f.Issue], f.Rows, f.Example, f.Type, f.Choices)
				if !f.Blocks {
					continue
				}
				again = true
				asked := columnSpec(&spec.Tables[i], f.Column)
				switch {
				case f.Type != "" && asked.Type == "":
					asked.Type = f.Type
				case len(f.Choices) > 0:
					if asked.Choices == nil {
						asked.Choices = map[convert.Issue]convert.Choice{}
					}
					asked.Choices[f.Issue] = f.Choices[0]
				default:
					t.Errorf("%s.%s has no way out", c.Table.Source, f.Column)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !again || t.Failed() {
			return plan
		}
		plan, err = convert.NewPlan(t.Context(), source.source(), target.side(), spec)
		if err != nil {
			t.Fatal(err)
		}
		open := 0
		err = plan.Check(t.Context(), places, func(int, uint64) {}, func(_ int, c *convert.Checked) error {
			open += c.Open()
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if open == 0 {
			return plan
		}
	}
	t.Fatal("the plan does not settle")
	return nil
}

var issues = map[convert.Issue]string{
	convert.IssueLong: "too long", convert.IssueRange: "out of range", convert.IssueRound: "rounded", convert.IssueUnreadable: "unreadable",
	convert.IssueCharacter: "a character", convert.IssueNull: "NULL", convert.IssueEmpty: "empty", convert.IssueTwice: "twice", convert.IssueOrphan: "orphan", convert.IssueNames: "a name twice",
}

func columnSpec(t *convert.TableSpec, name string) *convert.ColumnSpec {
	i := slices.IndexFunc(t.Columns, func(c convert.ColumnSpec) bool { return c.Source == name })
	if i < 0 {
		t.Columns = append(t.Columns, convert.ColumnSpec{Source: name})
		i = len(t.Columns) - 1
	}
	return &t.Columns[i]
}

// rename gives a table, or one of its columns, another name than the one it shares.
func rename(asked *convert.TableSpec, table *convert.Table, why string) {
	for i, c := range table.Columns {
		if strings.HasPrefix(why, c.Source+" and ") {
			columnSpec(asked, c.Source).Target = fmt.Sprintf("%s_%d", c.Target, i)
			return
		}
	}
	asked.Target = table.Target + "_too"
}

func lefts(out *convert.Outcome) []string {
	var lines []string
	for _, l := range out.Plan.Left {
		lines = append(lines, fmt.Sprintf("%s %s: %s", l.Kind, l.Name, l.Reason()))
	}
	for _, m := range out.Tables {
		for _, l := range m.Table.Left {
			lines = append(lines, fmt.Sprintf("%s.%s (%s): %s", l.Table, l.Name, l.Kind, l.Reason()))
		}
	}
	return lines
}

// meets is whether two servers are a pair: the newest of any two engines, and an older version with the newest of its
// own engine and PostgreSQL, since how a version is read and written does not turn on what is at the other side.
func meets(from, to server) bool {
	switch {
	case !from.older && !to.older:
		return true
	case from.older && to.older:
		return false
	}
	return from.engine == to.engine || !from.older && from.name == "postgres" || !to.older && to.name == "postgres"
}

// TestPairs converts each engine's fixture to every engine, and proves each table.
func TestPairs(t *testing.T) {
	t.Parallel()
	for _, from := range servers {
		if !from.set() {
			continue
		}
		t.Run(from.name, func(t *testing.T) {
			t.Parallel()
			for _, to := range servers {
				if !to.set() || !meets(from, to) {
					continue
				}
				t.Run(to.name, func(t *testing.T) {
					t.Parallel()
					turn(t, from, to)
					source, target := from.place(t, from.name+"_"+to.name+"_s"), to.place(t, from.name+"_"+to.name+"_t")
					source.fill(t)
					pair(t, source, target)
				})
			}
		})
	}
}

func pair(t *testing.T, source, target place) {
	goesOn(t, target, converted(t, source, target))
}

// converted makes the source's tables in the target, and proves each.
func converted(t *testing.T, source from, target place) *convert.Plan {
	t.Helper()
	plan := settled(t, source, target, convert.Spec{})
	if t.Failed() {
		t.Fatalf("not converted:\n%s", plan.Script())
	}
	if why := plan.Ready(); why != "" {
		t.Fatal(why)
	}
	var out *convert.Outcome
	for {
		var err error
		if out, err = plan.Run(t.Context(), func(int, convert.Stage, uint64) {}, nil); err != nil {
			t.Fatal(err)
		}
		if !slices.ContainsFunc(out.Tables, func(m *convert.Made) bool { return m != nil && m.Err != nil && young(m.Err) }) {
			break
		}
		var made []int
		for i, m := range out.Tables {
			if m.Created {
				made = append(made, i)
			}
		}
		if err := out.Drop(t.Context(), made); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
	}
	if os.Getenv("DBSELECT_TEST_SHOW") != "" {
		t.Logf("%s\n%s", plan.Script(), strings.Join(lefts(out), "\n"))
	}
	if out.Err != nil {
		t.Error(out.Err)
	}
	for _, m := range out.Tables {
		if m.Err != nil {
			t.Errorf("%s: %v\n%s", m.Table.Source, m.Err, m.Table.Create[0].SQL)
		}
		for _, l := range m.Left {
			t.Errorf("%s was refused %s %s: %s\n%s", m.Table.Source, l.Kind, l.Name, l.Reason(), l.Source)
		}
	}
	proof := prove(t, out)
	for _, r := range proof.Tables {
		if r == nil || r.Same() {
			continue
		}
		t.Errorf("%s is not the same: %v, %+v", r.Table.Source, r.Err, r.Whole)
		if r.Result == nil {
			continue
		}
		for k := range datacompare.Kind(3) {
			for i, row := range r.Result.Shown(k) {
				if i < 3 {
					t.Logf("%s %v\n%s\n%s", k, row.Changed, brief(row.Source), brief(row.Target))
				}
			}
		}
	}
	return plan
}

// goesOn checks that a row the target numbers itself comes after those copied, and that its defaults are there.
func goesOn(t *testing.T, target place, plan *convert.Plan) {
	t.Helper()
	d := target.db.DataDialect()
	for _, table := range plan.Tables {
		if !strings.EqualFold(table.Source, "counter") {
			continue
		}
		into := "{s}." + d.Quote(table.Target)
		id, label, amount := d.Quote(table.Columns[0].Target), d.Quote(table.Columns[1].Target), d.Quote(table.Columns[2].Target)
		last, err := strconv.Atoi(target.text(t, "SELECT MAX("+id+") FROM "+into))
		if err != nil {
			t.Fatal(err)
		}
		target.run(t, "INSERT INTO "+into+" ("+amount+") VALUES (5)")
		if got := target.text(t, "SELECT "+id+" FROM "+into+" WHERE "+amount+" = 5 AND "+label+" = 'it''s'"); got != strconv.Itoa(last+1) {
			t.Errorf("the row after %d is %s", last, got)
		}
		if err := target.try(t.Context(), "INSERT INTO "+into+" ("+amount+") VALUES (-1)"); err == nil {
			t.Error("the check was not made")
		}
		return
	}
	t.Error("no counter was converted")
}

func brief(values []datacompare.Value) string {
	out := make([]string, len(values))
	for i, v := range values {
		if out[i] = fmt.Sprintf("%.40q", v.Text); v.Null {
			out[i] = "NULL"
		}
	}
	return strings.Join(out, " ")
}

func prove(t *testing.T, out *convert.Outcome) *convert.Proof {
	t.Helper()
	proof, err := out.Prove(t.Context(), func(int, uint64, uint64) {}, func(int, *convert.Proven) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return proof
}
