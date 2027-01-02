package postgres

import (
	"context"
	"fmt"
	"maps"
	neturl "net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// equalColumns are columns of the types whose = the page writes, by name.
var equalColumns = map[string]string{
	"text": "text", "varchar": "varchar(20)", "bpchar": "char(5)", "name": "name", "inner_char": `"char"`, "int": "int", "bigint": "bigint", "numeric": "numeric(10,2)", "double": "float8",
	"boolean": "boolean", "oid": "oid", "date": "date", "timestamp": "timestamp", "timestamptz": "timestamptz", "interval": "interval", "uuid": "uuid", "bytea": "bytea", "jsonb": "jsonb", "json": "json", "point": "point",
	"inet": "inet", "cidr": "cidr", "varbit": "varbit(8)", "tsvector": "tsvector", "money": "money", "xid": "xid", "regclass": "regclass", "regtype": "regtype", "regproc": "regproc",
	"int4range": "int4range", "nummultirange": "nummultirange", "text_array": "text[]", "varchar_array": "varchar(9)[]", "int_array": "int[]", "numeric_array": "numeric[]",
	"citext": "ext.citext", "citext_array": "ext.citext[]", "hstore": "ext.hstore", "ltree": "ext.ltree", "mood": "ours.mood", "mood_array": "ours.mood[]",
	"ours_range": "ours.mood_range", "short": "ours.short", "short_array": "ours.short[]", "short_citext": "ours.short_citext",
}

const equalSetup = `
CREATE SCHEMA ext; CREATE SCHEMA ours; CREATE SCHEMA theirs;
CREATE EXTENSION citext SCHEMA ext; CREATE EXTENSION hstore SCHEMA ext; CREATE EXTENSION ltree SCHEMA ext; CREATE EXTENSION cube SCHEMA ext; CREATE EXTENSION isn SCHEMA ext; CREATE EXTENSION seg SCHEMA ext;
CREATE TYPE ours.mood AS ENUM ('sad', 'glad'); CREATE TYPE ours.mood_range AS RANGE (SUBTYPE = ours.mood);
CREATE DOMAIN ours.short AS varchar(9); CREATE DOMAIN ours.shorter AS ours.short; CREATE DOMAIN ours.short_citext AS ext.citext;
CREATE TYPE theirs.odd AS (x text); CREATE DOMAIN theirs.worded AS text; CREATE TYPE theirs.mood AS ENUM ('sad');
CREATE TABLE ours.text (a int);`

// ownDatabase makes a database in which no one has made anything, and returns its URL.
func ownDatabase(t *testing.T, url, name string) string {
	t.Helper()
	admin := openDB(t, url).pool
	clear := "DROP DATABASE IF EXISTS " + name + " WITH (FORCE)"
	for _, sql := range []string{clear, "CREATE DATABASE " + name} {
		if _, err := admin.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), clear); err != nil {
			t.Error(err)
		}
	})
	own, err := neturl.Parse(url)
	if err != nil {
		t.Fatal(err)
	}
	own.Path = "/" + name
	return own.String()
}

// equalTook is the schemas whose = a bare one in the view v is.
const equalTook = `
SELECT DISTINCT n.nspname::text
FROM pg_catalog.pg_rewrite r CROSS JOIN LATERAL pg_catalog.regexp_matches(r.ev_action::text, ':opno ([0-9]+)', 'g') m
JOIN pg_catalog.pg_operator o ON o.oid = m[1]::oid JOIN pg_catalog.pg_namespace n ON n.oid = o.oprnamespace
WHERE r.ev_class = 'ours.v'::regclass`

