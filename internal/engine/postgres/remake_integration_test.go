package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// remadeCatalogSQL is every row the catalog holds of the two schemas' relations but what a drop and a remake must
// change: its oids, the numbers only a table's own storage has, and pg_attver, which the server itself stamps on a
// column. It is read apart from the code under test, whole
// rows at a time, so a thing nobody thought of shows.
const remadeCatalogSQL = `
WITH rel AS (SELECT c.oid, c.relname, c.relowner, c.relacl, to_jsonb(c) AS j FROM pg_class c WHERE c.relnamespace::regnamespace::text IN ('remade', 'remade2') AND c.relkind IN ('v', 'm', 'r')),
acl AS (
  SELECT r.oid, 0 AS sub, e.* FROM rel r, aclexplode(COALESCE(r.relacl, acldefault('r', r.relowner))) e
  UNION ALL SELECT a.attrelid, a.attnum, e.* FROM rel r JOIN pg_attribute a ON a.attrelid = r.oid, aclexplode(a.attacl) e)
SELECT line FROM (
  SELECT 'class ' || r.relname || ' ' || (r.j - '{oid,reltype,relfilenode,relpages,reltuples,relallvisible,relallfrozen,relfrozenxid,relminmxid,relacl,reltoastrelid}'::text[])::text FROM rel r
  UNION ALL SELECT 'acl ' || r.relname || ' ' || acl.sub || ' ' || acl.grantor::regrole || ' ' || acl.grantee || ' ' || acl.privilege_type || ' ' || acl.is_grantable FROM acl JOIN rel r USING (oid)
  UNION ALL SELECT 'column ' || r.relname || ' ' || ARRAY(SELECT o FROM unnest(a.attoptions) o WHERE o NOT LIKE 'pg\_attver=%')::text || format_type(a.atttypid, NULL) || (to_jsonb(a) - '{attrelid,attacl,attcacheoff,attoptions,atttypid}'::text[] - CASE WHEN a.attname = 'total' THEN 'atttypmod' ELSE '' END)::text FROM rel r JOIN pg_attribute a ON a.attrelid = r.oid AND a.attnum > 0
  UNION ALL SELECT 'default ' || r.relname || ' ' || d.adnum || ' ' || pg_get_expr(d.adbin, d.adrelid) FROM rel r JOIN pg_attrdef d ON d.adrelid = r.oid
  UNION ALL SELECT 'rule ' || r.relname || ' ' || w.rulename || ' ' || w.ev_enabled::text || ' ' || w.is_instead || ' ' || pg_get_ruledef(w.oid) || COALESCE(obj_description(w.oid, 'pg_rewrite'), '') FROM rel r JOIN pg_rewrite w ON w.ev_class = r.oid
  UNION ALL SELECT 'trigger ' || r.relname || ' ' || t.tgenabled::text || ' ' || pg_get_triggerdef(t.oid) || COALESCE(obj_description(t.oid, 'pg_trigger'), '') FROM rel r JOIN pg_trigger t ON t.tgrelid = r.oid WHERE NOT t.tgisinternal
  UNION ALL SELECT 'comment ' || r.relname || ' ' || d.objsubid || ' ' || d.description FROM rel r JOIN pg_description d ON d.objoid = r.oid AND d.classoid = 'pg_class'::regclass
  UNION ALL SELECT 'type ' || r.relname || ' ' || t.typowner::regrole || ' ' || COALESCE(t.typacl::text, '') FROM rel r JOIN pg_type t ON t.typrelid = r.oid
) x(line) ORDER BY line`

func remadeCatalog(t *testing.T, db *PostgreSQL) []string {
	t.Helper()
	return texts(t, db, remadeCatalogSQL)
}

