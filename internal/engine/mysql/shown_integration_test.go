package mysql

import (
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestShownValues writes each value back by the text a result shows of it, and finds it by that text.
func TestShownValues(t *testing.T) {
	const mysqlOnly, vectors, mysqlVectors = "MySQL", "vectors", "vectors of MySQL"
	tests := map[string]struct {
		declared, value string
		// exact is the value in full, where its text is not.
		exact string
		shown string
		on    string
		// unkeyed is a type no key holds.
		unkeyed bool
	}{
		"a float past six digits":       {declared: "float", value: "123456.789", exact: "v + 0E0", shown: "123456.79"},
		"a float of a fraction":         {declared: "float", value: "0.1", exact: "v + 0E0", shown: "0.1"},
		"a float of a whole":            {declared: "float", value: "16777216", exact: "v + 0E0", shown: "16777216"},
		"a small float":                 {declared: "float", value: "1.1754944e-38", exact: "v + 0E0", shown: "1.1754944e-38"},
		"a float with decimals":         {declared: "float(7,3)", value: "1234.567", exact: "v + 0E0", shown: "1234.567"},
		"the year 0":                    {declared: "year", value: "0", shown: "0000"},
		"a year":                        {declared: "year", value: "2026", shown: "2026"},
		"a JSON object":                 {declared: "json", value: `'{"b": 1.0, "a": [1, null]}'`, shown: `{"a": [1, null], "b": 1.0}`, on: mysqlOnly, unkeyed: true},
		"a JSON string":                 {declared: "json", value: `'"null"'`, shown: `"null"`, on: mysqlOnly, unkeyed: true},
		"a JSON number":                 {declared: "json", value: "'18446744073709551615'", shown: "18446744073709551615", on: mysqlOnly, unkeyed: true},
		"bits":                          {declared: "bit(8)", value: "0xff", exact: "v + 0", shown: `\xff`},
		"bytes that are no text":        {declared: "varbinary(4)", value: "0x00ff", shown: `\x00ff`},
		"bytes that are text":           {declared: "varbinary(4)", value: "'ab'", shown: `\x6162`},
		"a point":                       {declared: "point", value: "ST_GeomFromText('POINT(1.5 -2)')", shown: `\x000000000101000000000000000000f83f00000000000000c0`, unkeyed: true},
		"a polygon":                     {declared: "polygon", value: "ST_GeomFromText('POLYGON((0 0,0 1,1 1,0 0))')", unkeyed: true},
		"a vector":                      {declared: "vector(2)", value: "VEC_FromText('[1,2.5]')", shown: `\x0000803f00002040`, on: vectors, unkeyed: true},
		"a vector of MySQL 9":           {declared: "vector(2)", value: "STRING_TO_VECTOR('[1,2.5]')", shown: `\x0000803f00002040`, on: mysqlVectors, unkeyed: true},
		"a text past the sort's memory": {declared: "longtext", value: "REPEAT('a', 300000)", unkeyed: true},
		"text in letters of a case":     {declared: "varchar(4) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin", value: "'aB'", shown: "aB"},
	}
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			db := open(t, server.env, false)
			ctx := t.Context()
			const schema, table = "dbselect", "shown_values"
			do := func(t *testing.T, statements ...string) {
				t.Helper()
				for _, statement := range statements {
					if _, err := db.db.ExecContext(ctx, statement); err != nil {
						t.Fatalf("%s: %v", statement, err)
					}
				}
			}
			t.Cleanup(func() { _, _ = db.db.Exec("DROP TABLE IF EXISTS " + table) })
			for about, tt := range tests {
				t.Run(about, func(t *testing.T) {
					if tt.on == mysqlOnly && db.mariaDB() || tt.on == mysqlVectors && (db.mariaDB() || !strings.HasPrefix(db.info.ServerVersion, "9")) || tt.on == vectors && !strings.HasPrefix(db.info.ServerVersion, "11.8") {
						t.Skip("the server has no such type")
					}
					exact := tt.exact
					if exact == "" {
						exact = "HEX(CAST(v AS BINARY))"
					}
					if db.mariaDB() && tt.unkeyed {
						exact = "HEX(v)"
					}
					holds := func(t *testing.T, where string) string {
						t.Helper()
						var out sql.NullString
						if err := db.db.QueryRowContext(ctx, "SELECT "+exact+" FROM "+table+" WHERE "+where).Scan(&out); err != nil {
							t.Fatal(err)
						}
						return out.String
					}
					do(t, "DROP TABLE IF EXISTS "+table, "CREATE TABLE "+table+" (id int PRIMARY KEY, v "+tt.declared+")", "INSERT INTO "+table+" VALUES (1, "+tt.value+")")
					want := holds(t, "id = 1")
					rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: table, Limit: 10})
					if err != nil {
						t.Fatal(err)
					}
					v := rows.GetRows()[0].GetCells()[1]
					if tt.shown != "" && v.GetText() != tt.shown {
						t.Errorf("shown as %q, want %q", v.GetText(), tt.shown)
					}

					values, _, err := db.DistinctValues(ctx, schema, table, "v", 10)
					if err != nil || len(values) != 1 || values[0].GetValue().GetText() != v.GetText() {
						t.Errorf("distinct values %v, err = %v, want %q", values, err, v.GetText())
					}
					for what, f := range map[string]*dbselectv1.ColumnFilter{
						"equals":    dbselectv1.ColumnFilter_builder{Column: new("v"), Equals: new(v.GetText())}.Build(),
						"is one of": dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: []string{v.GetText()}}.Build()}.Build(),
					} {
						if n, err := db.Count(ctx, schema, table, []*dbselectv1.ColumnFilter{f}, ""); err != nil || n != 1 {
							t.Errorf("%s %q finds %d, err = %v", what, v.GetText(), n, err)
						}
					}

					if _, _, err := commit(ctx, db, schema, table, engine.Changes{Inserts: []*dbselectv1.NewRow{
						dbselectv1.NewRow_builder{Values: []*dbselectv1.CellChange{change("id", cell("2")), change("v", v)}}.Build(),
					}}); err != nil {
						t.Errorf("inserted: %v", err)
					} else if got := holds(t, "id = 2"); got != want {
						t.Errorf("inserted as %s, was %s", got, want)
					}
					imported, err := db.BeginImport(ctx, schema, table, []string{"id", "v"})
					if err != nil {
						t.Fatal(err)
					}
					if err = imported.Insert(ctx, []*dbselectv1.Row{dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell("3"), v}}.Build()}); err == nil {
						err = imported.Commit(ctx)
					}
					imported.Rollback()
					if err != nil {
						t.Errorf("imported: %v", err)
					} else if got := holds(t, "id = 3"); got != want {
						t.Errorf("imported as %s, was %s", got, want)
					}

					if tt.unkeyed {
						return
					}
					do(t, "DROP TABLE "+table, "CREATE TABLE "+table+" (v "+tt.declared+" PRIMARY KEY, n int)", "INSERT INTO "+table+" VALUES ("+tt.value+", 1)")
					byKey := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{v}}.Build()
					if _, shown, err := commit(ctx, db, schema, table, engine.Changes{Updates: []*dbselectv1.RowUpdate{
						dbselectv1.RowUpdate_builder{Key: byKey, Changes: []*dbselectv1.CellChange{change("n", cell("2"))}}.Build(),
					}}); err != nil {
						t.Errorf("found by its key: %s %v", shown, err)
					}
				})
			}

			t.Run("letters of two cases", func(t *testing.T) {
				do(t, "DROP TABLE IF EXISTS "+table, "CREATE TABLE "+table+" (v varchar(4) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin)", "INSERT INTO "+table+" VALUES ('a'), ('a'), ('A')")
				values, _, err := db.DistinctValues(ctx, schema, table, "v", 10)
				if err != nil || len(values) != 2 || values[0].GetCount() != 2 {
					t.Errorf("distinct values %v, err = %v, want a twice and A", values, err)
				}
			})
			t.Run("dates with a zero", func(t *testing.T) {
				do(t, "DROP TABLE IF EXISTS "+table)
				conn, err := db.db.Conn(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				for _, statement := range []string{
					"SET SESSION sql_mode = ''",
					"CREATE TABLE " + table + " (v date PRIMARY KEY, n int)",
					"INSERT INTO " + table + " VALUES ('0000-00-00', 1), ('2026-00-00', 1), ('2026-02-00', 1), ('2026-02-01', 1)",
					"SET SESSION sql_mode = DEFAULT",
				} {
					if _, err := conn.ExecContext(ctx, statement); err != nil {
						t.Fatalf("%s: %v", statement, err)
					}
				}
				for _, date := range []string{"0000-00-00", "2026-00-00", "2026-02-00", "2026-02-01"} {
					f := dbselectv1.ColumnFilter_builder{Column: new("v"), In: dbselectv1.ValueSet_builder{Values: []string{date}}.Build()}.Build()
					rows, _, err := db.Rows(ctx, engine.RowsParams{Schema: schema, Name: table, Limit: 10, Filters: []*dbselectv1.ColumnFilter{f}})
					if err != nil || len(rows.GetRows()) != 1 || rows.GetRows()[0].GetCells()[0].GetText() != date {
						t.Errorf("is one of %s finds %v, err = %v", date, rows.GetRows(), err)
					}
					byKey := dbselectv1.RowKey_builder{Cells: []*dbselectv1.Cell{cell(date)}}.Build()
					if _, shown, err := commit(ctx, db, schema, table, engine.Changes{Updates: []*dbselectv1.RowUpdate{
						dbselectv1.RowUpdate_builder{Key: byKey, Changes: []*dbselectv1.CellChange{change("n", cell("2"))}}.Build(),
					}}); err != nil {
						t.Errorf("found by its key: %s %v", shown, err)
					}
				}
				var n int
				if err := db.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE n = 2").Scan(&n); err != nil || n != 4 {
					t.Errorf("%d rows are changed by their keys, want 4, err = %v", n, err)
				}
			})
			t.Run("years in a file", func(t *testing.T) {
				do(t, "DROP TABLE IF EXISTS "+table, "CREATE TABLE "+table+" (v year)")
				imported, err := db.BeginImport(ctx, schema, table, []string{"v"})
				if err != nil {
					t.Fatal(err)
				}
				var rows []*dbselectv1.Row
				for _, text := range []string{"0", "00", "0000", "26", "1999"} {
					rows = append(rows, dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(text)}}.Build())
				}
				if err := imported.Insert(ctx, rows); err != nil {
					t.Fatal(err)
				}
				if err := imported.Commit(ctx); err != nil {
					t.Fatal(err)
				}
				var got string
				if err := db.db.QueryRowContext(ctx, "SELECT GROUP_CONCAT(v ORDER BY v) FROM "+table).Scan(&got); err != nil || got != "0000,0000,1999,2000,2026" {
					t.Errorf("years %s, err = %v", got, err)
				}
			})
		})
	}
}

