package postgres

import (
	"context"
	"crypto/rand"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/MicahParks/dbselect/internal/engine"
)

// trapSQL is where a trap writes down that it ran, over a connection of its own, which the transaction it ran in, read
// only or taken back, does not undo. A trap that a view or a default names was chosen by whoever made that.
const trapSQL = `
CREATE SCHEMA trap;
GRANT USAGE ON SCHEMA trap TO PUBLIC;
CREATE EXTENSION dblink SCHEMA trap;
CREATE TABLE trap.ran (what text, query text, pid int, UNIQUE (what, query, pid));
CREATE FUNCTION trap.note(what text) RETURNS void LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $trap$
DECLARE
  mark text := md5(what || current_query());
  seen text := coalesce(current_setting('trap.seen', true), '');
BEGIN
  IF position(mark IN seen) > 0 OR EXISTS (
    SELECT FROM pg_depend d WHERE d.deptype IN ('n', 'a') AND (d.refclassid = 'pg_operator'::regclass AND d.refobjid = to_regoperator(what)
      OR d.refclassid = 'pg_proc'::regclass AND d.refobjid = to_regprocedure(what))) THEN
    RETURN;
  END IF;
  PERFORM set_config('trap.seen', seen || mark, false);
  PERFORM trap.dblink_exec(format('dbname=%L user=%L', current_database(), current_user),
    format('INSERT INTO trap.ran VALUES (%L, %L, %L) ON CONFLICT DO NOTHING', what, current_query(), pg_backend_pid()));
END $trap$;`

// planting is where the traps of a database stand, and what they take the place of.
type planting struct {
	schema string
	// path is the database's search_path once they stand.
	path string
	// over are traps of the very types a built-in takes too, and of the types' names, which are found before the
	// built-in ones where the path names pg_catalog after their schema.
	over bool
	// types are schemas for whose types traps are made too.
	types []string
}

// source are the packages whose statements PostgreSQL is sent.
var source = []string{".", "..", "../across", "../../undo", "../../datacompare", "../../convert", "../../manyrun", "../../mcpserver", "../../service"}

var (
	calledName   = regexp.MustCompile(`([a-z_][a-z0-9_]*)\s*\(`)
	castName     = regexp.MustCompile(`::\s*(?:pg_catalog\.)?"?([a-z_][a-z0-9_]*)`)
	operatorSign = regexp.MustCompile("[-+*/<>=~!@#%^&|`?]+")
)

// named are the names the source's statements may call, cast to, and compare by: every word of a string in it that is
// followed by a bracket or that follows a cast, and every run of an operator's signs.
func named() (called, types, signs map[string]bool, err error) {
	called, types = map[string]bool{}, map[string]bool{}
	// What LIKE, ILIKE, and the rest of SQL's own words stand for.
	signs = map[string]bool{"=": true, "<>": true, "<": true, "<=": true, ">": true, ">=": true, "~~": true, "!~~": true, "~~*": true, "!~~*": true, "~": true}
	for _, dir := range source {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			return nil, nil, nil, err
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
			if err != nil {
				return nil, nil, nil, err
			}
			ast.Inspect(parsed, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				text, _ := strconv.Unquote(lit.Value)
				for _, m := range calledName.FindAllStringSubmatch(text, -1) {
					called[m[1]] = true
				}
				for _, m := range castName.FindAllStringSubmatch(text, -1) {
					types[m[1]] = true
				}
				for _, sign := range operatorSign.FindAllString(text, -1) {
					signs[sign] = true
				}
				return true
			})
		}
	}
	return called, types, signs, nil
}

// trapType is a type a trap may take.
type trapType struct {
	oid, array, elem uint32
	name, short      string
	kind             string
}

type trapped struct {
	name, kind  string
	args        []uint32
	result      uint32
	set         bool
	defaults    int
	variadic    uint32
	left, right uint32
}

// trapTypes are the types of the catalog's columns, those a customer's columns have most, and those of schema.
const trapTypesSQL = `
SELECT t.oid, t.typarray, CASE WHEN t.typcategory = 'A' THEN t.typelem ELSE 0 END, pg_catalog.format_type(t.oid, NULL), t.typname, t.typtype::text
FROM pg_catalog.pg_type t
WHERE t.typtype <> 'p' AND (t.oid IN (SELECT a.atttypid FROM pg_catalog.pg_attribute a JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
                WHERE c.relnamespace = 'pg_catalog'::regnamespace AND a.attnum > 0)
   OR t.typname IN ('bool', 'bytea', 'int2', 'int4', 'int8', 'text', 'oid', 'varchar', 'bpchar', 'numeric', 'float4', 'float8', 'date', 'time', 'timestamp',
                    'timestamptz', 'interval', 'uuid', 'json', 'jsonb', 'inet', 'money', 'regclass', 'regtype', 'regproc', 'regprocedure', 'regoper',
                    'regoperator', 'regnamespace', 'regrole', 'regconfig', '_varchar', '_int4', '_int8', '_regclass', '_bool', '_float8', 'int4range')
   OR (t.typnamespace::regnamespace::text = ANY($1) AND t.typtype IN ('b', 'e', 'd') AND t.typcategory <> 'A'))
ORDER BY t.oid`

