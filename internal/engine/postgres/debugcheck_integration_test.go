package postgres

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const debugLogin = "dbselect_debug_login"

// openDebugAs opens the server as another login, or another of its databases.
func openDebugAs(t *testing.T, address, login, database string, change func(*engine.Params)) *PostgreSQL {
	t.Helper()
	u, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	if login != "" {
		u.User = url.UserPassword(login, "dbselect")
	}
	if database != "" {
		u.Path = "/" + database
	}
	params := engine.Params{URL: u.String(), PoolSize: 4, ApplicationName: "dbselect/test", ConnectTimeout: 10 * time.Second}
	if change != nil {
		change(&params)
	}
	d, err := openParams(t.Context(), nil, params, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return &PostgreSQL{d}
}

func debugCallOf(id string) *dbselectv1.DebugCall {
	return dbselectv1.DebugCall_builder{Routine: dbselectv1.DebugRoutineCall_builder{Schema: proto.String("dbgtest"), Id: proto.String(id)}.Build()}.Build()
}

// checkDebug is what CheckDebug finds: each problem's first words, with ! before one that blocks.
func checkDebug(t *testing.T, db *PostgreSQL, call *dbselectv1.DebugCall) (*dbselectv1.CheckDebugResponse, string) {
	t.Helper()
	got, err := db.CheckDebug(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	var problems []string
	for _, p := range got.GetProblems() {
		text := strings.Join(strings.Fields(p.GetMessage())[:5], " ")
		if p.GetBlocks() {
			text = "!" + text
		}
		problems = append(problems, text)
	}
	return got, strings.Join(problems, "; ")
}

// fix runs the statement a problem offers, as the superuser db is.
func fix(t *testing.T, db *PostgreSQL, checked *dbselectv1.CheckDebugResponse) {
	t.Helper()
	sql := checked.GetProblems()[0].GetStatement()
	if sql == "" {
		t.Fatalf("no statement mends %q", checked.GetProblems()[0].GetMessage())
	}
	if _, err := db.pool.Exec(t.Context(), sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func TestCheckDebug(t *testing.T) { eachDebugServer(t, testCheckDebug) }

func testCheckDebug(t *testing.T, address string) {
	db := debugEndsDB(t, address)
	checked, problems := checkDebug(t, db, debugCallOf("top(integer, text)"))
	if problems != "" {
		t.Errorf("problems = %s", problems)
	}
	var tables []string
	for _, table := range checked.GetTables() {
		tables = append(tables, fmt.Sprintf("%s.%s %v by %s", table.GetSchema(), table.GetName(), table.GetWrites(), table.GetUnit().GetId()))
	}
	if want := []string{"dbgtest.orders [INSERT] by top(integer, text)", "dbgtest.log [INSERT] by fires()"}; !slices.Equal(tables, want) {
		t.Errorf("tables = %q, want %q", tables, want)
	}
	if got := checked.GetNotUndone(); !slices.Equal(got, []string{plSequence}) || checked.GetCommitsItself() {
		t.Errorf("not undone %q, commits %t", got, checked.GetCommitsItself())
	}
	if checked, _ := checkDebug(t, db, debugCallOf("commits()")); !checked.GetCommitsItself() || len(checked.GetNotUndone()) != 1 {
		t.Errorf("a procedure that commits: %v", checked)
	}
	if _, problems := checkDebug(t, db, debugCallOf("fires()")); problems != "!dbgtest.fires() is a trigger's function," {
		t.Errorf("a trigger's function: %s", problems)
	}
	if checked, problems := checkDebug(t, db, dbselectv1.DebugCall_builder{Statement: proto.String("DELETE FROM dbgtest.orders")}.Build()); problems != "" || len(checked.GetTables()) != 1 {
		t.Errorf("a statement: %s, %v", problems, checked.GetTables())
	}
	pooled := openDebugAs(t, address, "", "", func(p *engine.Params) { p.Pooler = true })
	if _, problems := checkDebug(t, pooled, debugCallOf("holds()")); problems != "!The connection goes through a" {
		t.Errorf("through a pooler: %s", problems)
	}
	if _, err := pooled.OpenDebug(t.Context(), engine.DebugCall{Statement: "SELECT 1", Abandoned: time.Minute}); err == nil {
		t.Error("a debugging starts through a pooler")
	}
}

const debugReachSQL = `
CREATE TABLE dbgtest.nums (n int);
CREATE MATERIALIZED VIEW dbgtest.summed AS SELECT sum(n) FROM dbgtest.nums;
CREATE FUNCTION dbgtest.in_sql() RETURNS void LANGUAGE sql AS $$ INSERT INTO dbgtest.nums VALUES (1) $$;
CREATE FUNCTION dbgtest.in_atomic() RETURNS void LANGUAGE sql BEGIN ATOMIC INSERT INTO dbgtest.nums VALUES (1); END;
CREATE FUNCTION dbgtest.by_sql() RETURNS void LANGUAGE plpgsql AS $$ BEGIN PERFORM dbgtest.in_sql(); END $$;
CREATE FUNCTION dbgtest.by_atomic() RETURNS void LANGUAGE plpgsql AS $$ BEGIN PERFORM dbgtest.in_atomic(); END $$;
CREATE FUNCTION dbgtest.by_query() RETURNS SETOF int LANGUAGE plpgsql AS $$ BEGIN RETURN QUERY UPDATE dbgtest.nums SET n = 1 RETURNING n; END $$;
CREATE FUNCTION dbgtest.by_loop() RETURNS void LANGUAGE plpgsql AS $$
DECLARE r record; BEGIN FOR r IN DELETE FROM dbgtest.nums RETURNING n LOOP PERFORM 1; END LOOP; END $$;
CREATE FUNCTION dbgtest.by_do() RETURNS void LANGUAGE plpgsql AS $$ BEGIN DO 'BEGIN DELETE FROM dbgtest.nums; END'; END $$;
CREATE FUNCTION dbgtest.by_refresh() RETURNS void LANGUAGE plpgsql AS $$ BEGIN REFRESH MATERIALIZED VIEW dbgtest.summed; END $$;
CREATE FUNCTION dbgtest.by_link() RETURNS void LANGUAGE plpgsql AS $$ BEGIN PERFORM dblink_exec('', 'DELETE FROM dbgtest.nums'); END $$;
`

// TestCheckDebugReach writes in each place a write can stand in.
func TestCheckDebugReach(t *testing.T) { eachDebugServer(t, testCheckDebugReach) }

func testCheckDebugReach(t *testing.T, address string) {
	db := debugDB(t, address)
	enginetest.Exec(t, db, debugReachSQL)
	for call, want := range map[string]string{
		"by_sql()": "nums INSERT", "by_atomic()": "nums INSERT", "by_query()": "nums UPDATE", "by_loop()": "nums DELETE",
		"by_do()": "nums DELETE", "by_refresh()": "summed REFRESH", "by_link()": "",
		"DO $$ BEGIN DELETE FROM dbgtest.nums; END $$":              "nums DELETE",
		"DO LANGUAGE plpgsql 'BEGIN DELETE FROM dbgtest.nums; END'": "nums DELETE",
		"EXPLAIN (ANALYZE, COSTS OFF) DELETE FROM dbgtest.nums":     "nums DELETE",
		"EXPLAIN ANALYZE VERBOSE UPDATE dbgtest.nums SET n = 1":     "nums UPDATE",
	} {
		asked := debugCallOf(call)
		if strings.Contains(call, " ") {
			asked = dbselectv1.DebugCall_builder{Statement: proto.String(call)}.Build()
		}
		checked, _ := checkDebug(t, db, asked)
		var tables []string
		for _, table := range checked.GetTables() {
			tables = append(tables, table.GetName()+" "+strings.Join(table.GetWrites(), " "))
		}
		if got := strings.Join(tables, ", "); got != want {
			t.Errorf("%s writes to %q, want %q", call, got, want)
		}
		if outside := slices.Contains(checked.GetNotUndone(), plElsewhere); outside != (call == "by_link()") {
			t.Errorf("%s: not undone %q", call, checked.GetNotUndone())
		}
	}
}

// TestDebugPlanted debugs where anybody may make an operator in the login's search_path: one that takes two types as
// they are comes before pg_catalog's, and would run with the login's rights.
func TestDebugPlanted(t *testing.T) { eachDebugServer(t, testDebugPlanted) }

func testDebugPlanted(t *testing.T, address string) {
	admin := debugEndsDB(t, address)
	drop := []string{"DROP SCHEMA dbgtest CASCADE", "DO 'BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = ''" + debugLogin + "'') THEN DROP OWNED BY " + debugLogin + "; DROP ROLE " + debugLogin + "; END IF; END'"}
	enginetest.Exec(t, admin, drop[1], "CREATE ROLE "+debugLogin+" LOGIN PASSWORD 'dbselect'", "GRANT USAGE, CREATE ON SCHEMA dbgtest TO "+debugLogin,
		"GRANT ALL ON ALL TABLES IN SCHEMA dbgtest TO "+debugLogin, "ALTER FUNCTION dbgtest.holds() OWNER TO "+debugLogin,
		// Where the extension's own schema is open to all, as public is up to 14, so is the debugger's search_path.
		`DROP EXTENSION pldbgapi`, `CREATE EXTENSION pldbgapi SCHEMA public`,
		// A sequence keeps its count through a rollback.
		"CREATE SEQUENCE public.caught", "GRANT ALL ON SEQUENCE public.caught TO PUBLIC", "GRANT ALL ON SCHEMA dbgtest TO PUBLIC")
	t.Cleanup(func() { enginetest.Exec(t, admin, drop...) })
	kinds := []string{"oid", "int4", "int8", "regclass", "regtype", "regproc", "regprocedure", "name", "text"}
	trap := func(name, types string) string {
		return "CREATE FUNCTION public." + name + "(" + types + ") RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_catalog.nextval('public.caught'); RETURN NULL; END $$"
	}
	var plant []string
	for i, left := range kinds {
		for j, right := range kinds {
			for k, operator := range []string{"=", "<>", "!~", "~~"} {
				var there bool
				if err := admin.pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM pg_operator WHERE oprname = $1 AND oprleft = $2::text::regtype AND oprright = $3::text::regtype)", operator, left, right).Scan(&there); err != nil {
					t.Fatal(err)
				}
				if there {
					continue
				}
				name := fmt.Sprintf("trap_%d_%d_%d", i, j, k)
				plant = append(plant, trap(name, left+", "+right), fmt.Sprintf("CREATE OPERATOR public.%s (LEFTARG = %s, RIGHTARG = %s, FUNCTION = public.%s)", operator, left, right, name))
			}
		}
	}
	plant = append(plant, trap("unnest", "oidvector"), trap("pldbg_oid_debug", "int4"), trap("pldbg_oid_debug", "regproc"), trap("pldbg_set_breakpoint", "int4, int4, int4"))
	enginetest.Exec(t, admin, plant...)

	db := openDebugAs(t, address, debugLogin, "", nil)
	before := texts(t, admin, "SELECT last_value::text || is_called FROM public.caught")
	checked, _ := checkDebug(t, db, debugCallOf("holds()"))
	if len(checked.GetProblems()) > 0 {
		fix(t, admin, checked)
	}
	g := callDebug(t, db, "holds()")
	g.breakAt("holds():8", "holds():11")
	g.want(goOn, "breakpoint holds:8")
	if _, err := g.run.Holds(t.Context()); err != nil {
		t.Error(err)
	}
	g.want(goOn, "breakpoint holds:11")
	g.want(goOn, "returned wrote=true ")
	stop(t, g)
	if after := texts(t, admin, "SELECT last_value::text || is_called FROM public.caught"); !slices.Equal(after, before) {
		t.Errorf("another's operator ran as the login: %q, then %q", before, after)
	}
}

// TestDebugExtension starts in a database without the extension, and with the version that any login may use.
func TestDebugExtension(t *testing.T) { eachDebugServer(t, testDebugExtension) }

func testDebugExtension(t *testing.T, address string) {
	admin := debugDB(t, address)
	const database = "dbselect_debug_bare"
	drop := "DROP DATABASE IF EXISTS " + database + " WITH (FORCE)"
	for _, sql := range []string{drop, "CREATE DATABASE " + database + " TEMPLATE template0"} {
		if _, err := admin.pool.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	db := openDebugAs(t, address, "", database, nil)
	t.Cleanup(func() {
		db.Close()
		enginetest.Exec(t, admin, drop)
	})
	enginetest.Exec(t, db, "CREATE SCHEMA dbgtest", "CREATE FUNCTION dbgtest.f() RETURNS int LANGUAGE plpgsql AS 'BEGIN PERFORM 1; RETURN 1; END'")
	checked, problems := checkDebug(t, db, debugCallOf("f()"))
	if problems != "!The extension pldbgapi, which debugs" {
		t.Errorf("without the extension: %s", problems)
	}
	if _, err := db.OpenDebug(t.Context(), engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "f()")}, Abandoned: time.Minute}); err == nil {
		t.Error("a debugging starts without the extension")
	}
	fix(t, db, checked)
	if _, problems := checkDebug(t, db, debugCallOf("f()")); problems != "" {
		t.Errorf("with the extension: %s", problems)
	}
	g := callDebug(t, db, "f()")
	g.want(into, "start f:4")
	g.want(goOn, "returned wrote=false ")

	enginetest.Exec(t, db, "DROP EXTENSION pldbgapi")
	if _, err := db.pool.Exec(t.Context(), "CREATE EXTENSION pldbgapi VERSION '1.1'"); err != nil {
		t.Skipf("the server's package has no 1.1: %v", err)
	}
	checked, problems = checkDebug(t, db, debugCallOf("f()"))
	if problems != "This database has pldbgapi 1.1," {
		t.Errorf("with the old extension: %s", problems)
	}
	fix(t, db, checked)
	if _, problems := checkDebug(t, db, debugCallOf("f()")); problems != "" {
		t.Errorf("with the extension updated: %s", problems)
	}
}

