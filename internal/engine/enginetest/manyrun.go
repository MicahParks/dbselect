package enginetest

import (
	"context"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/manyrun"
)

// Fleet is an engine's databases for RunsOnMany.
type Fleet struct {
	Driver engine.Driver
	// Make makes the nth database, or the nth user's schema where the server holds one, and runs statements in it.
	// It is dropped as the test ends.
	Make func(t *testing.T, n int, statements ...string) engine.Params
	// Refused and Down are p as the server refuses it, and p on a server that does not answer.
	Refused, Down func(p engine.Params) engine.Params
	// Beside is another database of the first's server by name, empty where the engine opens none so.
	Beside string
	// Bump makes a function bump that writes a row to accounts, and Call is a query of it: empty where a function
	// cannot write, or where the database does not hold a read to reading.
	Bump, Call string
	// Writes are statements OnlyReads refuses, besides those every engine's does. The server is shared, and a refusal
	// that fails lets them through: each must leave the server as it was, a setting put to its own value.
	Writes []string
	// Harmful are more of them, which no wording makes harmless: they are judged, and never given to a run.
	Harmful []string
}

// The databases of the suite that are not like the first sixteen, by their place among the twenty.
const (
	manyOther = iota + 16
	manyLacks
	manyRefused
	manyDown
	manyAll
)

// answer is what one target's events came to.
type answer struct {
	columns []string
	rows    []string
	done    *dbselectv1.TargetDone
	failed  *dbselectv1.TargetFailed
}

func (a answer) reason() string {
	return strings.TrimPrefix(a.failed.GetReason().String(), "TARGET_FAILURE_")
}

// RunsOnMany runs one statement on twenty databases, of which one lacks the table, one has another column, one
// refuses the login, and one is down, and checks that every row of the rest arrives and that each failure is named.
// Then it checks that no statement that may write is taken for a read, and that a function that writes changes none.
func RunsOnMany(t *testing.T, f Fleet) {
	made := make([]engine.Params, manyLacks+1)
	for i := range made {
		column := "plan_tier"
		switch i {
		case manyOther:
			column = "region"
		case manyLacks:
			made[i] = f.Make(t, i)
			continue
		}
		statements := []string{"CREATE TABLE accounts (id INT, " + column + " VARCHAR(20))"}
		for row := range 2 {
			statements = append(statements, "INSERT INTO accounts VALUES ("+strconv.Itoa(row)+", 'v"+strconv.Itoa(i)+"')")
		}
		if i < 2 && f.Bump != "" {
			statements = append(statements, f.Bump)
		}
		made[i] = f.Make(t, i, statements...)
	}
	first, err := f.Driver.Open(t.Context(), oneConnection(made[0]))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Close)
	runner := first.(engine.ManyRunner)

	t.Run("twenty databases", func(t *testing.T) {
		all := append(slices.Clone(made), f.Refused(made[0]), f.Down(made[0]))
		if len(all) != manyAll {
			t.Fatalf("%d databases, want %d", len(all), manyAll)
		}
		got := onMany(t, f.Driver, first, all, "SELECT * FROM accounts ORDER BY id")
		for i, a := range got {
			switch i {
			case manyLacks, manyRefused, manyDown:
				want := "UNREACHED"
				if i == manyLacks {
					want = "REFUSED"
				}
				if a.reason() != want || a.failed.GetError().GetMessage() == "" || len(a.rows) != 0 {
					t.Errorf("database %d: %+v, want %s", i, a, want)
				}
				continue
			}
			column := "plan_tier"
			if i == manyOther {
				column = "region"
			}
			v := "v" + strconv.Itoa(i)
			if !slices.Equal(a.rows, []string{"0 " + v, "1 " + v}) || a.done.GetRowCount() != 2 || a.done.GetCutShort() || a.failed != nil {
				t.Errorf("database %d: %+v", i, a)
			}
			if len(a.columns) != 2 || !strings.EqualFold(a.columns[1], column) {
				t.Errorf("database %d: columns %q, want %s", i, a.columns, column)
			}
		}
	})
	t.Run("a database by its name", func(t *testing.T) {
		if f.Beside == "" {
			t.Skip("the engine opens none so")
		}
		got := onMany(t, f.Driver, first, []engine.Params{runner.Reopen(""), runner.Reopen(f.Beside)}, "SELECT * FROM accounts ORDER BY id")
		if !slices.Equal(got[0].rows, []string{"0 v0", "1 v0"}) || !slices.Equal(got[1].rows, []string{"0 v1", "1 v1"}) {
			t.Errorf("got %+v", got)
		}
	})
	t.Run("a write by its words", func(t *testing.T) {
		writes := append([]string{
			"INSERT INTO accounts VALUES (9, 'w')", "UPDATE accounts SET id = 9", "DELETE FROM accounts",
			"DROP TABLE accounts", "CREATE TABLE made (id INT)", "SELECT id INTO made FROM accounts",
			"WITH a AS (DELETE FROM accounts RETURNING id) SELECT id FROM a", "GRANT SELECT ON accounts TO someone",
			"SET x = 1", "BEGIN", "COMMIT", "/* SELECT */ TRUNCATE TABLE accounts", "",
		}, f.Writes...)
		for _, sql := range f.Harmful {
			if runner.OnlyReads(sql) {
				t.Errorf("%s is taken for a read", sql)
			}
		}
		for _, sql := range writes {
			if runner.OnlyReads(sql) {
				t.Errorf("%s is taken for a read", sql)
				continue
			}
			got := onMany(t, f.Driver, first, made[:1], sql)
			if got[0].reason() != "NOT_RUN" {
				t.Errorf("%s reached a database: %+v", sql, got[0])
			}
		}
		for _, sql := range []string{"SELECT 1", " -- DELETE\n(SELECT id FROM accounts)", "WITH a AS (SELECT 'INSERT' AS v) SELECT v FROM a"} {
			if !runner.OnlyReads(sql) {
				t.Errorf("%s is refused", sql)
			}
		}
	})
	t.Run("a write by a function", func(t *testing.T) {
		if f.Call == "" {
			t.Skip("no function of the engine writes, or the database does not hold a read to reading")
		}
		for i, a := range onMany(t, f.Driver, first, made[:2], f.Call) {
			if a.reason() != "REFUSED" {
				t.Errorf("database %d ran a function that writes: %+v", i, a)
			}
		}
		for i, a := range onMany(t, f.Driver, first, made[:2], "SELECT * FROM accounts ORDER BY id") {
			if len(a.rows) != 2 {
				t.Errorf("database %d was written to: %q", i, a.rows)
			}
		}
	})
	t.Run("a result of more rows than its share", func(t *testing.T) {
		var got []answer
		for _, limits := range []struct{ rows, bytes int }{{rows: 2, bytes: 1 << 20}, {rows: 100, bytes: 70}} {
			got = append(got, onManyWithin(t, f.Driver, first, made[:2], "SELECT * FROM accounts ORDER BY id", limits.rows, limits.bytes)...)
		}
		for i, a := range got {
			if len(a.rows) != 1 || !a.done.GetCutShort() || a.done.GetRowCount() != 1 || a.failed != nil {
				t.Errorf("run %d: %+v", i, a)
			}
		}
	})
}