// setUp runs the statements together on one connection, as PostgreSQL itself splits them: a rule's may hold several.
func setUp(t *testing.T, db *PostgreSQL, statements ...string) {
	t.Helper()
	conn, err := db.pool.Acquire(context.WithoutCancel(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Conn().PgConn().Exec(context.WithoutCancel(t.Context()), strings.Join(statements, ";\n")).ReadAll(); err != nil {
		t.Fatalf("%v: %q", err, statements)
	}
}

func texts(t *testing.T, db *PostgreSQL, sql string) []string {
	t.Helper()
	rows, err := db.pool.Query(t.Context(), sql)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// identities are the oids of the views, which only a drop changes.
func identities(t *testing.T, db *PostgreSQL) []string {
	t.Helper()
	return texts(t, db, "SELECT oid || ' ' || relname FROM pg_class WHERE relnamespace::regnamespace::text IN ('remade', 'remade2') AND relkind IN ('v', 'm') ORDER BY 1")
}

var remadeDrop = []string{
	"DROP SCHEMA IF EXISTS remade2 CASCADE", "DROP SCHEMA IF EXISTS remade CASCADE",
	"DROP OWNED BY remade_owner, remade_reader, remade_other, remade_login CASCADE",
	"DROP ROLE IF EXISTS remade_owner", "DROP ROLE IF EXISTS remade_reader", "DROP ROLE IF EXISTS remade_other", "DROP ROLE IF EXISTS remade_login",
}

// remadeDB is three nested views over remade.orders.total with all a view can have, one beside them, and one that
// does not use the column.
func remadeDB(t *testing.T, url string) *PostgreSQL {
	t.Helper()
	if serverOf(url).pooler {
		t.Skip("the server's own run covers remaking views")
	}
	db := testDB(t, url).wrap().(*PostgreSQL)
	enginetest.Try(t, db, "ALTER DEFAULT PRIVILEGES REVOKE ALL ON TABLES FROM remade_other", "ALTER DEFAULT PRIVILEGES GRANT ALL ON TABLES TO CURRENT_USER")
	for range 2 {
		enginetest.Try(t, db, remadeDrop...)
	}
	t.Cleanup(func() {
		for range 2 {
			enginetest.Try(t, db, remadeDrop...)
		}
	})
	options := "security_barrier = true"
	if serverOf(url).version != "14" {
		options += ", security_invoker = true"
	}
	setUp(t, db,
		"CREATE ROLE remade_owner", "CREATE ROLE remade_reader", "CREATE ROLE remade_other", "CREATE ROLE remade_login LOGIN PASSWORD 'remade_login'",
		"CREATE SCHEMA remade", "CREATE SCHEMA remade2",
		"GRANT USAGE, CREATE ON SCHEMA remade, remade2 TO remade_owner, remade_login", "GRANT USAGE ON SCHEMA remade TO remade_reader",
		"CREATE TABLE remade.orders (id int PRIMARY KEY, total numeric(10, 2), code varchar(20), placed date)",
		"CREATE TABLE remade.log (id int, total numeric(10, 2), at interval)",
		"INSERT INTO remade.orders VALUES (1, 10.50, 'a', '2026-01-31'), (2, 20, 'b', '2026-02-01')",
		"GRANT SELECT, INSERT, UPDATE, DELETE ON remade.orders, remade.log TO remade_owner",
		"CREATE FUNCTION remade.touch() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$",
		"CREATE FUNCTION remade.reads_it() RETURNS numeric LANGUAGE plpgsql AS $$ BEGIN RETURN (SELECT sum(total) FROM remade.order_totals); END $$",
		"CREATE VIEW remade.order_totals WITH ("+options+") AS SELECT id, total, code, placed FROM remade.orders WHERE total > 0 AND placed > '2020-01-31' WITH LOCAL CHECK OPTION",
		`CREATE VIEW remade."Monthly ""Report""" ("The Month", total, late) AS
			SELECT date_trunc('month', placed)::date, sum(total), max(placed) + interval '1 day 02:00' FROM remade.order_totals GROUP BY 1`,
		`CREATE VIEW remade2.yearly AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2)
			SELECT n.i, r.total, o.code || E'it''s \\ "quoted"' AS code FROM n JOIN remade."Monthly ""Report""" r ON true JOIN remade.order_totals o ON o.id = n.i`,
		"CREATE VIEW remade.beside AS SELECT o FROM remade.order_totals o",
		"CREATE VIEW remade.of_type AS SELECT ARRAY[NULL::remade.beside] AS rows_of",
		"CREATE VIEW remade.other_column AS SELECT id, code FROM remade.orders",
		// order_totals: an owner that is not the login, grants to all, to one that may grant on, and on a column, less
		// than its owner's own, a default, and comments.
		"ALTER VIEW remade.order_totals OWNER TO remade_owner",
		"GRANT SELECT ON remade.order_totals TO remade_reader WITH GRANT OPTION",
		"GRANT INSERT, DELETE ON remade.order_totals TO PUBLIC",
		"GRANT UPDATE (total, code), SELECT (id) ON remade.order_totals TO remade_other",
		"GRANT UPDATE (total) ON remade.order_totals TO remade_reader WITH GRANT OPTION",
		"REVOKE TRUNCATE, REFERENCES ON remade.order_totals FROM remade_owner",
		`ALTER VIEW remade.order_totals ALTER COLUMN code SET DEFAULT E'it''s \\ new'`,
		"ALTER VIEW remade.order_totals ALTER COLUMN total SET DEFAULT 1.5",
		`COMMENT ON VIEW remade.order_totals IS E'it''s \\ a\nview'`,
		"COMMENT ON COLUMN remade.order_totals.total IS 'the ''total'''",
		// "Monthly "Report"": a trigger, with a comment, and the owner has nothing.
		`CREATE TRIGGER "Re Port" INSTEAD OF UPDATE ON remade."Monthly ""Report""" FOR EACH ROW EXECUTE FUNCTION remade.touch('it''s')`,
		`CREATE TRIGGER each_statement AFTER INSERT ON remade."Monthly ""Report""" FOR EACH STATEMENT EXECUTE FUNCTION remade.touch()`,
		`COMMENT ON TRIGGER "Re Port" ON remade."Monthly ""Report""" IS 'a trigger''s'`,
		`REVOKE ALL ON remade."Monthly ""Report""" FROM CURRENT_USER`,
		// yearly: rules, with a comment.
		"CREATE RULE yearly_log AS ON INSERT TO remade2.yearly DO INSTEAD (INSERT INTO remade.log VALUES (NEW.i, NEW.total, '1 day -02:03:04'); DELETE FROM remade.log WHERE id = 7)",
		"CREATE RULE yearly_nothing AS ON DELETE TO remade2.yearly WHERE OLD.i = 1 DO INSTEAD NOTHING",
		"COMMENT ON RULE yearly_log ON remade2.yearly IS 'keeps a log'",
		"COMMENT ON VIEW remade2.yearly IS 'by year'",
	)
	return db
}

func retype(table, column, dataType string) *dbselectv1.SchemaChange {
	return dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{
		Name: proto.String(table),
		Changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{
			AlterColumn: dbselectv1.AlterColumn_builder{Name: proto.String(column), DataType: proto.String(dataType)}.Build(),
		}.Build()},
	}.Build()}.Build()
}

func refs(views []*dbselectv1.BlockingView) []*dbselectv1.ViewRef {
	var out []*dbselectv1.ViewRef
	for _, v := range views {
		out = append(out, dbselectv1.ViewRef_builder{Schema: proto.String(v.GetSchema()), Name: proto.String(v.GetName())}.Build())
	}
	return out
}

func viewNames(views []*dbselectv1.BlockingView) []string {
	var out []string
	for _, v := range views {
		out = append(out, strings.TrimSpace(v.GetSchema()+"."+v.GetName()+" "+v.GetByHand()))
	}
	return out
}

func blockingViews(t *testing.T, db *PostgreSQL) []*dbselectv1.BlockingView {
	t.Helper()
	views, err := db.BlockingViews(t.Context(), "remade", "orders", []string{"total"})
	if err != nil {
		t.Fatal(err)
	}
	return views
}

// planned is a new type for remade.orders.total with the views in the way remade, and what applies it.
func planned(t *testing.T, db *PostgreSQL) ([]engine.Statement, *engine.Remake) {
	t.Helper()
	changes := []*dbselectv1.SchemaChange{retype("orders", "total", "numeric(14, 2)")}
	remake, err := engine.RemakeViews(t.Context(), db, "remade", changes, refs(blockingViews(t, db)))
	if err != nil {
		t.Fatal(err)
	}
	stmts, err := engine.PlanSchemaAround(t.Context(), db, "remade", changes, remake)
	if err != nil {
		t.Fatal(err)
	}
	return stmts, remake
}

// TestRemakeRefused runs each way a remake can fail, and wants every view as it was, down to its oid.
func TestRemakeRefused(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := remadeDB(t, url)
		before, oids := remadeCatalog(t, db), identities(t, db)
		kept := func(t *testing.T, stmts []engine.Statement, applier engine.DDLApplier, want string) {
			t.Helper()
			applied, err := applier.ApplyDDL(t.Context(), stmts)
			if err == nil || applied != 0 || !strings.Contains(err.Error(), want) {
				t.Fatalf("applied = %d, error = %v", applied, err)
			}
			enginetest.SameLines(t, "the catalog after a refusal", remadeCatalog(t, db), before)
			if got := identities(t, db); !slices.Equal(got, oids) {
				t.Fatalf("the views were made again: %q", got)
			}
		}
		stmts, remake := planned(t, db)
		for i := range len(stmts) + 1 {
			kept(t, slices.Insert(slices.Clone(stmts), i, engine.DDL("SELECT 1 / 0")), remake.Applier, "division by zero")
		}
		// Each statement that puts something back is needed: without it the views are not as they were, and nothing is
		// kept.
		for i, st := range stmts {
			if slices.ContainsFunc(remake.Make, func(m engine.Statement) bool { return m.SQL == st.SQL }) {
				_, err := remake.Applier.ApplyDDL(t.Context(), slices.Delete(slices.Clone(stmts), i, i+1))
				if err == nil {
					t.Fatalf("applied without %s", st.SQL)
				}
				enginetest.SameLines(t, "the catalog after a refusal", remadeCatalog(t, db), before)
			}
		}
		if t.Failed() {
			return
		}

		setUp(t, db, "ALTER DEFAULT PRIVILEGES IN SCHEMA remade GRANT TRIGGER ON TABLES TO remade_other")
		kept(t, stmts, remake.Applier, "is not as it was")
		setUp(t, db, "ALTER DEFAULT PRIVILEGES IN SCHEMA remade REVOKE TRIGGER ON TABLES FROM remade_other")

		setUp(t, db, "GRANT TRIGGER ON remade.beside TO remade_other")
		before = remadeCatalog(t, db)
		kept(t, stmts, remake.Applier, "was altered since")

		// A login that may make a view and owns none cannot drop these.
		login := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "remade_login", "remade_login")).(*PostgreSQL)
		stmts, remake = planned(t, login)
		kept(t, stmts, remake.Applier, "must be owner")
	})
}

