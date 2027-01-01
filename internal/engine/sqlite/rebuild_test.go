package sqlite

import (
	"database/sql"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
)

func alterColumn(b dbselectv1.AlterColumn_builder) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AlterColumn: b.Build()}.Build()
}

func addConstraint(b dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{AddConstraint: b.Build()}.Build()
}

func dropConstraint(name string, kind dbselectv1.ConstraintKind) *dbselectv1.TableChange {
	return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: proto.String(name), Kind: kind.Enum()}.Build()}.Build()
}

// strings1 reads a query's first column.
func strings1(t *testing.T, db *DB, query string) []string {
	t.Helper()
	var out []string
	err := sqldb.Each(t.Context(), db.db, query, nil, func(rows *sql.Rows) error {
		var s string
		err := rows.Scan(&s)
		out = append(out, s)
		return err
	})
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return out
}

func constraintNames(t *testing.T, db *DB, table string) []string {
	t.Helper()
	r, err := db.Relation(t.Context(), Schema, table)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range r.GetConstraints() {
		out = append(out, c.GetName()+": "+c.GetDefinition())
	}
	return out
}

// keysOn reports every pooled connection has its foreign keys on.
func keysOn(t *testing.T, db *DB) {
	t.Helper()
	ctx := t.Context()
	for range 4 {
		conn, err := db.db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		var on string
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&on); err != nil || on != "1" {
			t.Errorf("foreign_keys = %q, %v", on, err)
		}
	}
}

func refusedWith(t *testing.T, db *DB, err error, code, message string) {
	t.Helper()
	qe := db.Describe(err)
	if qe == nil || (code != "" && qe.GetCode() != code) || !strings.Contains(qe.GetMessage(), message) {
		t.Errorf("err = %v, want %s %q", err, code, message)
	}
}

