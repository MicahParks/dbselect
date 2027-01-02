package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const triggerStateSQL = `
SELECT c.relname || ' ' || t.tgname || ' ' || t.tgenabled::text
  || COALESCE(' ' || pg_catalog.obj_description(t.oid, 'pg_trigger'), '') || COALESCE(' ' || pg_catalog.obj_description(t.tgconstraint, 'pg_constraint'), '')
  || COALESCE((SELECT ' ' || e.extname FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_extension e ON e.oid = d.refobjid
               WHERE d.classid = 'pg_catalog.pg_trigger'::pg_catalog.regclass AND d.objid = t.oid AND d.deptype = 'x'), '')
FROM pg_catalog.pg_trigger t JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'again' AND (NOT t.tgisinternal OR t.tgparentid <> 0) ORDER BY 1`

const partStateSQL = `
SELECT c.relname || ' ' || x.relname || COALESCE(' ' || pg_catalog.obj_description(x.oid, 'pg_class'), '') || COALESCE(' ' || pg_catalog.obj_description(con.oid, 'pg_constraint'), '')
  || CASE WHEN i.indisclustered THEN ' clustered' ELSE '' END || CASE WHEN i.indisreplident THEN ' identity' ELSE '' END
  || COALESCE(' ' || pg_catalog.array_to_string(x.reloptions, ', '), '') || COALESCE(' in ' || ts.spcname, '')
FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class x ON x.oid = i.indexrelid JOIN pg_catalog.pg_class c ON c.oid = i.indrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace LEFT JOIN pg_catalog.pg_constraint con ON con.conindid = x.oid AND con.contype IN ('p', 'u')
LEFT JOIN pg_catalog.pg_tablespace ts ON ts.oid = x.reltablespace
WHERE n.nspname = 'again'
UNION ALL
SELECT c.relname || ' ' || con.conname || COALESCE(' ' || pg_catalog.obj_description(con.oid, 'pg_constraint'), '')
FROM pg_catalog.pg_constraint con JOIN pg_catalog.pg_class c ON c.oid = con.conrelid JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = 'again' AND con.contype IN ('c', 'f')
ORDER BY 1`

func TestMadeAgain(t *testing.T) { eachServer(t, testMadeAgain) }

