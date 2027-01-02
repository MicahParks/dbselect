package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const cockroachPartsSQL = `
SELECT c.relname || ' ' || con.conname || ' ' || pg_catalog.pg_get_constraintdef(con.oid) || COALESCE(' ' || pg_catalog.obj_description(con.oid, 'pg_constraint'), '')
FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class c ON c.oid = con.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'crswap' AND con.contype <> 'n'
UNION ALL
SELECT x.relname || ' ' || pg_catalog.pg_get_indexdef(x.oid) || COALESCE(' ' || pg_catalog.obj_description(x.oid, 'pg_class'), '')
FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class x ON x.oid = i.indexrelid JOIN pg_catalog.pg_class c ON c.oid = i.indrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'crswap' AND NOT i.indisprimary
ORDER BY 1`

// TestCockroachReplaces changes a key, a check, a foreign key, and an index, each once as the rows allow and once as they
// refuse, which must leave all that was there. It runs beside no other test, since CockroachDB refuses a schema made in a
// database as another is.
func TestCockroachReplaces(t *testing.T) {
	raw, ok := cockroachServers(t)["insecure"]
	if !ok {
		t.Skip("the insecure server is not set")
	}
	db := cockroachOpen(t, raw)
	run := func(t *testing.T, statements ...string) {
		t.Helper()
		for _, sql := range statements {
			if _, err := db.pool.Exec(t.Context(), sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	read := func(t *testing.T) []string {
		t.Helper()
		rows, err := db.pool.Query(t.Context(), cockroachPartsSQL)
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
		return out
	}
	drop := "DROP SCHEMA IF EXISTS crswap CASCADE"
	t.Cleanup(func() {
		if _, err := db.pool.Exec(context.Background(), drop); err != nil {
			t.Error(err)
		}
	})
	setup := []string{drop, "CREATE SCHEMA crswap",
		"CREATE TABLE crswap.t (id INT8 PRIMARY KEY, a INT8 NOT NULL, b INT8 NOT NULL, CONSTRAINT c CHECK (a > 0), CONSTRAINT u UNIQUE (a), INDEX i (b))",
		"CREATE TABLE crswap.r (x INT8 PRIMARY KEY, CONSTRAINT fk FOREIGN KEY (x) REFERENCES crswap.t (a))",
		"INSERT INTO crswap.t VALUES (1, 1, 1), (2, 2, 1)", "INSERT INTO crswap.r VALUES (2)",
		"COMMENT ON CONSTRAINT c ON crswap.t IS 'the check'", "COMMENT ON INDEX crswap.t@i IS 'the index'",
	}
	primary, unique := dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE
	check, foreign := dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK, dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY
	dropped := func(name string, kind dbselectv1.ConstraintKind) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(name), Kind: kind.Enum()}.Build()}.Build()
	}
	added := func(name string, kind dbselectv1.ConstraintKind, c dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
		c.Name, c.Kind = new(name), kind.Enum()
		return dbselectv1.TableChange_builder{AddConstraint: c.Build()}.Build()
	}
	index := func(name string, unique bool, columns ...string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new(name), Columns: columns, Unique: new(unique)}.Build()}.Build()
	}
	noIndex := dbselectv1.TableChange_builder{DropIndex: new("i")}.Build()
	condition := func(text string) dbselectv1.ConstraintSpec_builder {
		return dbselectv1.ConstraintSpec_builder{Check: new(text)}
	}
	on := func(columns ...string) dbselectv1.ConstraintSpec_builder {
		return dbselectv1.ConstraintSpec_builder{Columns: columns}
	}
	to := func(column string) dbselectv1.ConstraintSpec_builder {
		return dbselectv1.ConstraintSpec_builder{Columns: []string{"x"}, ReferencedSchema: new("crswap"), ReferencedTable: new("t"), ReferencedColumns: []string{column}, OnDelete: new("CASCADE")}
	}
	column := dbselectv1.TableChange_builder{AddColumn: dbselectv1.ColumnSpec_builder{Name: new("d"), DataType: new("bigint"), Nullable: new(true)}.Build()}.Build()
	renamed := dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: new("b"), NewName: new("e")}.Build()}.Build()
	retyped := dbselectv1.TableChange_builder{AlterColumn: dbselectv1.AlterColumn_builder{Name: new("b"), DataType: new("text")}.Build()}.Build()
	goes := dbselectv1.TableChange_builder{DropColumn: new("b")}.Build()
	refers := func(columns []string, referenced ...string) dbselectv1.ConstraintSpec_builder {
		return dbselectv1.ConstraintSpec_builder{Columns: columns, ReferencedSchema: new("crswap"), ReferencedTable: new("t"), ReferencedColumns: referenced}
	}
	// own is a foreign key of the table to itself.
	own := func(column string) []string {
		return []string{"ALTER TABLE crswap.r DROP CONSTRAINT fk", "ALTER TABLE crswap.t ADD COLUMN x INT8, ADD COLUMN y INT8, ADD COLUMN z INT8 NOT NULL DEFAULT unique_rowid()",
			"ALTER TABLE crswap.t ADD CONSTRAINT own FOREIGN KEY (x) REFERENCES crswap.t (" + column + ")"}
	}
	type change = []*dbselectv1.TableChange
	for name, tt := range map[string]struct {
		given   []string
		table   string
		changes change
		refused bool
		// stays are the changes that stay of one refused.
		stays []uint32
		// says is in the words of one refused.
		says string
		// gains and loses are how the schema differs after it.
		gains, loses []string
	}{
		"a check":                               {changes: change{dropped("c", check), added("c", check, condition("a > -1"))}, loses: []string{"t c CHECK ((a > 0)) the check"}, gains: []string{"t c CHECK ((a > -1)) the check"}},
		"a check, refused":                      {changes: change{dropped("c", check), added("c", check, condition("a > 1"))}, refused: true},
		"a check's new name, refused":           {changes: change{dropped("c", check), added("c2", check, condition("a > 1"))}, refused: true},
		"a key, refused":                        {given: []string{"ALTER TABLE crswap.r DROP CONSTRAINT fk"}, changes: change{dropped("u", unique), added("u", unique, on("b"))}, refused: true},
		"a key others reference":                {changes: change{dropped("u", unique), added("u", unique, on("a", "b"))}, refused: true, says: "Drop the foreign key"},
		"a key that nothing holds":              {given: []string{"ALTER TABLE crswap.r DROP CONSTRAINT fk"}, changes: change{dropped("u", unique), added("u", unique, on("a", "b"))}, loses: []string{"t u UNIQUE (a ASC)", "u CREATE UNIQUE INDEX u ON crswap.t USING btree (a ASC)"}, gains: []string{"t u UNIQUE (a ASC, b ASC)", "u CREATE UNIQUE INDEX u ON crswap.t USING btree (a ASC, b ASC)"}},
		"a primary key":                         {changes: change{dropped("t_pkey", primary), added("t_pkey", primary, on("id", "a"))}, loses: []string{"t t_pkey PRIMARY KEY (id ASC)"}, gains: []string{"t t_pkey PRIMARY KEY (id ASC, a ASC)"}},
		"a primary key, refused":                {changes: change{dropped("t_pkey", primary), added("t_pkey", primary, on("b"))}, refused: true},
		"a primary key others reference":        {given: []string{"ALTER TABLE crswap.r DROP CONSTRAINT fk", "ALTER TABLE crswap.r ADD CONSTRAINT fk FOREIGN KEY (x) REFERENCES crswap.t (id)"}, changes: change{dropped("t_pkey", primary), added("t_pkey", primary, on("a"))}, refused: true},
		"an unnamed key others reference":       {changes: change{dropped("u", unique), added("", unique, on("a", "b"))}, refused: true},
		"an unnamed check":                      {changes: change{dropped("c", check), added("", check, condition("a > -1"))}, loses: []string{"t c CHECK ((a > 0)) the check"}, gains: []string{"t check_a CHECK ((a > -1))"}},
		"an index on a column added":            {changes: change{noIndex, column, index("i", false, "b", "d")}, loses: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC) the index"}, gains: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC, d ASC) the index"}},
		"an index on a column added, refused":   {changes: change{noIndex, column, index("i", true, "b")}, refused: true, stays: []uint32{1}},
		"an index on a column renamed":          {changes: change{noIndex, renamed, index("i", false, "e", "a")}, loses: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC) the index"}, gains: []string{"i CREATE INDEX i ON crswap.t USING btree (e ASC, a ASC) the index"}},
		"an index on a column renamed, refused": {changes: change{noIndex, renamed, index("i", true, "e")}, refused: true, stays: []uint32{1}, loses: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC) the index"}, gains: []string{"i CREATE INDEX i ON crswap.t USING btree (e ASC) the index"}},
		"an index on a column retyped":          {changes: change{noIndex, retyped, index("i", false, "b", "a")}, loses: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC) the index"}, gains: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC, a ASC) the index"}},
		"an index whose column goes":            {changes: change{noIndex, goes, index("i", false, "a")}, loses: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC) the index"}, gains: []string{"i CREATE INDEX i ON crswap.t USING btree (a ASC) the index"}},
		"a key, then the foreign key on it":     {given: own("a"), changes: change{dropped("u", unique), dropped("own", foreign), added("u", unique, on("a", "b")), added("own", foreign, refers([]string{"x", "y"}, "a", "b"))}, refused: true, says: "Drop the foreign key"},
		"a foreign key, then the key it is on": {given: own("a"), changes: change{dropped("own", foreign), dropped("u", unique), added("own", foreign, refers([]string{"x", "y"}, "a", "b")), added("u", unique, on("a", "b"))},
			loses: []string{"t own FOREIGN KEY (x) REFERENCES crswap.t(a)", "t u UNIQUE (a ASC)", "u CREATE UNIQUE INDEX u ON crswap.t USING btree (a ASC)"}, gains: []string{"t own FOREIGN KEY (x, y) REFERENCES crswap.t(a, b)", "t u UNIQUE (a ASC, b ASC)", "u CREATE UNIQUE INDEX u ON crswap.t USING btree (a ASC, b ASC)"}},
		"a foreign key, then the key it is to be on":      {given: own("a"), changes: change{dropped("own", foreign), dropped("u", unique), added("own", foreign, refers([]string{"x"}, "z")), added("u", unique, on("z"))}, refused: true, says: "drop the foreign key"},
		"a primary key and the foreign key on it":         {given: own("id"), changes: change{dropped("own", foreign), dropped("t_pkey", primary), added("own", foreign, refers([]string{"x", "y"}, "id", "b")), added("t_pkey", primary, on("id", "b"))}, refused: true, says: "drop it and apply that first"},
		"a primary key that a wider foreign key leans on": {given: []string{"ALTER TABLE crswap.r ADD COLUMN y INT8", "ALTER TABLE crswap.r ADD CONSTRAINT wide FOREIGN KEY (x, y) REFERENCES crswap.t (id, b)"}, changes: change{dropped("t_pkey", primary), added("t_pkey", primary, on("a"))}, refused: true, says: `"wide"`},
		"a foreign key":                 {table: "r", changes: change{dropped("fk", foreign), added("fk", foreign, to("a"))}, loses: []string{"r fk FOREIGN KEY (x) REFERENCES crswap.t(a)"}, gains: []string{"r fk FOREIGN KEY (x) REFERENCES crswap.t(a) ON DELETE CASCADE"}},
		"a foreign key, refused":        {given: []string{"UPDATE crswap.t SET id = 7 WHERE id = 2"}, table: "r", changes: change{dropped("fk", foreign), added("fk", foreign, to("id"))}, refused: true},
		"an index":                      {changes: change{noIndex, index("i", false, "b", "a")}, loses: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC) the index"}, gains: []string{"i CREATE INDEX i ON crswap.t USING btree (b ASC, a ASC) the index"}},
		"an index, refused":             {changes: change{noIndex, index("i", true, "b")}, refused: true},
		"a check and an index, refused": {changes: change{dropped("c", check), noIndex, added("c", check, condition("a > 1")), index("i", false, "b", "a")}, refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			run(t, slices.Concat(setup, tt.given)...)
			table := tt.table
			if table == "" {
				table = "t"
			}
			before := read(t)
			alterer := db.wrap().(engine.TableAlterer)
			stmts, err := engine.PlanAlterAround(t.Context(), alterer, "crswap", table, tt.changes, nil)
			if err != nil && !tt.refused {
				t.Fatal(err)
			}
			var n int
			if err == nil {
				n, err = alterer.ApplyDDL(t.Context(), stmts)
			}
			plan := strings.Join(engine.Displays(stmts), "\n")
			if (err != nil) != tt.refused {
				t.Fatalf("refused: %v, by\n%s", err, plan)
			}
			if tt.refused {
				if !strings.Contains(err.Error(), tt.says) {
					t.Errorf("refused with %q, which does not say %q", err, tt.says)
				}
				alter := dbselectv1.TableChanges_builder{Name: new(table), Changes: tt.changes}.Build()
				all := []*dbselectv1.SchemaChange{dbselectv1.SchemaChange_builder{AlterTable: alter}.Build()}
				if got := engine.AppliedChanges(all, stmts, n); len(stmts) > 0 && !slices.Equal(got, tt.stays) {
					t.Errorf("%v are said to stay of\n%s", got, plan)
				}
			}
			want := append(slices.DeleteFunc(before, func(s string) bool { return slices.Contains(tt.loses, s) }), tt.gains...)
			slices.Sort(want)
			if got := read(t); !slices.Equal(got, want) {
				t.Errorf("after %v\ngot  %q\nwant %q\nby\n%s", err, got, want, plan)
			}
		})
	}
}