func TestRebuild(t *testing.T) {
	t.Run("a column's type, with the rows, ids, indexes, triggers, views, and referencing rows kept", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		rows := strings1(t, db, "SELECT id || ' ' || name || ' ' || COALESCE(score, '') FROM people ORDER BY id")
		stmts, err := db.PlanAlter(ctx, Schema, "people", []*dbselectv1.TableChange{
			alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("name"), DataType: proto.String("TEXT")}),
		})
		if err != nil {
			t.Fatal(err)
		}
		shown := engine.Displays(stmts)
		want := []string{
			"PRAGMA foreign_keys = OFF;",
			`CREATE TABLE "new_people" (`,
			`INSERT OR ABORT INTO "new_people" (rowid, "id", "name", "mood", "score", "born", "seen", "photo", "extra") SELECT rowid, "id", "name", "mood", "score", "born", "seen", "photo", "extra" FROM "people";`,
			`DROP TABLE "people";`,
			"PRAGMA legacy_alter_table = ON;",
			`ALTER TABLE "new_people" RENAME TO "people";`,
			"PRAGMA legacy_alter_table = OFF;",
			"CREATE INDEX people_born ON people (born);",
			"CREATE TRIGGER people_audit AFTER DELETE ON people BEGIN INSERT INTO audit (note) VALUES (OLD.name); END;",
			`PRAGMA foreign_key_check("people");`,
			`PRAGMA foreign_key_check("pets");`,
			"PRAGMA foreign_keys = ON;",
		}
		if len(shown) != len(want) {
			t.Fatalf("statements = %q", shown)
		}
		for i := range want {
			if !strings.HasPrefix(shown[i], want[i]) {
				t.Errorf("statement %d = %q, want %q", i, shown[i], want[i])
			}
		}
		if !strings.Contains(shown[1], "name TEXT NOT NULL UNIQUE") || !strings.Contains(shown[1], "loud TEXT GENERATED ALWAYS AS (upper(name)) VIRTUAL") {
			t.Errorf("create = %s", shown[1])
		}
		if n, err := db.ApplyDDL(ctx, stmts); err != nil || n != len(stmts) {
			t.Fatalf("n = %d, err = %v", n, err)
		}

		r, err := db.Relation(ctx, Schema, "people")
		if err != nil {
			t.Fatal(err)
		}
		if c := r.GetColumns()[1]; c.GetDataType() != "TEXT" || c.GetNullable() {
			t.Errorf("name = %v", c)
		}
		if got := strings1(t, db, "SELECT id || ' ' || name || ' ' || COALESCE(score, '') FROM people ORDER BY id"); !slices.Equal(got, rows) {
			t.Errorf("rows = %q, want %q", got, rows)
		}
		if got := constraintNames(t, db, "people"); !slices.Equal(got, []string{`sqlite_autoindex_people_1: UNIQUE ("name")`, `people_pkey: PRIMARY KEY ("id")`, "people_score_check: CHECK (score >= 0)"}) {
			t.Errorf("constraints = %q", got)
		}
		if got := strings1(t, db, "SELECT name FROM sqlite_master WHERE tbl_name = 'people' AND type IN ('index', 'trigger') ORDER BY name"); !slices.Equal(got, []string{"people_audit", "people_born", "sqlite_autoindex_people_1"}) {
			t.Errorf("indexes and triggers = %q", got)
		}
		if got := strings1(t, db, "SELECT name FROM grown ORDER BY id"); len(got) != 5 {
			t.Errorf("the view = %q", got)
		}
		if got := strings1(t, db, "SELECT name FROM pets"); !slices.Equal(got, []string{"Byron"}) {
			t.Errorf("a referencing row cascaded: %q", got)
		}
		if _, err := db.db.ExecContext(ctx, "DELETE FROM people WHERE id = 1"); err != nil {
			t.Fatal(err)
		}
		if got := strings1(t, db, "SELECT COUNT(*) FROM pets"); !slices.Equal(got, []string{"0"}) {
			t.Errorf("the foreign key's cascade after the rebuild: %q", got)
		}
		if got := strings1(t, db, "SELECT note FROM audit"); !slices.Equal(got, []string{"Ada"}) {
			t.Errorf("the trigger after the rebuild: %q", got)
		}
		keysOn(t, db)
	})

	t.Run("AUTOINCREMENT's count and a table's row ids", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		for _, statement := range []string{
			"INSERT INTO audit (note) VALUES ('a'), ('b'), ('c')",
			"DELETE FROM audit WHERE id = 3",
			"INSERT INTO nokey (v) VALUES ('x'), ('y'), ('z')",
			"DELETE FROM nokey WHERE v = 'x'",
		} {
			if _, err := db.db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		for table, column := range map[string]string{"audit": "note", "nokey": "v"} {
			if _, err := alter(ctx, db, table, alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String(column), DataType: proto.String("VARCHAR(10)")})); err != nil {
				t.Fatalf("%s: %v", table, err)
			}
		}
		if _, err := db.db.ExecContext(ctx, "INSERT INTO audit (note) VALUES ('d')"); err != nil {
			t.Fatal(err)
		}
		if got := strings1(t, db, "SELECT id || note FROM audit ORDER BY id"); !slices.Equal(got, []string{"1a", "2b", "4d"}) {
			t.Errorf("audit = %q", got)
		}
		if got := strings1(t, db, "SELECT rowid || v FROM nokey ORDER BY rowid"); !slices.Equal(got, []string{"2y", "3z"}) {
			t.Errorf("nokey = %q", got)
		}
		if got := strings1(t, db, "SELECT sql FROM sqlite_master WHERE name = 'audit'"); !slices.Equal(got, []string{`CREATE TABLE "audit" (id INTEGER PRIMARY KEY AUTOINCREMENT, note VARCHAR(10))`}) {
			t.Errorf("audit = %q", got)
		}
	})

	t.Run("NOT NULL on a column holding a NULL is refused and changes nothing", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		n, err := alter(ctx, db, "people", alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("mood"), Nullable: proto.Bool(false)}))
		refusedWith(t, db, err, "SQLITE_CONSTRAINT_NOTNULL", "people.mood")
		if n != 0 {
			t.Errorf("n = %d", n)
		}
		if got := strings1(t, db, "SELECT name FROM sqlite_master WHERE name LIKE 'new_%'"); len(got) != 0 {
			t.Errorf("left behind: %q", got)
		}
		r, err := db.Relation(ctx, Schema, "people")
		if err != nil || !r.GetColumns()[2].GetNullable() {
			t.Errorf("mood = %v, %v", r.GetColumns()[2], err)
		}
		keysOn(t, db)
	})

	t.Run("a key that says which of two equal rows to keep", func(t *testing.T) {
		for _, on := range []string{"REPLACE", "IGNORE", "FAIL", "ROLLBACK"} {
			t.Run(on, func(t *testing.T) {
				db, _ := prepared(t)
				ctx := t.Context()
				enginetest.Exec(t, db, "CREATE TABLE coded (id INTEGER PRIMARY KEY, code TEXT UNIQUE ON CONFLICT "+on+", note TEXT)",
					"INSERT INTO coded VALUES (1, '1', 'first'), (2, '01', 'second'), (3, '7', 'third')")
				stmts, err := db.PlanAlter(ctx, Schema, "coded", []*dbselectv1.TableChange{
					alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("code"), DataType: proto.String("INTEGER")}),
				})
				if err != nil {
					t.Fatal(err)
				}
				_, err = db.ApplyDDL(ctx, stmts)
				refusedWith(t, db, err, "", "UNIQUE constraint failed")
				if got := strings1(t, db, "SELECT id || code || note FROM coded ORDER BY id"); !slices.Equal(got, []string{"11first", "201second", "37third"}) {
					t.Errorf("rows = %q", got)
				}
				keysOn(t, db)
			})
		}
	})
	t.Run("a default set and dropped", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		defaultOf := func(column string) string {
			r, err := db.Relation(ctx, Schema, "people")
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range r.GetColumns() {
				if c.GetName() == column {
					return c.GetDefaultValue()
				}
			}
			return "?"
		}
		if _, err := alter(ctx, db, "people", alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("mood"), DefaultValue: proto.String("'calm'")})); err != nil {
			t.Fatal(err)
		}
		if _, err := alter(ctx, db, "people", alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("score"), DefaultValue: proto.String("")})); err != nil {
			t.Fatal(err)
		}
		if mood, score := defaultOf("mood"), defaultOf("score"); mood != "'calm'" || score != "" {
			t.Errorf("mood = %q, score = %q", mood, score)
		}
	})

	t.Run("keys added and dropped", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		unique := func(columns ...string) *dbselectv1.TableChange {
			return addConstraint(dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: columns})
		}
		_, err := alter(ctx, db, "people", unique("mood"))
		refusedWith(t, db, err, uniqueCode(db), "people.mood")

		if _, err := alter(ctx, db, "people", unique("born"), dropConstraint("sqlite_autoindex_people_1", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE)); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "people"); !slices.Equal(got, []string{`sqlite_autoindex_people_1: UNIQUE ("born")`, `people_pkey: PRIMARY KEY ("id")`, "people_score_check: CHECK (score >= 0)"}) {
			t.Errorf("constraints = %q", got)
		}

		named := addConstraint(dbselectv1.ConstraintSpec_builder{Name: proto.String("people_seen_key"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"seen"}})
		if _, err := alter(ctx, db, "people", named); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "people"); !slices.Contains(got, `people_seen_key: UNIQUE ("seen")`) {
			t.Errorf("a named key = %q", got)
		}
		if got := strings1(t, db, "SELECT name FROM pragma_index_list('people') ORDER BY name"); len(got) != 3 {
			t.Errorf("indexes = %q", got)
		}
		r, err := db.Relation(ctx, Schema, "people")
		if err != nil || !slices.ContainsFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool { return i.GetName() == "people_seen_key" }) {
			t.Errorf("the named key's index = %v, %v", r.GetIndexes(), err)
		}
		if _, err := alter(ctx, db, "people", dropConstraint("people_seen_key", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE)); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "people"); slices.Contains(got, `people_seen_key: UNIQUE ("seen")`) {
			t.Errorf("the named key stayed: %q", got)
		}

		if _, err := alter(ctx, db, "nokey", addConstraint(dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum(), Columns: []string{"v"}})); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "nokey"); !slices.Equal(got, []string{`sqlite_autoindex_nokey_1: PRIMARY KEY ("v")`}) {
			t.Errorf("nokey = %q", got)
		}
		if _, err := alter(ctx, db, "nokey", dropConstraint("sqlite_autoindex_nokey_1", dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY)); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "nokey"); len(got) != 0 {
			t.Errorf("nokey = %q", got)
		}

		_, err = alter(ctx, db, "pairs", dropConstraint("sqlite_autoindex_pairs_1", dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY))
		refusedWith(t, db, err, "", "PRIMARY KEY missing")
	})

	t.Run("checks added and dropped", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		check := func(condition string) *dbselectv1.TableChange {
			return addConstraint(dbselectv1.ConstraintSpec_builder{Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum(), Check: proto.String(condition)})
		}
		_, err := alter(ctx, db, "people", check("score > 5"))
		refusedWith(t, db, err, "SQLITE_CONSTRAINT_CHECK", "CHECK constraint failed")

		if _, err := alter(ctx, db, "people", dropConstraint("people_score_check", dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK), check("score < 100")); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "people"); !slices.Equal(got, []string{`sqlite_autoindex_people_1: UNIQUE ("name")`, `people_pkey: PRIMARY KEY ("id")`, "people_score_check: CHECK (score < 100)"}) {
			t.Errorf("constraints = %q", got)
		}
		r, err := db.Relation(ctx, Schema, "people")
		if err != nil || !slices.Equal(r.GetConstraints()[2].GetColumns(), []string{"score"}) {
			t.Errorf("the check's columns = %v, %v", r.GetConstraints()[2].GetColumns(), err)
		}
	})

	t.Run("foreign keys added, refused, and dropped", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		foreign := func(columns []string, table string, referenced ...string) *dbselectv1.TableChange {
			return addConstraint(dbselectv1.ConstraintSpec_builder{
				Kind:              dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum(),
				Columns:           columns,
				ReferencedSchema:  proto.String(Schema),
				ReferencedTable:   proto.String(table),
				ReferencedColumns: referenced,
				OnDelete:          proto.String("cascade"),
			})
		}
		if _, err := alter(ctx, db, "pets", dropConstraint("pets_owner_id_fkey", dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY)); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "pets"); !slices.Equal(got, []string{`pets_pkey: PRIMARY KEY ("id")`}) {
			t.Errorf("pets = %q", got)
		}
		if _, err := alter(ctx, db, "pets", foreign([]string{"owner_id"}, "people", "id")); err != nil {
			t.Fatal(err)
		}
		if got := constraintNames(t, db, "pets"); !slices.Equal(got, []string{`pets_pkey: PRIMARY KEY ("id")`, `pets_owner_id_fkey: FOREIGN KEY ("owner_id") REFERENCES "main"."people" ("id") ON DELETE CASCADE`}) {
			t.Errorf("pets = %q", got)
		}

		if _, err := db.db.ExecContext(ctx, "INSERT INTO nokey (v) VALUES (1), (42), (43)"); err != nil {
			t.Fatal(err)
		}
		_, err := alter(ctx, db, "nokey", foreign([]string{"v"}, "people", "id"))
		refusedWith(t, db, err, "SQLITE_CONSTRAINT_FOREIGNKEY", "the change breaks a foreign key: nokey: 2 rows reference no row of people (row id 2, 3)")
		_, err = alter(ctx, db, "pairs", foreign([]string{"b"}, "audit", "id"))
		refusedWith(t, db, err, "SQLITE_CONSTRAINT_FOREIGNKEY", "pairs: 2 rows reference no row of audit")
		if got := constraintNames(t, db, "nokey"); len(got) != 0 {
			t.Errorf("nokey = %q", got)
		}
		keysOn(t, db)
	})

	t.Run("a referenced table's key the referencing table needs", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		for _, statement := range []string{
			"CREATE TABLE nicknames (name TEXT REFERENCES people (name))",
			"INSERT INTO nicknames VALUES ('Ada')",
		} {
			if _, err := db.db.ExecContext(ctx, statement); err != nil {
				t.Fatal(err)
			}
		}
		_, err := alter(ctx, db, "people", dropConstraint("sqlite_autoindex_people_1", dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE))
		refusedWith(t, db, err, "", `foreign key mismatch - "nicknames" referencing "people"`)
		if got := constraintNames(t, db, "people"); len(got) != 3 {
			t.Errorf("people = %q", got)
		}
	})

	t.Run("a column dropped with its index, or refused for a view or a trigger", func(t *testing.T) {
		db, _ := prepared(t)
		needs(t, db, 35, "drops no column")
		ctx := t.Context()
		drop := func(column string) *dbselectv1.TableChange {
			return dbselectv1.TableChange_builder{DropColumn: proto.String(column)}.Build()
		}
		if _, err := db.db.ExecContext(ctx, "CREATE INDEX pets_name ON pets (name)"); err != nil {
			t.Fatal(err)
		}
		if _, err := alter(ctx, db, "pets", drop("name")); err != nil {
			t.Fatal(err)
		}
		if got := strings1(t, db, "SELECT name FROM sqlite_master WHERE tbl_name = 'pets' ORDER BY name"); !slices.Equal(got, []string{"pets"}) {
			t.Errorf("pets = %q", got)
		}

		_, err := alter(ctx, db, "people", drop("born"))
		refusedWith(t, db, err, "", "view grown: no such column: born")
		_, err = alter(ctx, db, "people", drop("name"))
		if err == nil || !strings.Contains(err.Error(), "trigger people_audit names column name") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("a rename runs first, and a change finds the column by its old name", func(t *testing.T) {
		db, _ := prepared(t)
		needs(t, db, 35, "refuses the rename beside a generated column")
		ctx := t.Context()
		if _, err := alter(ctx, db, "pets",
			dropConstraint("pets_owner_id_fkey", dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY),
			alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("name"), DataType: proto.String("VARCHAR(50)")}),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("name"), NewName: proto.String("called")}.Build()}.Build(),
			dbselectv1.TableChange_builder{RenameColumn: dbselectv1.RenameColumn_builder{Name: proto.String("owner_id"), NewName: proto.String("owner")}.Build()}.Build(),
			dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Columns: []string{"called"}}.Build()}.Build(),
			dbselectv1.TableChange_builder{RenameTable: proto.String("animals")}.Build(),
		); err != nil {
			t.Fatal(err)
		}
		if got := strings1(t, db, "SELECT sql FROM sqlite_master WHERE tbl_name = 'animals' ORDER BY name"); !slices.Equal(got, []string{
			`CREATE TABLE "animals" (id INTEGER PRIMARY KEY, "owner" INTEGER NOT NULL, "called" VARCHAR(50))`,
			`CREATE INDEX "pets_called_idx" ON "animals" ("called")`,
		}) {
			t.Errorf("animals = %q", got)
		}
	})

	t.Run("a virtual table", func(t *testing.T) {
		db, _ := prepared(t)
		ctx := t.Context()
		if _, err := db.db.ExecContext(ctx, "CREATE VIRTUAL TABLE notes USING fts5(body)"); err != nil {
			t.Skip(err)
		}
		_, err := alter(ctx, db, "notes", alterColumn(dbselectv1.AlterColumn_builder{Name: proto.String("body"), DataType: proto.String("TEXT")}))
		if err == nil || !strings.Contains(err.Error(), "virtual table") {
			t.Errorf("err = %v", err)
		}
	})
}