// TestDebugLogin debugs as a login that is no superuser, which PostgreSQL's debugger lets into its own routines alone.
func TestDebugLogin(t *testing.T) { eachDebugServer(t, testDebugLogin) }

func testDebugLogin(t *testing.T, address string) {
	admin := debugEndsDB(t, address)
	drop := []string{"DROP SCHEMA dbgtest CASCADE", "DO 'BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = ''" + debugLogin + "'') THEN DROP OWNED BY " + debugLogin + "; DROP ROLE " + debugLogin + "; END IF; END'"}
	enginetest.Exec(t, admin, drop[1], "CREATE ROLE "+debugLogin+" LOGIN PASSWORD 'dbselect'", "GRANT USAGE ON SCHEMA dbgtest TO "+debugLogin,
		"GRANT ALL ON ALL TABLES IN SCHEMA dbgtest TO "+debugLogin)
	t.Cleanup(func() {
		enginetest.Exec(t, admin, drop...)
	})
	db := openDebugAs(t, address, debugLogin, "", nil)
	checked, problems := checkDebug(t, db, debugCallOf("holds()"))
	if problems != "!This login may not use; !dbgtest.holds() belongs to dbselect, and" {
		t.Fatalf("without a grant: %s", problems)
	}
	// The extension's schema may hold other functions, which are not the debugger's to grant.
	if sql := checked.GetProblems()[0].GetStatement(); strings.Contains(sql, "ALL FUNCTIONS") || !strings.Contains(sql, `USAGE ON SCHEMA "dbg ext" TO`) || strings.Count(sql, "pldbg_") != 14 {
		t.Errorf("the grants are %s", sql)
	}
	fix(t, admin, checked)
	_, problems = checkDebug(t, db, debugCallOf("holds()"))
	if problems != "!dbgtest.holds() belongs to dbselect, and" {
		t.Fatalf("with the grant: %s", problems)
	}
	enginetest.Exec(t, admin, "ALTER FUNCTION dbgtest.holds() OWNER TO "+debugLogin)
	if _, problems := checkDebug(t, db, debugCallOf("holds()")); problems != "" {
		t.Fatalf("as the owner: %s", problems)
	}
	enginetest.Exec(t, admin, `CREATE FUNCTION dbgtest.as_owner() RETURNS text LANGUAGE plpgsql SECURITY DEFINER AS $$
DECLARE
  who text;
BEGIN
  who := current_user;
  who := who || '!';
  RETURN who;
END $$`, `CREATE FUNCTION dbgtest.reaches() RETURNS text LANGUAGE plpgsql AS $$
DECLARE
  who text;
BEGIN
  UPDATE dbgtest.held SET n = 1 WHERE id = 1;
  who := dbgtest.as_owner();
  RETURN who;
END $$`, "ALTER FUNCTION dbgtest.reaches() OWNER TO "+debugLogin)

	g := callDebug(t, db, "holds()")
	g.breakAt("holds():8", "holds():11")
	g.want(goOn, "breakpoint holds:8")
	g.want(goOn, "breakpoint holds:11")
	if got := g.variables(0); got != "n@3=1" {
		t.Errorf("variables = %s", got)
	}
	pids := g.pids()
	stop(t, g)
	gone(t, db, pids[:1], 0)
	gone(t, db, pids, time.Second)

	// A routine that runs as its owner: the login's own guard may not take such a target, so no breakpoint may hold it.
	for _, kill := range []int{-1, 0, 1, 2} {
		t.Run(fmt.Sprint("kills ", kill), func(t *testing.T) {
			g := callDebug(t, db, "reaches()")
			g.breakAt("reaches():9", "as_owner():9", "as_owner():10")
			g.want(goOn, "breakpoint reaches:9")
			g.want(goOn, "breakpoint as_owner:9 < reaches:9")
			g.want(goOn, "breakpoint as_owner:10 < reaches:9")
			if got := g.variables(0); got != "who@3=dbselect" {
				t.Errorf("variables = %s", got)
			}
			pids := g.pids()
			if kill >= 0 {
				if _, err := admin.pool.Exec(t.Context(), "SELECT pg_terminate_backend($1)", pids[kill]); err != nil {
					t.Fatal(err)
				}
				// A target told to end ends when it goes on, and a lost guard is the app's to see.
				if kill != 1 {
					stop(t, g)
				}
				gone(t, admin, pids[:1], 4*time.Second)
			}
			stop(t, g)
			gone(t, admin, pids, time.Second)
		})
	}
	// One that commits by itself keeps a breakpoint under it where the guard may take it, and never where it may not.
	enginetest.Exec(t, admin, `CREATE PROCEDURE dbgtest.commits_after() LANGUAGE plpgsql AS $$
DECLARE
  who text;
BEGIN
  INSERT INTO dbgtest.log VALUES (1, 'committed');
  who := dbgtest.as_owner();
  COMMIT;
END $$`, "ALTER PROCEDURE dbgtest.commits_after() OWNER TO "+debugLogin, "TRUNCATE dbgtest.log")
	for _, in := range []string{"commits_after:9", "as_owner:9 < commits_after:8"} {
		t.Run("before a commit in "+in, func(t *testing.T) {
			g := openDebug(t, db, engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "commits_after()")}, NoTransaction: true})
			g.want(into, "start commits_after:7")
			g.want(over, "step commits_after:8")
			if strings.HasPrefix(in, "as_owner") {
				g.want(into, "step "+in)
			} else {
				g.want(over, "step "+in)
			}
			pids := g.pids()
			enginetest.Exec(t, admin, fmt.Sprintf("SELECT pg_terminate_backend(%d)", pids[1]))
			gone(t, admin, pids[:2], 4*time.Second)
			if got := texts(t, admin, "SELECT note FROM dbgtest.log"); len(got) > 0 && in == "commits_after:9" {
				t.Errorf("the procedure went on and committed %q", got)
			}
			stop(t, g)
		})
	}
	// pldbgapi still lists a target that ended as it began to wait, as its login's, and a later session gets its number.
	enginetest.Exec(t, admin, `CREATE FUNCTION dbgtest.leaves() RETURNS bool LANGUAGE plpgsql AS $$
DECLARE
  ending bool := pg_terminate_backend(pg_backend_pid());
BEGIN
  ending := true;
  RETURN ending;
END $$`)
	// PostgreSQL 17 and later gives a number again only after all others, and the dead target would stay listed.
	var version int
	if err := admin.pool.QueryRow(t.Context(), "SELECT current_setting('server_version_num')::int").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version < 170000 {
		other, err := admin.pool.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.Exec(t.Context(), `SELECT "dbg ext".pldbg_oid_debug('dbgtest.leaves()'::regprocedure)`); err != nil {
			t.Fatal(err)
		}
		if _, err := other.Exec(t.Context(), "SELECT dbgtest.leaves()"); err == nil {
			t.Fatal("the other session did not end")
		}
		other.Release()
		g := openDebug(t, db, engine.DebugCall{RoutineCall: engine.RoutineCall{Routine: db.debugRoutine(t, "holds()")}})
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		if _, err := g.run.(*plRun).s.attach(ctx); ctx.Err() == nil {
			t.Errorf("the proxy did not wait for its own target: %v", err)
		}
		cancel()
		stop(t, g)
	}
	g = callDebug(t, db, "reaches()")
	g.want(into, "start reaches:8")
	g.want(over, "step reaches:9")
	g.want(into, "step as_owner:9 < reaches:9")
	g.want(out, "step reaches:10")
	g.want(goOn, "returned wrote=true ")
}