func TestRemake(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := remadeDB(t, url)
		apply := func(t *testing.T) {
			t.Helper()
			before, other := remadeCatalog(t, db), identities(t, db)
			stmts, remake := planned(t, db)
			for _, st := range stmts {
				if strings.Contains(strings.ToUpper(st.SQL), "CASCADE") {
					t.Errorf("a statement cascades: %s", st.SQL)
				}
			}
			if applied, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil || applied != len(stmts) {
				t.Fatalf("applied = %d of %d: %v", applied, len(stmts), err)
			}
			enginetest.SameLines(t, "the catalog", remadeCatalog(t, db), before)
			i := slices.IndexFunc(other, func(s string) bool { return strings.HasSuffix(s, " other_column") })
			if !slices.Contains(identities(t, db), other[i]) {
				t.Error("a view that does not use the column was made again")
			}
		}
		if got, want := viewNames(blockingViews(t, db)), []string{"remade2.yearly", `remade.Monthly "Report"`, "remade.of_type", "remade.beside", "remade.order_totals"}; !sameSet(got, want) || got[len(got)-1] != "remade.order_totals" ||
			slices.Index(got, "remade2.yearly") > slices.Index(got, `remade.Monthly "Report"`) {
			t.Fatalf("the views in the way: %q", got)
		}
		apply(t)
		if got := texts(t, db, "SELECT format_type(atttypid, atttypmod) FROM pg_attribute WHERE attrelid IN ('remade.orders'::regclass, 'remade.order_totals'::regclass) AND attname = 'total'"); !slices.Equal(got, []string{"numeric(14,2)", "numeric(14,2)"}) {
			t.Errorf("total is %q", got)
		}
		if got := texts(t, db, "SELECT remade.reads_it()::text || (SELECT string_agg(i || code, ',') FROM remade2.yearly WHERE total = 10.5)"); !slices.Equal(got, []string{`30.501ait's \ "quoted",2bit's \ "quoted"`}) {
			t.Errorf("the views read %q", got)
		}
		setUp(t, db, "INSERT INTO remade2.yearly (i, total) VALUES (3, 4)")
		if got := texts(t, db, "SELECT id || ' ' || total || ' ' || at FROM remade.log"); !slices.Equal(got, []string{"3 4.00 1 day -02:03:04"}) {
			t.Errorf("the rule wrote %q", got)
		}

		t.Run("privileges a new view is given by default", func(t *testing.T) {
			setUp(t, db, "ALTER DEFAULT PRIVILEGES IN SCHEMA remade GRANT ALL ON TABLES TO remade_other", "ALTER DEFAULT PRIVILEGES GRANT SELECT ON TABLES TO PUBLIC, remade_reader",
				"ALTER DEFAULT PRIVILEGES REVOKE DELETE ON TABLES FROM CURRENT_USER")
			t.Cleanup(func() {
				setUp(t, db, "ALTER DEFAULT PRIVILEGES IN SCHEMA remade REVOKE ALL ON TABLES FROM remade_other", "ALTER DEFAULT PRIVILEGES REVOKE SELECT ON TABLES FROM PUBLIC, remade_reader",
					"ALTER DEFAULT PRIVILEGES GRANT ALL ON TABLES TO CURRENT_USER")
			})
			apply(t)
		})

		t.Run("a column given a type and then a name, and a view the changes drop themselves", func(t *testing.T) {
			setUp(t, db, "CREATE VIEW remade.on_its_way AS SELECT total FROM remade.order_totals", "CREATE TABLE remade.lines (id int, amount int)", "CREATE VIEW remade.line_totals AS SELECT id, amount FROM remade.lines")
			before := remadeCatalog(t, db)
			rename := dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("total"), NewName: proto.String("sum total")}.Build()}.Build()
			orders, lines := retype("orders", "total", "numeric(16, 2)"), retype("lines", "amount", "bigint")
			changes := []*dbselectv1.SchemaChange{orders, lines, dbselectv1.SchemaChange_builder{DropView: proto.String("on_its_way")}.Build()}
			listed := slices.DeleteFunc(refs(blockingViews(t, db)), func(r *dbselectv1.ViewRef) bool { return r.GetName() == "on_its_way" })
			listed = append(listed, dbselectv1.ViewRef_builder{Schema: proto.String("remade"), Name: proto.String("line_totals")}.Build())
			remake, err := engine.RemakeViews(t.Context(), db, "remade", changes, listed)
			if err != nil {
				t.Fatal(err)
			}
			stmts, err := engine.PlanSchemaAround(t.Context(), db, "remade", changes, remake)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			meant := func(line string) bool {
				return strings.Contains(line, " on_its_way ") || strings.Contains(line, `"attname": "amount"`)
			}
			enginetest.SameLines(t, "the catalog", slices.DeleteFunc(remadeCatalog(t, db), meant), slices.DeleteFunc(before, meant))
			if got := texts(t, db, "SELECT format_type(atttypid, atttypmod) FROM pg_attribute WHERE attrelid IN ('remade.line_totals'::regclass, 'remade.order_totals'::regclass) AND attname IN ('amount', 'total') ORDER BY 1"); !slices.Equal(got, []string{"bigint", "numeric(16,2)"}) {
				t.Errorf("the views' columns are %q", got)
			}

			together := []*dbselectv1.TableChange{retype("orders", "total", "numeric(14, 2)").GetAlterTable().GetChanges()[0], rename}
			change := dbselectv1.SchemaChange_builder{AlterTable: dbselectv1.TableChanges_builder{Name: proto.String("orders"), Changes: together}.Build()}.Build()
			if remake, err = engine.RemakeViews(t.Context(), db, "remade", []*dbselectv1.SchemaChange{change}, refs(blockingViews(t, db))); err != nil {
				t.Fatal(err)
			}
			if stmts, err = engine.PlanAlterAround(t.Context(), db, "remade", "orders", together, remake); err != nil {
				t.Fatal(err)
			}
			if _, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			if got := texts(t, db, "SELECT sum(total)::text FROM remade.order_totals"); !slices.Equal(got, []string{"30.50"}) {
				t.Errorf("the view reads %q", got)
			}
			setUp(t, db, `ALTER TABLE remade.orders RENAME COLUMN "sum total" TO total`)
		})

		t.Run("a view on a partition of the table", func(t *testing.T) {
			setUp(t, db, "CREATE TABLE remade.events (day int, amount int) PARTITION BY RANGE (day)", "CREATE TABLE remade.events_1 PARTITION OF remade.events FOR VALUES FROM (1) TO (10)",
				"CREATE VIEW remade.first_events AS SELECT amount FROM remade.events_1")
			views, err := db.BlockingViews(t.Context(), "remade", "events", []string{"amount"})
			if err != nil {
				t.Fatal(err)
			}
			changes := []*dbselectv1.SchemaChange{retype("events", "amount", "bigint")}
			remake, err := engine.RemakeViews(t.Context(), db, "remade", changes, refs(views))
			if err != nil {
				t.Fatal(err)
			}
			stmts, err := engine.PlanSchemaAround(t.Context(), db, "remade", changes, remake)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			if got := texts(t, db, "SELECT pg_typeof(amount)::text FROM remade.first_events RIGHT JOIN (SELECT 1) x ON true"); !slices.Equal(got, []string{"bigint"}) {
				t.Errorf("the view's column is %q", got)
			}
		})

		t.Run("a login that is a member of the owner", func(t *testing.T) {
			setUp(t, db, "GRANT remade_owner TO remade_login", "ALTER TABLE remade.orders OWNER TO remade_owner", `ALTER VIEW remade."Monthly ""Report""" OWNER TO remade_owner`,
				"ALTER VIEW remade2.yearly OWNER TO remade_login", "ALTER VIEW remade.beside OWNER TO remade_owner", "ALTER VIEW remade.of_type OWNER TO remade_owner", "GRANT SELECT ON remade.order_totals TO remade_login", "GRANT INSERT, DELETE ON remade.log TO remade_login",
				`GRANT SELECT ON remade."Monthly ""Report""" TO remade_owner`)
			member := enginetest.OpenURL(t, Driver{}, enginetest.As(t, url, "remade_login", "remade_login")).(*PostgreSQL)
			before := remadeCatalog(t, db)
			stmts, remake := planned(t, member)
			if _, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			enginetest.SameLines(t, "the catalog", remadeCatalog(t, db), before)
		})

		t.Run("a search_path that puts another schema before PostgreSQL's own", func(t *testing.T) {
			setUp(t, db, "CREATE FUNCTION remade.sum_of(numeric) RETURNS numeric LANGUAGE sql IMMUTABLE AS $$ SELECT -1.0 $$",
				"CREATE FUNCTION remade.abs(numeric) RETURNS numeric LANGUAGE sql IMMUTABLE AS $$ SELECT -1.0 $$",
				"CREATE VIEW remade.absolute AS SELECT pg_catalog.abs(total) AS positive FROM remade.orders",
				"ALTER ROLE CURRENT_USER SET search_path = remade, pg_catalog")
			t.Cleanup(func() {
				setUp(t, db, "ALTER ROLE CURRENT_USER RESET search_path", "DROP VIEW remade.absolute", "DROP FUNCTION remade.abs(numeric)")
			})
			shadowed := testDB(t, url).wrap().(*PostgreSQL)
			stmts, remake := planned(t, shadowed)
			if _, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatal(err)
			}
			if got := texts(t, db, "SELECT positive::text FROM remade.absolute ORDER BY 1"); !slices.Equal(got, []string{"10.50", "20.00"}) {
				t.Errorf("the view reads %q", got)
			}
		})
	})
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

