package postgres

import (
	"context"
	"errors"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// With standard_conforming_strings off, which PostgreSQL takes up to 18, a backslash escapes in '…'. SQL read without
// that takes what follows such a string, a write too, for a part of it.
func TestBackslashStrings(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := openDB(t, url)
		if strings.HasPrefix(db.Info().ServerVersion, "19") {
			t.Skip("the setting is gone")
		}
		console, err := db.Console(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer console.Close()
		// asked is how many statements the customer is asked about, and read the last value of a run that is not.
		ask := true
		run := func(sql string) (asked int, read string) {
			t.Helper()
			err := console.Execute(t.Context(), engine.ExecParams{SQL: sql, MaxRows: 10, ConfirmWrites: ask, CountAll: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
				if e.GetFailed() != nil {
					t.Errorf("%s: %v", sql, e.GetFailed())
				}
				for _, row := range e.GetRows().GetRows() {
					read = row.GetCells()[0].GetText()
				}
				return nil
			})
			var refusal *engine.WritesNeedConfirming
			if errors.As(err, &refusal) {
				return len(refusal.Statements), ""
			}
			if err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
			return 0, read
		}
		const off, on = "SET standard_conforming_strings = off", "SET standard_conforming_strings = on"
		for _, writes := range []string{
			`WITH a AS (SELECT 'it\'s' AS v), made AS (INSERT INTO nowhere VALUES (1)) SELECT * FROM a`,
			`SELECT 'it\'s' AS v; DELETE FROM nowhere`,
		} {
			for _, set := range []string{off, "SELECT set_config('standard_conforming_strings', 'off', false)"} {
				if n, _ := run(set + "; " + writes); n != 1 {
					t.Errorf("asked of %d statements of a run that sets how it is read, want 1: %s; %s", n, set, writes)
				}
			}
			run(off)
			if n, _ := run(writes); n != 1 {
				t.Errorf("asked of %d statements, want 1: %s", n, writes)
			}
			run(on)
		}
		run(off)
		if n, read := run(`SELECT 'it\'s; DELETE'`); n != 0 || read != "it's; DELETE" {
			t.Errorf("a string with an escaped quote: asked of %d statements, read %q", n, read)
		}
		run(on)
		if n, read := run(`SELECT 'C:\' || ' DELETE'`); n != 0 || read != `C:\ DELETE` {
			t.Errorf("a string that ends in a backslash: asked of %d statements, read %q", n, read)
		}
		// A run is divided by what it sets itself, told by its words or by the server once it is set.
		ask = false
		for script, want := range map[string]string{
			off + `; SELECT 'it\'s; ' || 'read'; ` + on + `; SELECT 'C:\'`:                                           `C:\`,
			off + `; SELECT 'it\'s; ' || 'read'`:                                                                     "it's; read",
			`SELECT set_config('standard_conforming_strings', 'off', false); SELECT 'it\'s; ' || 'read'`:             "it's; read",
			`BEGIN; SET LOCAL standard_conforming_strings = off; SELECT 'it\'s; '; COMMIT; SELECT 'C:\' || '; read'`: `C:\; read`,
			off + `; RESET ALL; SELECT 'C:\' || '; read'`:                                                            `C:\; read`,
		} {
			if _, read := run(script); read != want {
				t.Errorf("%s: read %q, want %q", script, read, want)
			}
			run(on)
		}
	})
}

// A database may have the setting of its own, which a run on many databases and the count of a query's placeholders
// go by too.
func TestBackslashStringsOfDatabase(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		admin := openDB(t, url)
		if strings.HasPrefix(admin.Info().ServerVersion, "19") {
			t.Skip("the setting is gone")
		}
		const name, drop = "dbselect_backslashes", "DROP DATABASE IF EXISTS dbselect_backslashes WITH (FORCE)"
		enginetest.Exec(t, admin.wrap(), drop, "CREATE DATABASE "+name, "ALTER DATABASE "+name+" SET standard_conforming_strings = off")
		t.Cleanup(func() { enginetest.Exec(t, admin.wrap(), drop) })
		db := enginetest.OpenURL(t, Driver{}, enginetest.Database(t, url, name)).(*PostgreSQL)
		for sql, reads := range map[string]bool{
			`SELECT 'it\'s; DELETE'`: true,
			`WITH a AS (SELECT 'it\'s' AS v), made AS (DELETE FROM nowhere RETURNING 1) SELECT * FROM a -- '`: false,
		} {
			if got := db.OnlyReads(sql); got != reads {
				t.Errorf("OnlyReads(%s) = %v", sql, got)
			}
		}
		if got := engine.Placeholders(`SELECT 'it\'s :a', :b`, db.ParameterSyntax()); len(got) != 1 || got[0].Name != "b" {
			t.Errorf("the placeholders are %v", got)
		}
	})
}