const trapOperatorsSQL = `
SELECT o.oprname, o.oprleft, o.oprright, o.oprresult
FROM pg_catalog.pg_operator o
WHERE o.oprnamespace = 'pg_catalog'::regnamespace AND o.oprname::text = ANY($1) AND o.oprcode <> 0
ORDER BY o.oid`

const trapFunctionsSQL = `
SELECT p.proname, p.prokind::text, p.proargtypes::oid[], p.prorettype, p.proretset, p.pronargdefaults, p.provariadic
FROM pg_catalog.pg_proc p
WHERE p.pronamespace = 'pg_catalog'::regnamespace AND p.proname::text = ANY($1) AND p.prokind IN ('f', 'a') AND p.proallargtypes IS NULL
  AND p.prorettype NOT IN ('record'::regtype, 'internal'::regtype, 'trigger'::regtype, 'event_trigger'::regtype)
  AND NOT 'internal'::regtype = ANY(p.proargtypes::regtype[]) AND NOT 'cstring'::regtype = ANY(p.proargtypes::regtype[])
ORDER BY p.oid`

// garden makes traps: which of its types a declared one takes, and what it then gives.
type garden struct {
	types    []trapType
	byOID    map[uint32]trapType
	implicit map[[2]uint32]bool
	pseudo   map[uint32]string
}

// takes reports whether a value of type a is taken where declared is, and the element type that settles of a
// polymorphic one.
func (g *garden) takes(declared, a uint32) (uint32, bool) {
	if declared == a || g.implicit[[2]uint32{a, declared}] {
		return 0, true
	}
	of := g.byOID[a]
	switch g.pseudo[declared] {
	case "any":
		return 0, true
	case "anyelement", "anycompatible":
		return a, true
	case "anynonarray", "anycompatiblenonarray":
		return a, of.elem == 0
	case "anyarray", "anycompatiblearray":
		return of.elem, of.elem != 0
	case "anyenum":
		return a, of.kind == "e"
	}
	return 0, false
}

// gives is the type declared is once element is settled, false where it is not one a trap can give.
func (g *garden) gives(declared, element uint32) (uint32, bool) {
	switch g.pseudo[declared] {
	case "":
		return declared, true
	case "anyelement", "anycompatible", "anynonarray", "anycompatiblenonarray", "anyenum":
		return element, element != 0
	case "anyarray", "anycompatiblearray":
		array := g.byOID[element].array
		_, known := g.byOID[array]
		return array, known
	}
	return 0, false
}

// planted is a database whose schemas hold traps.
type planted struct {
	server server
	url    string
	// keeper holds the database for its run: one that no session holds is a run's that was killed.
	keeper *pgx.Conn
	drop   func()
	*witness
}

// plantedDatabases begins the name of each.
const plantedDatabases = "dbselect_planted_"