// testMadeAgain holds what takes the place of a trigger, a key, a check, or an index to all that it was.
func testMadeAgain(t *testing.T, url string) {
	db := &PostgreSQL{DB: testDB(t, url)}
	drop := "DROP SCHEMA IF EXISTS again CASCADE"
	t.Cleanup(func() { setUp(t, db, drop) })
	replace := func(name, definition string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{ReplaceTrigger: dbselectv1.TriggerReplacement_builder{Name: new(name), Definition: new(definition)}.Build()}.Build()
	}
	enable := func(name string, on bool) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{SetTriggerEnabled: dbselectv1.TriggerEnabled_builder{Name: new(name), Enabled: new(on)}.Build()}.Build()
	}
	dropped := func(name string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(name)}.Build()}.Build()
	}
	added := func(c dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddConstraint: c.Build()}.Build()
	}
	const fires = " FOR EACH ROW EXECUTE FUNCTION again.f()"
	setup := []string{drop, "CREATE SCHEMA again",
		"CREATE FUNCTION again.f() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
		"CREATE TABLE again.t (id int NOT NULL, code int NOT NULL, note text)",
		"CREATE TRIGGER trg BEFORE INSERT ON again.t" + fires,
	}
	parted := []string{drop, "CREATE SCHEMA again",
		"CREATE FUNCTION again.f() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'",
		"CREATE TABLE again.p (id int NOT NULL, code int NOT NULL) PARTITION BY RANGE (id)",
		"CREATE TABLE again.p1 PARTITION OF again.p FOR VALUES FROM (0) TO (10)",
		"CREATE TABLE again.p2 PARTITION OF again.p FOR VALUES FROM (10) TO (30) PARTITION BY RANGE (id)",
		"CREATE TABLE again.p2a PARTITION OF again.p2 FOR VALUES FROM (10) TO (20)",
		"CREATE TRIGGER trg AFTER INSERT ON again.p" + fires,
	}
	key := dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum()
	unique := dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum()
	check := dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK.Enum()
	foreign := dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY.Enum()
	for name, tt := range map[string]struct {
		setup   []string
		given   []string
		table   string
		changes []*dbselectv1.TableChange
		read    string
		want    []string
	}{
		"a trigger that always fires, and its comment": {
			setup: setup, given: []string{"ALTER TABLE again.t ENABLE ALWAYS TRIGGER trg", "COMMENT ON TRIGGER trg ON again.t IS 'it''s mine'"},
			changes: []*dbselectv1.TableChange{replace("trg", "CREATE TRIGGER trg BEFORE INSERT OR UPDATE ON again.t"+fires)},
			read:    triggerStateSQL, want: []string{"t trg A it's mine"},
		},
		"a trigger that fires on a replica, under another name": {
			setup: setup, given: []string{"ALTER TABLE again.t ENABLE REPLICA TRIGGER trg", "COMMENT ON TRIGGER trg ON again.t IS 'mine'"},
			changes: []*dbselectv1.TableChange{replace("trg", "CREATE TRIGGER Other BEFORE INSERT ON again.t"+fires)},
			read:    triggerStateSQL, want: []string{"t other R mine"},
		},
		"a trigger that is off, under another name": {
			setup: setup, given: []string{"ALTER TABLE again.t DISABLE TRIGGER trg", "COMMENT ON TRIGGER trg ON again.t IS 'mine'"},
			changes: []*dbselectv1.TableChange{replace("trg", `CREATE TRIGGER "The other" BEFORE INSERT ON again.t`+fires), enable("trg", false)},
			read:    triggerStateSQL, want: []string{"t The other D mine"},
		},
		"a trigger that always fired, turned off": {
			setup: setup, given: []string{"ALTER TABLE again.t ENABLE ALWAYS TRIGGER trg"},
			changes: []*dbselectv1.TableChange{replace("trg", "CREATE TRIGGER trg BEFORE INSERT OR UPDATE ON again.t"+fires), enable("trg", false)},
			read:    triggerStateSQL, want: []string{"t trg D"},
		},
		"a constraint trigger": {
			setup: setup, given: []string{"DROP TRIGGER trg ON again.t", "CREATE CONSTRAINT TRIGGER con AFTER INSERT ON again.t DEFERRABLE" + fires,
				"COMMENT ON CONSTRAINT con ON again.t IS 'of the constraint'", "COMMENT ON TRIGGER con ON again.t IS 'of the trigger'", "ALTER TRIGGER con ON again.t DEPENDS ON EXTENSION plpgsql"},
			changes: []*dbselectv1.TableChange{replace("con", "CREATE CONSTRAINT TRIGGER con AFTER UPDATE ON again.t DEFERRABLE"+fires)},
			read:    triggerStateSQL, want: []string{"t con O of the trigger of the constraint plpgsql"},
		},
		"a trigger that a statement put in another's place": {
			setup: setup, given: []string{"ALTER TABLE again.t ENABLE ALWAYS TRIGGER trg", "COMMENT ON TRIGGER trg ON again.t IS 'mine'"},
			changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{AddTrigger: new("CREATE OR REPLACE TRIGGER trg BEFORE UPDATE ON again.t" + fires)}.Build()},
			read:    triggerStateSQL, want: []string{"t trg A mine"},
		},
		"a partitioned table's, which one partition has off": {
			setup: parted, table: "p", given: []string{"ALTER TABLE again.p ENABLE ALWAYS TRIGGER trg", "ALTER TABLE again.p1 DISABLE TRIGGER trg", "COMMENT ON TRIGGER trg ON again.p IS 'mine'", "COMMENT ON TRIGGER trg ON again.p2a IS 'its own'"},
			changes: []*dbselectv1.TableChange{replace("trg", "CREATE TRIGGER trg AFTER INSERT OR DELETE ON again.p"+fires)},
			read:    triggerStateSQL, want: []string{"p trg A mine", "p1 trg D", "p2 trg A", "p2a trg A its own"},
		},
		"a partitioned table's that is off, which one partition has on": {
			setup: parted, table: "p", given: []string{"ALTER TABLE again.p DISABLE TRIGGER trg", "ALTER TABLE again.p2a ENABLE TRIGGER trg"},
			changes: []*dbselectv1.TableChange{replace("trg", "CREATE TRIGGER trg2 AFTER INSERT OR DELETE ON again.p"+fires), enable("trg", false)},
			read:    triggerStateSQL, want: []string{"p trg2 D", "p1 trg2 D", "p2 trg2 D", "p2a trg2 O"},
		},
		"a partitioned table's, run once a statement from now on": {
			setup: parted, table: "p", given: []string{"ALTER TABLE again.p ENABLE ALWAYS TRIGGER trg", "ALTER TABLE again.p1 DISABLE TRIGGER trg"},
			changes: []*dbselectv1.TableChange{replace("trg", "CREATE TRIGGER trg AFTER INSERT ON again.p EXECUTE FUNCTION again.f()")},
			read:    triggerStateSQL, want: []string{"p trg A"},
		},

		"a primary key that replication and CLUSTER go by": {
			setup: setup, given: []string{"ALTER TABLE again.t ADD CONSTRAINT k PRIMARY KEY (id) WITH (fillfactor = 70) USING INDEX TABLESPACE pg_default", "ALTER TABLE again.t CLUSTER ON k",
				"ALTER TABLE again.t REPLICA IDENTITY USING INDEX k", "COMMENT ON INDEX again.k IS 'the index'", "COMMENT ON CONSTRAINT k ON again.t IS 'the key'"},
			changes: []*dbselectv1.TableChange{dropped("k"), added(dbselectv1.ConstraintSpec_builder{Name: new("k"), Kind: key, Columns: []string{"id", "code"}})},
			read:    partStateSQL, want: []string{"t k the index the key clustered identity fillfactor=70"},
		},
		"a unique key that is checked at the commit": {
			setup: setup, given: []string{"ALTER TABLE again.t ADD CONSTRAINT k UNIQUE (id) WITH (fillfactor = 70)", "COMMENT ON CONSTRAINT k ON again.t IS 'the key'"},
			changes: []*dbselectv1.TableChange{dropped("k"), added(dbselectv1.ConstraintSpec_builder{Name: new("k"), Kind: unique, Columns: []string{"code"}, Beyond: new("DEFERRABLE INITIALLY DEFERRED")})},
			read:    partStateSQL, want: []string{"t k the key fillfactor=70"},
		},
		"a unique index that replication goes by": {
			setup: setup, given: []string{"CREATE UNIQUE INDEX k ON again.t (id) WITH (fillfactor = 70)", "ALTER TABLE again.t REPLICA IDENTITY USING INDEX k", "COMMENT ON INDEX again.k IS 'the index'"},
			changes: []*dbselectv1.TableChange{dbselectv1.TableChange_builder{DropIndex: new("k")}.Build(),
				dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("k"), Columns: []string{"id"}, Include: []string{"note"}, Unique: new(true), Beyond: new("WITH (fillfactor=80)")}.Build()}.Build()},
			read: partStateSQL, want: []string{"t k the index identity fillfactor=80"},
		},
		"a partitioned table's key, which replication goes by in one partition": {
			setup: parted, table: "p", given: []string{"ALTER TABLE again.p ADD CONSTRAINT k UNIQUE (id)", "ALTER TABLE again.p1 REPLICA IDENTITY USING INDEX p1_id_key", "ALTER TABLE again.p2a CLUSTER ON p2a_id_key"},
			changes: []*dbselectv1.TableChange{dropped("k"), added(dbselectv1.ConstraintSpec_builder{Name: new("k"), Kind: unique, Columns: []string{"id", "code"}})},
			read:    partStateSQL, want: []string{"p k", "p1 p1_id_code_key identity", "p2 p2_id_code_key", "p2a p2a_id_code_key clustered"},
		},
		"a check and a foreign key": {
			setup: setup, given: []string{"ALTER TABLE again.t ADD CONSTRAINT k UNIQUE (id), ADD CONSTRAINT c CHECK (id > 0), ADD CONSTRAINT r FOREIGN KEY (code) REFERENCES again.t (id)",
				"COMMENT ON CONSTRAINT c ON again.t IS 'the check'", "COMMENT ON CONSTRAINT r ON again.t IS 'the reference'"},
			changes: []*dbselectv1.TableChange{dropped("c"), dropped("r"), added(dbselectv1.ConstraintSpec_builder{Name: new("c"), Kind: check, Check: new("id > 1")}),
				added(dbselectv1.ConstraintSpec_builder{Name: new("r"), Kind: foreign, Columns: []string{"code"}, ReferencedSchema: new("again"), ReferencedTable: new("t"), ReferencedColumns: []string{"id"}, OnDelete: new("CASCADE")})},
			read: partStateSQL, want: []string{"t c the check", "t k", "t r the reference"},
		},
		"a key dropped for another name": {
			setup: setup, given: []string{"ALTER TABLE again.t ADD CONSTRAINT k UNIQUE (id)", "COMMENT ON CONSTRAINT k ON again.t IS 'the key'"},
			changes: []*dbselectv1.TableChange{dropped("k"), added(dbselectv1.ConstraintSpec_builder{Name: new("k2"), Kind: unique, Columns: []string{"id"}})},
			read:    partStateSQL, want: []string{"t k2"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			setUp(t, db, slices.Concat(tt.setup, tt.given)...)
			table := tt.table
			if table == "" {
				table = "t"
			}
			stmts, err := db.PlanAlter(t.Context(), "again", table, tt.changes)
			if err != nil {
				t.Fatal(err)
			}
			plan := strings.Join(engine.Displays(stmts), "\n")
			if n, err := db.ApplyDDL(t.Context(), stmts); err != nil {
				t.Fatalf("%d applied: %v\n%s", n, err, plan)
			}
			if got := texts(t, db, tt.read); !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q\nby\n%s", got, tt.want, plan)
			}
		})
	}
}

