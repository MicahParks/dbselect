package enginetest

import (
	"context"
	"net/url"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// LoginPassword is the password the login suite makes its login with: a quote, a hyphen, and the three kinds of
// character a password policy asks for.
const LoginPassword = "Ai's-pass-1"

// Logins is a database for the login suite.
type Logins struct {
	// Scripter writes the script: the suite's own database, whose catalog names the schemas it grants.
	Scripter engine.DB
	// Admin runs it: a login that may make logins and grant reads on the suite's tables.
	Admin engine.DB
	// Open opens the suite's database as username, signed in by password.
	Open func(t *testing.T, username, password string) engine.DB
	// Username is the login the suite makes.
	Username string
	// Drop drops the login, before the suite and after it; one refused before is no failure.
	Drop []string
	// Read is a statement of the suite's tables the login runs.
	Read string
	// Refused are statements the database refuses the login: a write to a suite's table, and DDL.
	Refused []string
	// Runs are statements the login runs after them, which the script leaves to the customer.
	Runs []string
}

// Login runs the engine's read-only login script as the admin, then signs in as the login it made, which reads the
// suite's tables and is refused each write.
func Login(t *testing.T, l Logins) {
	ctx := t.Context()
	scripter, ok := l.Scripter.(engine.LoginScripter)
	if !ok {
		t.Fatal("the engine writes no read-only login script")
	}
	drop := func(strict bool) {
		console, err := l.Admin.Console(context.WithoutCancel(ctx))
		if err != nil {
			t.Error(err)
			return
		}
		defer console.Close()
		for _, statement := range l.Drop {
			if refused := refusal(context.WithoutCancel(ctx), console, statement); refused != nil && strict {
				t.Errorf("%s: %v", statement, refused)
			}
		}
	}
	drop(false)
	script, err := scripter.ReadOnlyLoginScript(ctx, engine.Login{Username: l.Username, Password: LoginPassword})
	if err != nil {
		t.Fatal(err)
	}
	console, err := l.Admin.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	Run(t, console, script)
	console.Close()
	if t.Failed() {
		t.Fatalf("the script was refused:\n%s", script)
	}
	t.Cleanup(func() { drop(true) })

	login := l.Open(t, l.Username, LoginPassword)
	defer login.Close()
	reader, err := login.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if refused := refusal(ctx, reader, l.Read); refused != nil {
		t.Errorf("the login cannot read: %s: %v\n%s", l.Read, refused, script)
	}
	for _, statement := range l.Refused {
		if refusal(ctx, reader, statement) == nil {
			t.Errorf("the login ran %s\n%s", statement, script)
		}
	}
	for _, statement := range l.Runs {
		if refused := refusal(ctx, reader, statement); refused != nil {
			t.Errorf("the login cannot run %s: %v\n%s", statement, refused, script)
		}
	}
}

// refusal is the database's refusal of sql on the console, nil where it ran.
func refusal(ctx context.Context, console engine.Console, sql string) *dbselectv1.QueryError {
	var refused *dbselectv1.QueryError
	err := console.Execute(ctx, engine.ExecParams{SQL: sql, MaxRows: 10}, func(e *dbselectv1.ExecuteQueryResponse) error {
		if e.HasFailed() && refused == nil {
			refused = e.GetFailed().GetError()
		}
		return nil
	})
	if err != nil && refused == nil {
		refused = dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	return refused
}

// As is a test URL signed in as username by password in place of its own login.
func As(t *testing.T, raw, username, password string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(username, password)
	return u.String()
}

// OpenURL opens a test database by its URL, closed when the test ends.
func OpenURL(t *testing.T, driver engine.Driver, raw string) engine.DB {
	t.Helper()
	db, err := driver.Open(t.Context(), engine.Params{URL: raw, PoolSize: 2, ConnectTimeout: 10 * time.Second, ApplicationName: "dbselect/test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

// Exec runs each statement on a console of db, failing the test at a refusal. It runs in a test's cleanup too.
func Exec(t *testing.T, db engine.DB, statements ...string) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	for _, statement := range statements {
		if refused := refusal(ctx, console, statement); refused != nil {
			t.Fatalf("%s: %v", statement, refused)
		}
	}
}

// Try runs each statement on a console of db and lets the database refuse it: a drop of what may not be there.
func Try(t *testing.T, db engine.DB, statements ...string) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	console, err := db.Console(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer console.Close()
	for _, statement := range statements {
		_ = refusal(ctx, console, statement)
	}
}