// TestRemakeByHand is each view that cannot be made again whole: it is named with why, and refused.
func TestRemakeByHand(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		db := remadeDB(t, url)
		tests := map[string]struct {
			setup, clean []string
			want         string
		}{
			"a materialized view": {[]string{"CREATE MATERIALIZED VIEW remade.kept AS SELECT total FROM remade.orders"}, []string{"DROP MATERIALIZED VIEW remade.kept"},
				"remade.kept is a materialized view: remaking it reads all its rows again"},
			"a materialized view over a view": {[]string{"CREATE MATERIALIZED VIEW remade.kept AS SELECT id FROM remade.order_totals"}, []string{"DROP MATERIALIZED VIEW remade.kept"},
				"remade.kept is a materialized view: remaking it reads all its rows again"},
			"a function that returns its rows": {[]string{"CREATE FUNCTION remade.rows_of() RETURNS SETOF remade.beside LANGUAGE sql AS $$ SELECT NULL::remade.beside $$"}, []string{"DROP FUNCTION remade.rows_of()"},
				"remade.beside is used by the function remade.rows_of(), which would have to be dropped too"},
			"a table with a column of its rows": {[]string{"CREATE TABLE remade.holds (b remade.beside[])"}, []string{"DROP TABLE remade.holds"},
				"remade.beside is used by the column remade.holds.b, which would have to be dropped too"},
			"a policy that reads it": {[]string{"CREATE POLICY reads ON remade.log USING (EXISTS (SELECT FROM remade.beside))"}, []string{"DROP POLICY reads ON remade.log"},
				"remade.beside is used by the policy remade.log.reads, which would have to be dropped too"},
			"a table's rule that writes to it": {[]string{"CREATE RULE writes AS ON DELETE TO remade.log DO ALSO DELETE FROM remade.order_totals WHERE id = 7"}, []string{"DROP RULE writes ON remade.log"},
				"remade.order_totals is used by the rule remade.log.writes, which would have to be dropped too"},
			"a grant another made": {[]string{"SET ROLE remade_reader", "GRANT SELECT ON remade.order_totals TO remade_login", "RESET ROLE"}, []string{"REVOKE SELECT ON remade.order_totals FROM remade_reader CASCADE", "GRANT SELECT ON remade.order_totals TO remade_reader WITH GRANT OPTION"},
				"remade.order_totals has a grant made by remade_reader, who is not its owner"},
			"a grant another made on a column": {[]string{"SET ROLE remade_reader", "GRANT UPDATE (total) ON remade.order_totals TO remade_login", "RESET ROLE"}, []string{"REVOKE UPDATE (total) ON remade.order_totals FROM remade_reader CASCADE", "GRANT UPDATE (total) ON remade.order_totals TO remade_reader WITH GRANT OPTION"},
				"remade.order_totals has a grant made by remade_reader, who is not its owner"},
			"an extension's": {[]string{"CREATE EXTENSION IF NOT EXISTS plpgsql", "ALTER EXTENSION plpgsql ADD VIEW remade.beside"}, []string{"ALTER EXTENSION plpgsql DROP VIEW remade.beside"},
				"remade.beside belongs to the extension plpgsql"},
			"rules that use each other": {[]string{"CREATE VIEW remade.loop AS SELECT id FROM remade.beside, remade.order_totals", "CREATE RULE back AS ON DELETE TO remade.beside DO INSTEAD DELETE FROM remade.loop"}, []string{"DROP RULE back ON remade.beside", "DROP VIEW remade.loop"},
				"remade.beside and another view use each other"},
			"a type of its own with a comment": {[]string{"COMMENT ON TYPE remade.beside IS 'a row'"}, []string{"COMMENT ON TYPE remade.beside IS NULL"},
				"remade.beside has a comment or a grant on the type of its rows"},
		}
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				setUp(t, db, tt.setup...)
				t.Cleanup(func() { setUp(t, db, tt.clean...) })
				before, oids := remadeCatalog(t, db), identities(t, db)
				views := blockingViews(t, db)
				if !slices.Contains(viewNames(views), tt.want) {
					t.Errorf("the views in the way: %q", viewNames(views))
				}
				if _, err := engine.RemakeViews(t.Context(), db, "remade", []*dbselectv1.SchemaChange{retype("orders", "total", "numeric(14, 2)")}, refs(views)); err == nil {
					t.Error("a remake was planned")
				}
				if _, err := db.PlanRemake(t.Context(), views); err == nil {
					t.Error("PlanRemake planned a view it cannot make again")
				}
				enginetest.SameLines(t, "the catalog", remadeCatalog(t, db), before)
				if !slices.Equal(identities(t, db), oids) {
					t.Error("a view was made again")
				}
			})
		}

		t.Run("other views than those listed", func(t *testing.T) {
			changes := []*dbselectv1.SchemaChange{retype("orders", "total", "numeric(14, 2)")}
			all := refs(blockingViews(t, db))
			more := append(slices.Clone(all), dbselectv1.ViewRef_builder{Schema: proto.String("remade"), Name: proto.String("other_column")}.Build())
			for name, given := range map[string][]*dbselectv1.ViewRef{"one short": all[1:], "one more": more} {
				if _, err := engine.RemakeViews(t.Context(), db, "remade", changes, given); err == nil || !strings.Contains(err.Error(), "order_totals") {
					t.Errorf("%s: %v", name, err)
				}
			}
			if remake, err := engine.RemakeViews(t.Context(), db, "remade", changes, nil); err != nil || remake != nil {
				t.Errorf("a change that asks for no remake: %v, %v", remake, err)
			}
		})
	})
}