// TestMadeAgainPlaced needs a server of 15, which makes a tablespace in its own folder.
func TestMadeAgainPlaced(t *testing.T) { eachServer(t, testMadeAgainPlaced) }

func testMadeAgainPlaced(t *testing.T, url string) {
	sessionless(t, url)
	db := &PostgreSQL{DB: testDB(t, url)}
	if major(db.Info().ServerVersion) < 15 {
		t.Skip("the server makes no tablespace in its own folder")
	}
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	run := func(ctx context.Context, statements ...string) {
		t.Helper()
		for _, sql := range statements {
			if _, err := conn.Exec(ctx, sql); err != nil {
				t.Fatalf("%s: %v", sql, err)
			}
		}
	}
	gone := []string{"DROP SCHEMA IF EXISTS again CASCADE", "DROP TABLESPACE IF EXISTS again_place"}
	run(t.Context(), gone...)
	defer run(context.WithoutCancel(t.Context()), gone...)
	run(t.Context(), "SET allow_in_place_tablespaces = on", "CREATE TABLESPACE again_place LOCATION ''", "CREATE SCHEMA again",
		"CREATE TABLE again.t (id int NOT NULL, code int NOT NULL)",
		"ALTER TABLE again.t ADD CONSTRAINT k PRIMARY KEY (id) WITH (fillfactor = 70) USING INDEX TABLESPACE again_place",
		"ALTER TABLE again.t ADD CONSTRAINT u UNIQUE (code) USING INDEX TABLESPACE again_place",
		"CREATE INDEX i ON again.t (code) TABLESPACE again_place")
	drop := func(name string) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{DropConstraint: dbselectv1.DropConstraint_builder{Name: new(name)}.Build()}.Build()
	}
	add := func(c dbselectv1.ConstraintSpec_builder) *dbselectv1.TableChange {
		return dbselectv1.TableChange_builder{AddConstraint: c.Build()}.Build()
	}
	stmts, err := db.PlanAlter(t.Context(), "again", "t", []*dbselectv1.TableChange{
		drop("k"), drop("u"), dbselectv1.TableChange_builder{DropIndex: new("i")}.Build(),
		add(dbselectv1.ConstraintSpec_builder{Name: new("k"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY.Enum(), Columns: []string{"id", "code"}}),
		add(dbselectv1.ConstraintSpec_builder{Name: new("u"), Kind: dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE.Enum(), Columns: []string{"id"}, Beyond: new("DEFERRABLE INITIALLY DEFERRED")}),
		dbselectv1.TableChange_builder{AddIndex: dbselectv1.IndexSpec_builder{Name: new("i"), Columns: []string{"id"}, Beyond: new("WITH (fillfactor=80)")}.Build()}.Build(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ApplyDDL(t.Context(), stmts); err != nil {
		t.Fatal(err)
	}
	want := []string{"t i fillfactor=80 in again_place", "t k fillfactor=70 in again_place", "t u in again_place"}
	if got := texts(t, db, partStateSQL); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q\nby %q", got, want, engine.Displays(stmts))
	}
}