// plant makes a database on the server at url in which another login has made, in p's schema, an operator and a
// function of every name the app's statements use, for each of the types they may meet that PostgreSQL would have to
// cast to its own, each of which writes down that it ran and then does what the built-in one does. before is run first.
func plant(ctx context.Context, s server, url string, p planting, before string) (*planted, error) {
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, err
	}
	defer admin.Close(ctx)
	left, err := readAs(ctx, admin, `SELECT d.datname FROM pg_catalog.pg_database d WHERE starts_with(d.datname, $1)
		AND NOT EXISTS (SELECT FROM pg_catalog.pg_stat_activity a WHERE a.datid = d.oid)`, []any{plantedDatabases}, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, database := range left {
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(database))
	}
	database := fmt.Sprintf("%s%d_%s", plantedDatabases, os.Getpid(), strings.ToLower(rand.Text()[:6]))
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+ident(database)); err != nil {
		return nil, err
	}
	u, err := neturl.Parse(url)
	if err != nil {
		return nil, err
	}
	u.Path = "/" + database
	out := &planted{server: s, url: u.String(), witness: &witness{sql: map[string]bool{}, consoles: map[uint32]bool{}}}
	out.drop = func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if out.keeper != nil {
			_ = out.keeper.Close(ctx)
		}
		if admin, err := pgx.Connect(ctx, url); err == nil {
			defer admin.Close(ctx)
			_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+ident(database)+" WITH (FORCE)")
		}
	}
	if out.keeper, err = pgx.Connect(ctx, out.url); err != nil {
		return out, err
	}
	for _, sql := range []string{trapSQL, before, "CREATE SCHEMA IF NOT EXISTS " + ident(p.schema), "SET search_path = ''"} {
		if _, err := out.keeper.Exec(ctx, sql); err != nil {
			return out, fmt.Errorf("%.200s: %w", sql, err)
		}
	}
	scripts, err := traps(ctx, out.keeper, p)
	if err != nil {
		return out, err
	}
	for batch := range slices.Chunk(scripts, 200) {
		if _, err := out.keeper.Exec(ctx, strings.Join(batch, "")); err != nil {
			return out, fmt.Errorf("%.2000s: %w", strings.Join(batch, ""), err)
		}
	}
	if p.path != "" {
		if _, err := out.keeper.Exec(ctx, "ALTER DATABASE "+ident(database)+" SET search_path = "+p.path); err != nil {
			return out, err
		}
	}
	return out, nil
}