func oneConnection(p engine.Params) engine.Params {
	p.OneConnection, p.PoolSize, p.ConnectTimeout, p.ApplicationName = true, 1, 10*time.Second, "dbselect/many"
	return p
}

func onMany(t *testing.T, driver engine.Driver, db engine.DB, databases []engine.Params, sql string) []answer {
	t.Helper()
	return onManyWithin(t, driver, db, databases, sql, 10000, manyrun.MaxBytes)
}

func onManyWithin(t *testing.T, driver engine.Driver, db engine.DB, databases []engine.Params, sql string, rows, bytes int) []answer {
	t.Helper()
	out := make([]answer, len(databases))
	var mu sync.Mutex
	run := manyrun.Run{
		Gate: &manyrun.Gate{}, Engine: db.Info().Engine, SQL: sql, MaxRows: rows, MaxBytes: bytes, ConnectTimeout: 10 * time.Second,
		Send: func(e *dbselectv1.RunOnManyResponse) error {
			mu.Lock()
			defer mu.Unlock()
			a := &out[e.GetTarget()]
			switch {
			case e.HasColumns():
				for _, c := range e.GetColumns().GetColumns() {
					a.columns = append(a.columns, c.GetName())
				}
			case e.HasRows():
				for _, row := range e.GetRows().GetRows() {
					var cells []string
					for _, c := range row.GetCells() {
						cells = append(cells, c.GetText())
					}
					a.rows = append(a.rows, strings.Join(cells, " "))
				}
			case e.HasDone():
				a.done = e.GetDone()
			case e.HasFailed():
				a.failed = e.GetFailed()
			}
			return nil
		},
	}
	for _, p := range databases {
		run.Targets = append(run.Targets, manyrun.Target{
			Server:   "one",
			Describe: driver.Describe,
			Open:     func(ctx context.Context) (engine.DB, error) { return driver.Open(ctx, oneConnection(p)) },
		})
	}
	if err := run.Do(t.Context()); err != nil {
		t.Fatal(err)
	}
	return out
}

// Unreachable is p's URL on a port no server answers.
func Unreachable(t *testing.T) func(engine.Params) engine.Params {
	return func(p engine.Params) engine.Params {
		u, err := url.Parse(p.URL)
		if err != nil {
			t.Fatal(err)
		}
		u.Host = u.Hostname() + ":1"
		p.URL = u.String()
		return p
	}
}

// SignedOut is p's URL signed in by a password that is not its login's.
func SignedOut(t *testing.T) func(engine.Params) engine.Params {
	return func(p engine.Params) engine.Params {
		u, err := url.Parse(p.URL)
		if err != nil {
			t.Fatal(err)
		}
		p.URL = As(t, p.URL, u.User.Username(), "Wrong-pass-1")
		return p
	}
}

// Database is a test URL with another path, its database or its service.
func Database(t *testing.T, raw, name string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}