// TestRemakePooled lists what uses a column and remakes its view through a pooler, whose every transaction may be on
// another session.
func TestRemakePooled(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		if !serverOf(url).pooler {
			t.Skip("TestRemake covers the server itself")
		}
		db := testDB(t, url).wrap().(*PostgreSQL)
		schema := "remade_" + strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' {
				return r
			}
			return -1
		}, strings.ToLower(serverOf(url).version))
		drop := "DROP SCHEMA IF EXISTS " + schema + " CASCADE"
		enginetest.Try(t, db, drop)
		t.Cleanup(func() { enginetest.Try(t, db, drop) })
		enginetest.ExecCommitted(t, db, "CREATE SCHEMA "+schema, "CREATE TABLE "+schema+".orders (id int, total int)", "CREATE VIEW "+schema+".totals AS SELECT total FROM "+schema+".orders", "GRANT SELECT ON "+schema+".totals TO PUBLIC")
		changes := []*dbselectv1.SchemaChange{retype("orders", "total", "bigint")}
		assessed, err := engine.AssessDependents(t.Context(), db, schema, changes)
		if err != nil {
			t.Fatal(err)
		}
		if len(assessed) != 1 || len(assessed[0].GetViews()) != 1 || len(assessed[0].GetLevel().GetDependencies()) != 1 {
			t.Fatalf("what uses the column: %v", assessed)
		}
		remake, err := engine.RemakeViews(t.Context(), db, schema, changes, refs(assessed[0].GetViews()))
		if err != nil {
			t.Fatal(err)
		}
		stmts, err := engine.PlanSchemaAround(t.Context(), db, schema, changes, remake)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := remake.Applier.ApplyDDL(t.Context(), stmts); err != nil {
			t.Fatal(err)
		}
		if got := texts(t, db, "SELECT format_type(atttypid, -1) || ' ' || (SELECT relacl::text LIKE '%=r/%' FROM pg_class WHERE oid = attrelid) FROM pg_attribute WHERE attrelid = '"+schema+".totals'::regclass AND attnum = 1"); !slices.Equal(got, []string{"bigint true"}) {
			t.Errorf("the view's column is %q", got)
		}
	})
}
