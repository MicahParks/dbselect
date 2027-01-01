package mysql

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// A session's sql_mode says whether a backslash escapes, whether "…" is a string or a name, and on MariaDB whether [x] is
// a name. SQL read by other rules hides a write inside what looks like a string.
func TestSQLModes(t *testing.T) {
	const drop = "DROP TABLE IF EXISTS rare_modes"
	modes := map[string]struct {
		mode string
		// writes hides its INTO, by the default rules, and reads holds a word of writes in a string or a name.
		writes, reads string
		mariadb       bool
	}{
		"a backslash is itself": {mode: "NO_BACKSLASH_ESCAPES", writes: `SELECT 'a\' INTO @rare -- '`, reads: `SELECT '\' AS a, 'DELETE' AS b`},
		"double quotes are a name's": {
			mode: "ANSI_QUOTES", writes: `SELECT 1 AS "x\" INTO @rare -- "`, reads: `SELECT 1 AS "x\", 2 AS "DELETE"`,
		},
		"brackets are a name's": {mode: "MSSQL", writes: `SELECT 1 AS [it's] INTO @rare -- '`, reads: `SELECT 1 AS [DELETE]`, mariadb: true},
	}
	for name, server := range servers {
		for about, tt := range modes {
			if tt.mariadb && server.want != dbselectv1.Engine_ENGINE_MARIADB {
				continue
			}
			t.Run(name+"/"+about, func(t *testing.T) {
				raw := os.Getenv(server.env)
				if raw == "" {
					t.Skipf("%s is not set", server.env)
				}
				ctx := t.Context()
				set := "SET SESSION sql_mode = '" + tt.mode + "'"
				moded, err := Driver{}.open(ctx, engine.Params{URL: raw, PoolSize: 2, ConnectTimeout: 10 * time.Second}, set)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(moded.Close)
				plain := open(t, server.env, false)
				if got := moded.(engine.ManyRunner); got.OnlyReads(tt.writes) || !got.OnlyReads(tt.reads) {
					t.Errorf("OnlyReads: %v of a write, %v of a read", got.OnlyReads(tt.writes), got.OnlyReads(tt.reads))
				}

				asked := func(console engine.Console, sql string) int {
					t.Helper()
					var events events
					err := console.Execute(ctx, engine.ExecParams{SQL: sql, MaxRows: 10, ConfirmWrites: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
						events = append(events, e)
						return nil
					})
					var refusal *engine.WritesNeedConfirming
					if errors.As(err, &refusal) {
						return len(refusal.Statements)
					}
					if err != nil || strings.Contains(events.kinds(), "failed") {
						t.Fatalf("%s: %v %v", sql, events, err)
					}
					return 0
				}
				for which, db := range map[string]engine.DB{"the server's mode": moded, "the tab's mode": plain.wrap()} {
					console, err := db.Console(ctx)
					if err != nil {
						t.Fatal(err)
					}
					defer console.Close()
					if which == "the tab's mode" {
						if n := asked(console, set+"; "+tt.writes); n != 1 {
							t.Errorf("%s set in the same run: asked of %d statements, want 1", which, n)
						}
						asked(console, set)
					}
					if n := asked(console, tt.writes); n != 1 {
						t.Errorf("%s: asked of %d statements that write, want 1", which, n)
					}
					if n := asked(console, tt.reads); n != 0 {
						t.Errorf("%s: asked of %d statements that read, want none", which, n)
					}
				}

				var failed string
				if err := engine.Run(ctx, moded, engine.ExecParams{SQL: tt.writes, MaxRows: 10, ReadOnly: true}, func(e *dbselectv1.ExecuteQueryResponse) error {
					failed += e.GetFailed().GetError().GetMessage()
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				if failed != errInto.Error() {
					t.Errorf("a read-only query that writes: %q", failed)
				}
			})
		}
		t.Run(name+"/a script's backslashes", func(t *testing.T) {
			db := open(t, server.env, false)
			enginetest.Exec(t, db.wrap(), drop, "CREATE TABLE rare_modes (id INT PRIMARY KEY, v VARCHAR(20))")
			defer enginetest.Exec(t, db.wrap(), drop)
			console, err := db.Console(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer console.Close()
			runOn(t, console, engine.ExecParams{SQL: "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES'"})
			runOn(t, console, engine.ExecParams{SQL: `INSERT INTO rare_modes VALUES (1, 'C:\'); INSERT INTO rare_modes VALUES (2, 'D:\')`})
			var got string
			if err := db.db.QueryRowContext(t.Context(), "SELECT GROUP_CONCAT(v ORDER BY id) FROM rare_modes").Scan(&got); err != nil || got != `C:\,D:\` {
				t.Errorf("the table holds %q, %v", got, err)
			}
		})
	}
}

// A script that sets its session's sql_mode is divided by it from there on, whether its words tell the mode or the server
// does once it is set, and a mysql dump's /*! comments run as they do in the mysql client.
func TestModesSetMidway(t *testing.T) {
	const drop = "DROP TABLE IF EXISTS rare_midway"
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			db := open(t, server.env, false)
			defer enginetest.Exec(t, db.wrap(), drop)
			for script, want := range map[string]string{
				`SET sql_mode = 'NO_BACKSLASH_ESCAPES'; INSERT INTO rare_midway VALUES (1, 'C:\'), (2, 'a;b'); INSERT INTO rare_midway VALUES (3, 'D:\')`:                                                `C:\,a;b,D:\`,
				`SET @m = 'NO_BACKSLASH_ESCAPES'; SET sql_mode = @m; INSERT INTO rare_midway VALUES (1, 'C:\'), (2, 'a;b'); INSERT INTO rare_midway VALUES (3, 'D:\')`:                                   `C:\,a;b,D:\`,
				`/*!40101 SET sql_mode = 'NO_BACKSLASH_ESCAPES' */; INSERT INTO rare_midway VALUES (1, 'C:\'), (2, 'a;b'); /*!40101 SET sql_mode = '' */; INSERT INTO rare_midway VALUES (3, 'it\'s; ')`: `C:\,a;b,it's; `,
				"SET @o = @@sql_mode; SET sql_mode = 'ANSI_QUOTES,NO_BACKSLASH_ESCAPES'; INSERT INTO \"rare_midway\" VALUES (1, 'C:\\');\nDELIMITER //\n" +
					"SET sql_mode = @o// INSERT INTO rare_midway VALUES (2, \"it\\\"s; \")//\nDELIMITER ;\nINSERT INTO rare_midway VALUES (3, 'x')": `C:\,it"s; ,x`,
				`/*!999999 DROP TABLE rare_midway */; /*!40000 INSERT INTO rare_midway VALUES (1, 'by a comment') */`: `by a comment`,
			} {
				enginetest.Exec(t, db.wrap(), drop, "CREATE TABLE rare_midway (id INT PRIMARY KEY, v VARCHAR(20))")
				console, err := db.Console(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				events := runOn(t, console, engine.ExecParams{SQL: script, MaxRows: 10})
				console.Close()
				var got string
				if err := db.db.QueryRowContext(t.Context(), "SELECT GROUP_CONCAT(v ORDER BY id) FROM rare_midway").Scan(&got); err != nil || got != want {
					t.Errorf("%s\nthe table holds %q, %v, want %q\n%v", script, got, err, want, events)
				}
			}
		})
	}
}