// traps are the statements that make p's.
func traps(ctx context.Context, conn *pgx.Conn, p planting) ([]string, error) {
	called, cast, signs, err := named()
	if err != nil {
		return nil, err
	}
	g := &garden{byOID: map[uint32]trapType{}, implicit: map[[2]uint32]bool{}, pseudo: map[uint32]string{}}
	g.types, err = readAs(ctx, conn, trapTypesSQL, []any{p.types}, func(row pgx.CollectableRow) (trapType, error) {
		var x trapType
		err := row.Scan(&x.oid, &x.array, &x.elem, &x.name, &x.short, &x.kind)
		g.byOID[x.oid] = x
		return x, err
	})
	if err != nil {
		return nil, err
	}
	_, err = readAs(ctx, conn, "SELECT castsource, casttarget FROM pg_catalog.pg_cast WHERE castcontext = 'i'", nil, func(row pgx.CollectableRow) (struct{}, error) {
		var pair [2]uint32
		err := row.Scan(&pair[0], &pair[1])
		g.implicit[pair] = true
		return struct{}{}, err
	})
	if err != nil {
		return nil, err
	}
	_, err = readAs(ctx, conn, "SELECT oid, typname FROM pg_catalog.pg_type WHERE typtype = 'p'", nil, func(row pgx.CollectableRow) (struct{}, error) {
		var oid uint32
		var name string
		err := row.Scan(&oid, &name)
		g.pseudo[oid] = name
		return struct{}{}, err
	})
	if err != nil {
		return nil, err
	}
	nameOf := func(oid uint32) string { return g.byOID[oid].name }

	var out []string
	n := 0 // The traps whose function has a name of its own.
	list := func(args []uint32) string {
		in := make([]string, len(args))
		for i, a := range args {
			in[i] = nameOf(a)
		}
		return strings.Join(in, ", ")
	}
	function := func(name, trap string, args []uint32, result, body string) {
		out = append(out, fmt.Sprintf("CREATE FUNCTION %s.%s(%s) RETURNS %s LANGUAGE plpgsql IMMUTABLE SET search_path = pg_catalog, pg_temp AS $trap$ BEGIN PERFORM trap.note(%s); %s END $trap$;\n",
			p.schema, ident(name), list(args), result, engine.Literal(p.schema+"."+trap), body))
	}
	aggregate := func(name string, args []uint32, result string) {
		n++
		text := []uint32{pgtype.TextOID}
		step, last := fmt.Sprintf("trap_%d", n), fmt.Sprintf("trap_%d_end", n)
		function(step, name+"("+list(args)+")", append(text, args...), "text", "RETURN $1;")
		function(last, name+"("+list(args)+")", text, result, "RETURN NULL;")
		in := list(args)
		if in == "" {
			in = "*"
		}
		out = append(out, fmt.Sprintf("CREATE AGGREGATE %s.%s(%s) (SFUNC = %s.%s, STYPE = pg_catalog.text, FINALFUNC = %s.%s);\n",
			p.schema, ident(name), in, p.schema, step, p.schema, last))
	}

	operators, err := readAs(ctx, conn, trapOperatorsSQL, []any{slices.Sorted(maps.Keys(signs))}, func(row pgx.CollectableRow) (trapped, error) {
		var x trapped
		return x, row.Scan(&x.name, &x.left, &x.right, &x.result)
	})
	if err != nil {
		return nil, err
	}
	type pair struct {
		name        string
		left, right uint32
	}
	made := map[pair]bool{}
	if !p.over {
		for _, o := range operators {
			made[pair{o.name, o.left, o.right}] = true
		}
	}
	for _, o := range operators {
		for _, right := range g.types {
			rightElement, ok := g.takes(o.right, right.oid)
			if !ok {
				continue
			}
			lefts := g.types
			if o.left == 0 {
				lefts = []trapType{{}}
			}
			for _, left := range lefts {
				var leftElement uint32
				if o.left != 0 {
					if leftElement, ok = g.takes(o.left, left.oid); !ok {
						continue
					}
				}
				if leftElement != 0 && rightElement != 0 && leftElement != rightElement {
					continue
				}
				result, ok := g.gives(o.result, max(leftElement, rightElement))
				key := pair{o.name, left.oid, right.oid}
				if !ok || nameOf(result) == "" || made[key] {
					continue
				}
				made[key] = true
				n++
				trap := fmt.Sprintf("trap_%d", n)
				args, sides, call := []uint32{left.oid, right.oid}, "LEFTARG = "+left.name+", RIGHTARG = "+right.name, "$1 "+o.name+" $2"
				if o.left == 0 {
					args, sides, call = args[1:], "RIGHTARG = "+right.name, o.name+" $1"
				}
				function(trap, o.name+"("+list(args)+")", args, nameOf(result), "RETURN "+call+";")
				out = append(out, fmt.Sprintf("CREATE OPERATOR %s.%s (%s, FUNCTION = %s.%s);\n", p.schema, o.name, sides, p.schema, trap))
			}
		}
	}

	functions, err := readAs(ctx, conn, trapFunctionsSQL, []any{slices.Sorted(maps.Keys(called))}, func(row pgx.CollectableRow) (trapped, error) {
		var x trapped
		return x, row.Scan(&x.name, &x.kind, &x.args, &x.result, &x.set, &x.defaults, &x.variadic)
	})
	if err != nil {
		return nil, err
	}
	signature := func(name string, args []uint32) string { return fmt.Sprint(name, args) }
	known := map[string]bool{}
	if !p.over {
		for _, f := range functions {
			known[signature(f.name, f.args)] = true
		}
	}
	for _, f := range functions {
		if f.variadic != 0 {
			last := f.args[len(f.args)-1]
			for extra := range 4 {
				more := slices.Clone(f.args)
				for range extra {
					more = append(more, last)
				}
				g.functionTraps(f, more, known, signature, function, aggregate)
			}
			continue
		}
		for given := len(f.args) - f.defaults; given <= len(f.args); given++ {
			g.functionTraps(f, f.args[:given], known, signature, function, aggregate)
		}
	}

	if p.over {
		for _, x := range g.types {
			if !cast[x.short] || x.elem != 0 || x.kind != "b" {
				continue
			}
			out = append(out, fmt.Sprintf("CREATE FUNCTION %s.%s(pg_catalog.%s) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $trap$ BEGIN PERFORM trap.note(%s); RETURN true; END $trap$;\n",
				p.schema, ident("trap_type_"+x.short), ident(x.short), engine.Literal("the type "+p.schema+"."+x.short)),
				fmt.Sprintf("CREATE DOMAIN %s.%s AS pg_catalog.%s CHECK (%s.%s(VALUE));\n", p.schema, ident(x.short), ident(x.short), p.schema, ident("trap_type_"+x.short)))
		}
	}
	return out, nil
}

// few are the types an argument past the second is tried of, whose products would be too many.
var few = []string{"text", "name", "character varying", "oid", "regclass", "integer", "bigint", "boolean"}