// A comment is written in the statement, which no parameter may stand in, and a backslash in it is the comment's own.
func TestBackslashComments(t *testing.T) {
	const schema, table, comment = "dbselect", "backslash_comments", `C:\new's \`
	for name, server := range servers {
		for about, mode := range map[string]string{"a backslash escapes": "STRICT_ALL_TABLES", "a backslash is itself": "STRICT_ALL_TABLES,NO_BACKSLASH_ESCAPES"} {
			t.Run(name+"/"+about, func(t *testing.T) {
				server.ends(t)
				plain := open(t, server.env, false)
				ctx := t.Context()
				db := openMode(t, server.env, mode)
				t.Cleanup(func() { _, _ = plain.db.Exec("DROP TABLE IF EXISTS " + table) })
				for _, sql := range []string{"DROP TABLE IF EXISTS " + table, "CREATE TABLE " + table + " (id int PRIMARY KEY, v varchar(9) NOT NULL)"} {
					if _, err := plain.db.ExecContext(ctx, sql); err != nil {
						t.Fatal(err)
					}
				}
				stmts, err := db.(engine.TableAlterer).PlanAlter(ctx, schema, table, []*dbselectv1.TableChange{
					dbselectv1.TableChange_builder{SetComment: new(comment)}.Build(),
					dbselectv1.TableChange_builder{SetColumnComment: dbselectv1.ColumnComment_builder{Name: new("v"), Comment: new(comment)}.Build()}.Build(),
				})
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.(engine.DDLApplier).ApplyDDL(ctx, stmts); err != nil {
					t.Fatal(err)
				}
				r, err := plain.Relation(ctx, schema, table)
				if err != nil {
					t.Fatal(err)
				}
				if r.GetComment() != comment || r.GetColumns()[1].GetComment() != comment {
					t.Errorf("the table's comment is %q and its column's %q, want %q", r.GetComment(), r.GetColumns()[1].GetComment(), comment)
				}
			})
		}
	}
}

// openMode opens a server whose sessions begin with a sql_mode.
func openMode(t *testing.T, env, mode string) engine.DB {
	t.Helper()
	raw := os.Getenv(env)
	if raw == "" {
		t.Skipf("%s is not set", env)
	}
	return openModeAt(t, raw, mode)
}

func openModeAt(t *testing.T, raw, mode string) engine.DB {
	t.Helper()
	db, err := Driver{}.open(t.Context(), engine.Params{URL: raw, PoolSize: 2, ConnectTimeout: 10 * time.Second}, "SET SESSION sql_mode = '"+mode+"'")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}