// TestEqualSchema makes one = at a time that could be taken for a column's own, and asks the server which it takes for
// each column whose condition is written with a bare one: none but the column's own.
func TestEqualSchema(t *testing.T) {
	t.Parallel()
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		own := ownDatabase(t, url, "equal_db")
		names := slices.Sorted(maps.Keys(equalColumns))
		defined := make([]string, len(names))
		for i, name := range names {
			defined[i] = ident(name) + " " + equalColumns[name]
		}
		first := openDB(t, own)
		enginetest.ExecCommitted(t, first, equalSetup, "CREATE TABLE ours.t ("+strings.Join(defined, ", ")+")")

		// named are the columns whose condition names a schema.
		named := func(t *testing.T, db *DB) map[string]string {
			t.Helper()
			r, err := db.Relation(t.Context(), "ours", "t")
			if err != nil {
				t.Fatal(err)
			}
			out := map[string]string{}
			for _, c := range r.GetColumns() {
				if c.GetEqualSchema() != "" {
					out[c.GetName()] = c.GetEqualSchema()
				}
			}
			return out
		}
		// bare fails where the server takes another = than a column's own for one that no schema is named for.
		bare := func(t *testing.T, db *DB, with map[string]string) {
			t.Helper()
			var compared []string
			for _, name := range names {
				if _, ok := with[name]; !ok {
					column, null := ident(name), "NULL"
					switch {
					case strings.HasPrefix(name, "reg"):
						null += "::" + equalColumns[name]
					case name == "json", name == "point":
						column += "::text"
					}
					compared = append(compared, column+" = "+null)
				}
			}
			if len(compared) == 0 {
				return
			}
			tx, err := db.pool.BeginTx(t.Context(), pgx.TxOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }()
			if _, err := tx.Exec(t.Context(), "CREATE VIEW ours.v AS SELECT FROM ours.t WHERE ("+strings.Join(compared, ") AND (")+")"); err != nil {
				t.Fatal(err)
			}
			rows, err := tx.Query(t.Context(), equalTook)
			if err != nil {
				t.Fatal(err)
			}
			took, err := pgx.CollectRows(rows, pgx.RowTo[string])
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(took, "theirs") {
				t.Errorf("an = of theirs is taken for one of %q, while these name a schema: %v", compared, with)
			}
		}

		t.Run("the extensions' names not at all", func(t *testing.T) {
			enginetest.ExecCommitted(t, first, "ALTER DATABASE equal_db SET search_path = public")
			if got, want := named(t, openDB(t, own)), map[string]string{"citext": "ext", "short_citext": "ext", "hstore": "ext", "ltree": "ext"}; !maps.Equal(got, want) {
				t.Errorf("these name a schema: %v, not %v", got, want)
			}
		})
		for where, path := range map[string]string{"the built-in names first": "theirs, ext, public", "the built-in names last": "theirs, ext, public, pg_catalog"} {
			t.Run(where, func(t *testing.T) {
				enginetest.ExecCommitted(t, first, "ALTER DATABASE equal_db SET search_path = "+path)
				db := openDB(t, own)
				if got := named(t, db); len(got) > 0 {
					t.Errorf("with extensions alone: %v", got)
				}
				bare(t, db, nil)
				lefts := []string{"text", "varchar", "bpchar", "name", "int4", "int8", "numeric", "float8", "oid", "regclass", "inet", "cidr", "jsonb", "uuid", "bytea", "int4range", "nummultirange", "text[]", "varchar[]", "int4[]", "numeric[]", "float8[]",
					"anyelement", "anyarray", "anynonarray", "anyenum", "anyrange", "anycompatible", "anycompatiblearray", "anycompatiblenonarray", "ext.citext", "ext.citext[]", "ext.hstore", "ext.ltree",
					"ours.mood", "ours.mood[]", "ours.mood_range", "ours.short", "ours.short[]", "ours.shorter", "ours.short_citext", "theirs.odd", "theirs.odd[]", "theirs.worded", "theirs.mood"}
				count := 0
				for name, want := range map[string]int{"text": len(equalColumns), "regclass": 1} {
					if !strings.Contains(path, "pg_catalog") {
						want = 0
					}
					enginetest.ExecCommitted(t, first, "CREATE DOMAIN theirs."+name+" AS pg_catalog."+name)
					if got := named(t, db); len(got) != want {
						t.Errorf("with another type named %s, %d columns name a schema, not %d: %v", name, len(got), want, got)
					}
					enginetest.ExecCommitted(t, first, "DROP DOMAIN theirs."+name)
				}
				for _, left := range lefts {
					for _, right := range []string{left, "text", "regclass", "anyarray"} {
						for _, cast := range []string{"", "text", "varchar", "cidr", "regclass", "text[]", "ours.mood", "int4range", "ext.citext"} {
							if cast != "" && (left != "theirs.odd" || right != left) {
								continue
							}
							made := []string{fmt.Sprintf("CREATE FUNCTION theirs.same(%s, %s) RETURNS boolean IMMUTABLE LANGUAGE sql AS 'SELECT true'", left, right),
								fmt.Sprintf("CREATE OPERATOR theirs.= (LEFTARG = %s, RIGHTARG = %s, FUNCTION = theirs.same)", left, right)}
							drop := []string{fmt.Sprintf("DROP OPERATOR IF EXISTS theirs.= (%s, %s)", left, right), "DROP FUNCTION IF EXISTS theirs.same"}
							if cast != "" {
								made = append(made, "CREATE FUNCTION theirs.odd_of("+cast+") RETURNS theirs.odd IMMUTABLE LANGUAGE sql AS 'SELECT ROW(NULL)::theirs.odd'",
									"CREATE CAST ("+cast+" AS theirs.odd) WITH FUNCTION theirs.odd_of("+cast+") AS IMPLICIT")
								drop = append(drop, "DROP CAST IF EXISTS ("+cast+" AS theirs.odd)", "DROP FUNCTION IF EXISTS theirs.odd_of")
							}
							enginetest.ExecCommitted(t, first, made...)
							t.Run(strings.TrimSpace(left+" and "+right+" "+cast), func(t *testing.T) {
								with := named(t, db)
								count += len(with)
								// PostGIS has text cast to a geometry so.
								if !strings.ContainsAny(cast, "4.[") && cast != "" && len(with) > 0 {
									t.Errorf("a type that %s is cast to has these name a schema: %v", cast, with)
								}
								bare(t, db, with)
							})
							enginetest.ExecCommitted(t, first, drop...)
						}
					}
				}
				t.Logf("%d conditions name a schema", count)
			})
		}
	})
}