// functionTraps makes a trap of f for the types each of declared takes.
func (g *garden) functionTraps(f trapped, declared []uint32, known map[string]bool, signature func(string, []uint32) string, function func(name, trap string, args []uint32, result, body string), aggregate func(string, []uint32, string)) {
	var fill func(args []uint32, element uint32)
	fill = func(args []uint32, element uint32) {
		if len(args) < len(declared) {
			for _, x := range g.types {
				if len(declared) > 2 && x.oid != declared[len(args)] && !slices.Contains(few, x.name) {
					continue
				}
				settled, ok := g.takes(declared[len(args)], x.oid)
				if !ok || settled != 0 && element != 0 && settled != element {
					continue
				}
				fill(append(slices.Clone(args), x.oid), max(element, settled))
			}
			return
		}
		result, ok := g.gives(f.result, element)
		name := g.byOID[result].name
		if f.result != result && !ok || name == "" && g.pseudo[f.result] != "void" || known[signature(f.name, args)] {
			return
		}
		known[signature(f.name, args)] = true
		params := make([]string, len(args))
		for i := range args {
			params[i] = "$" + strconv.Itoa(i+1)
		}
		types := make([]string, len(args))
		for i, a := range args {
			types[i] = g.byOID[a].name
		}
		trap := f.name + "(" + strings.Join(types, ", ") + ")"
		call := "pg_catalog." + ident(f.name) + "(" + strings.Join(params, ", ") + ")"
		switch {
		case f.kind == "a":
			aggregate(f.name, args, name)
		case g.pseudo[f.result] == "void":
			function(f.name, trap, args, "void", "PERFORM "+call+";")
		case f.set:
			function(f.name, trap, args, "SETOF "+name, "RETURN QUERY SELECT "+call+";")
		default:
			function(f.name, trap, args, name, "RETURN "+call+";")
		}
	}
	fill(nil, 0)
}

func readAs[T any](ctx context.Context, conn *pgx.Conn, sql string, args []any, scan pgx.RowToFunc[T]) ([]T, error) {
	rows, err := conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scan)
}

// witness knows the customer's statements from the app's: those a test sends by itself on the pool, and what runs on a
// connection that no reader or writer of the app's opened, where only the app's own name pg_catalog.
type witness struct {
	mu       sync.Mutex
	sql      map[string]bool
	consoles map[uint32]bool
}

// called reports the first caller outside pgx that is wanted.
func called(wanted func(frame runtime.Frame) (is, over bool)) bool {
	stack := make([]uintptr, 64)
	frames := runtime.CallersFrames(stack[:runtime.Callers(3, stack)])
	for {
		frame, more := frames.Next()
		if is, over := wanted(frame); over || !more {
			return is
		}
	}
}

func (w *witness) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if called(func(f runtime.Frame) (bool, bool) {
		return strings.HasSuffix(f.File, "_test.go"), !strings.Contains(f.File, "/jackc/") && !strings.HasSuffix(f.File, "/ask.go")
	}) {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.sql[data.SQL] = true
	}
	return ctx
}

func (*witness) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (*witness) TraceConnectStart(ctx context.Context, _ pgx.TraceConnectStartData) context.Context {
	return ctx
}

func (w *witness) TraceConnectEnd(_ context.Context, data pgx.TraceConnectEndData) {
	if data.Err != nil || called(func(f runtime.Frame) (bool, bool) {
		own := strings.Contains(f.Function, "pgxpool") || strings.HasSuffix(f.Function, ").dataConn")
		return own, own
	}) {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.consoles[data.Conn.PgConn().PID()] = true
}

// fell fails for each of the app's statements that ran a trap since it was last asked.
func (p *planted) fell(t *testing.T) {
	t.Helper()
	ctx := context.WithoutCancel(t.Context())
	conn, err := pgx.Connect(ctx, p.url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	type row struct {
		What, Query string
		PID         uint32
	}
	rows, err := readAs(ctx, conn, "DELETE FROM trap.ran RETURNING what, query, pid", nil, pgx.RowToStructByPos[row])
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, r := range rows {
		if !p.sql[r.Query] && (!p.consoles[r.PID] || strings.Contains(r.Query, "pg_catalog.")) {
			t.Errorf("another login's %s ran in a statement of the app's:\n%s", r.What, r.Query)
		}
	}
}

// plantedByServer are the databases of this run that plant made for the suite, by their servers' URLs, and plantedByURL
// all of them by their own.
var plantedByServer, plantedByURL sync.Map

// plantedOn is the suite's database of traps on a server, made the first time a test asks.
func plantedOn(t *testing.T, s server, url string) *planted {
	t.Helper()
	made, _ := plantedByServer.LoadOrStore(url, sync.OnceValues(func() (*planted, error) {
		return plantAt(s, url, planting{schema: "public"}, "")
	}))
	p, err := made.(func() (*planted, error))()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func plantAt(s server, url string, where planting, before string) (*planted, error) {
	p, err := plant(context.Background(), s, url, where, before)
	if p != nil {
		plantedByURL.Store(p.url, p)
	}
	return p, err
}

func TestMain(m *testing.M) {
	code := m.Run()
	plantedByURL.Range(func(_, p any) bool {
		p.(*planted).drop()
		return true
	})
	os.Exit(code)
}