// A comment is written in the statement, which no parameter may stand in, and a backslash in it is the comment's own.
func TestBackslashComments(t *testing.T) {
	const comment, table = `C:\new's \`, "backslash_comments"
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		plain := openDB(t, url)
		if strings.HasPrefix(plain.Info().ServerVersion, "19") {
			t.Skip("the setting is gone")
		}
		ctx := t.Context()
		for _, setting := range []string{"on", "off"} {
			separator := "?"
			if strings.Contains(url, "?") {
				separator = "&"
			}
			db := openDB(t, url+separator+"standard_conforming_strings="+setting)
			name := table + "_" + setting
			for _, sql := range []string{"DROP TABLE IF EXISTS " + name, "CREATE TABLE " + name + " (id int PRIMARY KEY)"} {
				if _, err := db.pool.Exec(ctx, sql); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _, _ = plain.pool.Exec(context.WithoutCancel(ctx), "DROP TABLE IF EXISTS "+name) })
			stmts, err := db.PlanAlter(ctx, "public", name, []*dbselectv1.TableChange{
				dbselectv1.TableChange_builder{SetComment: new(comment)}.Build(),
				dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: new("id"), Comment: new(comment)}.Build()}.Build(),
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.ApplyDDL(ctx, stmts); err != nil {
				t.Fatalf("%s: %v", setting, err)
			}
			r, err := plain.Relation(ctx, "public", name)
			if err != nil {
				t.Fatal(err)
			}
			if r.GetComment() != comment || r.GetColumns()[0].GetComment() != comment {
				t.Errorf("%s: the table's comment is %q and its column's %q, want %q", setting, r.GetComment(), r.GetColumns()[0].GetComment(), comment)
			}
		}
	})
}

// A session may come to read a script in another way by what the script's text does not tell. A write that only that
// reading holds is one that the customer was not asked about, and is not run.
func TestBackslashStringsUnasked(t *testing.T) {
	eachServer(t, func(t *testing.T, url string) {
		sessionless(t, url)
		db := openDB(t, url)
		if strings.HasPrefix(db.Info().ServerVersion, "19") {
			t.Skip("the setting is gone")
		}
		ctx := t.Context()
		do := func(sql string) {
			t.Helper()
			if _, err := db.pool.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
		const off, on = `SET standard_conforming_strings = off`, `SET standard_conforming_strings = on`
		const hidden = `SELECT 'a\'; SELECT '; DELETE FROM unasked; --'`
		do(`CREATE OR REPLACE FUNCTION unasked_mode() RETURNS text LANGUAGE sql AS $$ SELECT set_config('standard_' || 'conforming_strings', 'off', false) $$`)
		defer do(`DROP TABLE IF EXISTS unasked; DROP FUNCTION unasked_mode`)
		for name, runs := range map[string][]string{
			"by a function":      {`SELECT unasked_mode(); ` + hidden},
			"by a name in parts": {`SELECT set_config('standard_' || 'conforming_strings', 'off', false); ` + hidden},
			"by a DO block":      {`DO $$ BEGIN PERFORM set_config('standard_' || 'conforming_strings', 'off', false); END $$; ` + hidden},
			"by an escaped name": {`SET U&"standard\005fconforming_strings" = off; ` + hidden},
			"by a rollback":      {off, `BEGIN`, on, `ROLLBACK; ` + hidden},
			"by a rollback to":   {off, `BEGIN`, `SAVEPOINT a; ` + on, `ROLLBACK TO a; ` + hidden},
			"by a commit":        {off, `BEGIN; SET LOCAL standard_conforming_strings = on`, `COMMIT; ` + hidden},
		} {
			t.Run(name, func(t *testing.T) {
				do(`DROP TABLE IF EXISTS unasked; CREATE TABLE unasked AS SELECT 1 AS a`)
				console, err := db.Console(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer console.Close()
				for what, p := range map[string]engine.ExecParams{
					"every write": {ConfirmWrites: true}, "a write with no WHERE": {ConfirmNoWhere: true}, "the writes it shows": {Agreed: engine.Asked{Writes: true, NoWhere: true}},
				} {
					for i, sql := range runs {
						if i == len(runs)-1 && p.Agreed.Writes {
							sql = `INSERT INTO unasked SELECT 1 WHERE false; ` + sql
						}
						p.SQL, p.MaxRows = sql, 10
						err = console.Execute(ctx, p, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
					}
					var asked *engine.WritesNeedConfirming
					if !errors.As(err, &asked) && (err == nil || !strings.Contains(err.Error(), "DELETE FROM unasked")) {
						t.Errorf("who confirms %s is not told of one, err = %v", what, err)
					}
					var left int
					if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM public.unasked`).Scan(&left); err != nil || left != 1 {
						t.Errorf("%d rows are left to who confirms %s, want 1, err = %v", left, what, err)
					}
					_ = console.Execute(ctx, engine.ExecParams{SQL: "ROLLBACK; " + on, MaxRows: 1}, func(*dbselectv1.ExecuteQueryResponse) error { return nil })
				}
			})
		}
		t.Run("a read", func(t *testing.T) {
			console, err := db.Console(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			ran := 0
			if err := console.Execute(ctx, engine.ExecParams{SQL: `SELECT unasked_mode(); SELECT 'it\'s; 1'; SELECT 2`, MaxRows: 10, ConfirmWrites: true, ConfirmNoWhere: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
				ran += len(e.GetRows().GetRows())
				return nil
			}); err != nil || ran != 3 {
				t.Errorf("%d statements ran, want 3, err = %v", ran, err)
			}
		})
	})
}
