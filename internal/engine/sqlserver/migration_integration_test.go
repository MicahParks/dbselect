package sqlserver

import (
	"regexp"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestMigration(t *testing.T) { eachServer(t, testMigration) }

var madeUp = regexp.MustCompile(`\b(PK|UQ|FK|CK|DF)_\w+`)

// alike is a line with no name the server or the app made up, and none in brackets.
func alike(line string) string {
	return madeUp.ReplaceAllString(strings.NewReplacer("[", "", "]", "").Replace(line), "$1")
}

var migrationDrop = []string{
	dropTemporal,
	"DROP VIEW IF EXISTS {schema}.a_over", "DROP VIEW IF EXISTS {schema}.v", "DROP VIEW IF EXISTS {schema}.bound",
	"DROP PROCEDURE IF EXISTS {schema}.p", "DROP PROCEDURE IF EXISTS {schema}.q", "DROP FUNCTION IF EXISTS {schema}.f", "DROP FUNCTION IF EXISTS {schema}.g",
	"ALTER TABLE {schema}.a DROP CONSTRAINT IF EXISTS a_z", "DROP TABLE IF EXISTS {schema}.z", "DROP TABLE IF EXISTS {schema}.m",
	"DROP TABLE IF EXISTS {schema}.c", "DROP TABLE IF EXISTS {schema}.b", "DROP TABLE IF EXISTS {schema}.a",
	"DROP TABLE IF EXISTS {schema}.t", "DROP TABLE IF EXISTS {schema}.p", "DROP TABLE IF EXISTS {schema}.other", "DROP TABLE IF EXISTS {schema}.[a;\"]]b]",
	"DROP TABLE IF EXISTS {schema}.[line\nDROP TABLE nothing;]", "DROP SEQUENCE IF EXISTS {schema}.s", "DROP SEQUENCE IF EXISTS {schema}.s2", "DROP SCHEMA IF EXISTS {schema}",
}

func testMigration(t *testing.T, name, url string) {
	db := openAs(t, url, "dbselect")
	t.Run("compared", func(t *testing.T) { enginetest.MigrateCompared(t, comparing(db), Driver{}, alike) })
	enginetest.MigrationSuite(t, enginetest.Migrating{
		DB: db, Driver: Driver{}, Schema: "dbselect_mig",
		Drop:  migrationDrop,
		Setup: []string{"CREATE SCHEMA {schema}"},
		Alike: alike,
		Pairs: map[string]enginetest.Pair{
			"a column of each kind": {
				Old: []string{
					"CREATE TABLE {schema}.t (id int PRIMARY KEY, a varchar(20), gone int CONSTRAINT df_gone DEFAULT 5 NOT NULL, n nvarchar(40) DEFAULT N'old')",
					"INSERT INTO {schema}.t VALUES (1, '12', 3, 'x')",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id int PRIMARY KEY, a int NOT NULL, n nvarchar(80) CONSTRAINT df_n DEFAULT N'it''s $(x)', new bit DEFAULT 1 NOT NULL)",
					"INSERT INTO {schema}.t VALUES (1, 12, 'x', 0)",
				},
				Says: []string{
					"down: The values of the column gone of t are not brought back: the column is made again, after the table's other columns, and every row has its default, ((5)) there.",
					"down: ADD [gone] int CONSTRAINT [df_gone] DEFAULT ((5)) NOT NULL",
				},
			},
			"keys, checks, and references that the server named": {
				Old: []string{
					"CREATE TABLE {schema}.p (id int PRIMARY KEY, code varchar(20))",
					"CREATE TABLE {schema}.t (id int, p_id int REFERENCES {schema}.p (id), a int CHECK (a > 0), b int UNIQUE (a, b), code varchar(20))",
				},
				New: []string{
					"CREATE TABLE {schema}.p (id int PRIMARY KEY, code varchar(20) NOT NULL, UNIQUE (code))",
					"CREATE TABLE {schema}.t (id int NOT NULL PRIMARY KEY, p_id int REFERENCES {schema}.p (id) ON UPDATE CASCADE ON DELETE SET NULL, a int CHECK (a > 1), b int UNIQUE (b), code varchar(20) REFERENCES {schema}.p (code))",
				},
				Says: []string{"up: FROM sys.check_constraints k", "up: CONSTRAINT [UQ_p_code] UNIQUE ([code])"},
			},
			"keys, checks, and references with names": {
				Old: []string{
					"CREATE TABLE {schema}.p (id int CONSTRAINT the_key PRIMARY KEY NONCLUSTERED, code varchar(20))",
					"CREATE TABLE {schema}.t (id int, p_id int, a int, CONSTRAINT t_a CHECK (a > 0), CONSTRAINT t_p FOREIGN KEY (p_id) REFERENCES {schema}.p (id))",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id int CONSTRAINT t_pk PRIMARY KEY, p_id int, a int, CONSTRAINT t_a CHECK (a > 1), CONSTRAINT t_b UNIQUE (a))",
				},
			},
			"a view's columns and options": {
				Old: []string{
					"CREATE TABLE {schema}.t (id int, a int, b int)",
					"CREATE VIEW {schema}.v (one, two) WITH SCHEMABINDING, VIEW_METADATA AS SELECT id, a FROM {schema}.t WHERE a > 1",
					"CREATE VIEW {schema}.a_over AS SELECT one FROM {schema}.v",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id int, a int, b bigint)",
					"CREATE VIEW {schema}.v (one, two, three) AS SELECT id, a, b FROM {schema}.t",
					"CREATE VIEW {schema}.a_over AS SELECT one FROM {schema}.v",
				},
				Says: []string{"up: The view v is bound to t: a change to a column it reads is refused while it is there."},
			},
			"indexes the app makes, and does not": {
				Old: []string{"CREATE TABLE {schema}.t (id int, a int, b varchar(20))", "CREATE INDEX t_a ON {schema}.t (a)", "CREATE INDEX t_down ON {schema}.t (a, id)"},
				New: []string{
					"CREATE TABLE {schema}.t (id int, a int, b varchar(20))", "CREATE UNIQUE INDEX t_b ON {schema}.t (b, a) INCLUDE (id)",
					"CREATE INDEX t_part ON {schema}.t (a) WHERE a > 0", "CREATE INDEX t_down ON {schema}.t (a DESC, id)",
				},
				ByHand: []string{"up table:t/index:t_part", "back down table:t/index:t_part"},
				Says:   []string{"up: CREATE INDEX [t_down] ON [dbselect_mig].[t] ([a] DESC, [id])"},
			},
			"indexes that were set and turned off": {
				Old: []string{
					"CREATE TABLE {schema}.t (id int NOT NULL, a int NOT NULL, b int NOT NULL, CONSTRAINT t_pk PRIMARY KEY (id) WITH (FILLFACTOR = 60, DATA_COMPRESSION = ROW))",
					"CREATE INDEX t_a ON {schema}.t (a) WITH (FILLFACTOR = 70, PAD_INDEX = ON)",
					"CREATE INDEX t_off ON {schema}.t (b) WITH (ALLOW_PAGE_LOCKS = OFF)",
					"ALTER INDEX t_off ON {schema}.t DISABLE",
					"CREATE VIEW {schema}.v WITH SCHEMABINDING AS SELECT id, a FROM {schema}.t WHERE a > 1",
					"CREATE UNIQUE CLUSTERED INDEX v_id ON {schema}.v (id) WITH (FILLFACTOR = 50, DATA_COMPRESSION = PAGE)",
					"CREATE INDEX v_off ON {schema}.v (a) WITH (FILLFACTOR = 45)",
					"ALTER INDEX v_off ON {schema}.v DISABLE",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id int NOT NULL, a int NOT NULL, b int NOT NULL, CONSTRAINT t_pk PRIMARY KEY (id, a) WITH (FILLFACTOR = 60, DATA_COMPRESSION = ROW))",
					"CREATE INDEX t_a ON {schema}.t (a, b) WITH (FILLFACTOR = 70, PAD_INDEX = ON)",
					"CREATE INDEX t_off ON {schema}.t (b) WITH (ALLOW_PAGE_LOCKS = OFF)",
					"ALTER INDEX t_off ON {schema}.t DISABLE",
					"CREATE VIEW {schema}.v WITH SCHEMABINDING AS SELECT id, a FROM {schema}.t WHERE a > 2",
					"CREATE UNIQUE CLUSTERED INDEX v_id ON {schema}.v (id) WITH (FILLFACTOR = 50, DATA_COMPRESSION = PAGE)",
					"CREATE INDEX v_off ON {schema}.v (a) WITH (FILLFACTOR = 45)",
					"ALTER INDEX v_off ON {schema}.v DISABLE",
				},
			},
			"what has a description": {
				Old: []string{
					"CREATE TABLE {schema}.t (id int NOT NULL CONSTRAINT t_pk PRIMARY KEY, a int, b int, n varchar(5) DEFAULT 'x', CONSTRAINT t_c CHECK (a > 0))",
					"CREATE INDEX t_a ON {schema}.t (a)", "CREATE INDEX t_same ON {schema}.t (b)",
					"CREATE TRIGGER {schema}.trg ON {schema}.t AFTER INSERT AS SET NOCOUNT ON",
					"EXEC sp_settriggerorder '{schema}.trg', 'First', 'INSERT'",
					"CREATE VIEW {schema}.v WITH SCHEMABINDING AS SELECT id, a FROM {schema}.t WHERE a > 1",
					"CREATE UNIQUE CLUSTERED INDEX v_id ON {schema}.v (id)",
					"EXEC sp_addextendedproperty 'MS_Description', 'kept', 'SCHEMA', '{schema}', 'TABLE', 't', 'INDEX', 't_same'",
					"EXEC sp_addextendedproperty 'MS_Description', 'lost', 'SCHEMA', '{schema}', 'TABLE', 't', 'INDEX', 't_a'",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id int NOT NULL CONSTRAINT t_pk PRIMARY KEY, a int, b int, n varchar(9) DEFAULT 'x', CONSTRAINT t_c CHECK (a > 1))",
					"CREATE INDEX t_a ON {schema}.t (a, b)", "CREATE INDEX t_same ON {schema}.t (b)",
					"CREATE TRIGGER {schema}.trg ON {schema}.t AFTER UPDATE AS SET NOCOUNT ON",
					"CREATE VIEW {schema}.v WITH SCHEMABINDING AS SELECT id, a FROM {schema}.t WHERE a > 2",
					"CREATE UNIQUE CLUSTERED INDEX v_id ON {schema}.v (id)",
				},
				Says: []string{
					"up: These are made again, without the extended properties they had, such as a description: the constraint t_c of t, the default n of t, the index t_a of t, the index v_id of v, the trigger trg of t.",
					"up: A trigger made again is no longer set as the first or the last to run: the trigger trg of t.",
					"up: whether a trigger is set as the first or the last to run",
				},
			},
			"sequences, triggers, and routines": {
				Old: []string{
					"CREATE TABLE {schema}.t (id int, a int)", "CREATE SEQUENCE {schema}.s AS int START WITH 1 INCREMENT BY 2",
					"CREATE TRIGGER {schema}.trg ON {schema}.t AFTER INSERT AS BEGIN SET NOCOUNT ON; SELECT 1; END",
					"CREATE FUNCTION {schema}.f(@a int) RETURNS int AS BEGIN RETURN @a + 1; END",
					"CREATE PROCEDURE {schema}.p @a int AS SELECT {schema}.f(@a);",
				},
				New: []string{
					"CREATE TABLE {schema}.t (id int, a int)", "CREATE SEQUENCE {schema}.s AS int START WITH 1 INCREMENT BY 3", "CREATE SEQUENCE {schema}.s2 AS bigint START WITH 10 INCREMENT BY 1",
					"CREATE TRIGGER {schema}.trg ON {schema}.t AFTER INSERT, UPDATE AS BEGIN SET NOCOUNT ON; SELECT 'it''s'; END",
					"DISABLE TRIGGER {schema}.trg ON {schema}.t",
					"CREATE FUNCTION {schema}.f(@a int) RETURNS int AS BEGIN RETURN @a + 2; -- two\nEND",
					"CREATE PROCEDURE {schema}.p @a int, @b int = 3 AS SELECT {schema}.f(@a) + @b;",
					"CREATE PROCEDURE {schema}.q AS EXEC {schema}.p 1;",
				},
			},
			"what the app leaves to hand": {
				Old:    []string{"CREATE TABLE {schema}.t (id int, a int)"},
				New:    []string{"CREATE TABLE {schema}.t (id int, a int, twice AS a * 2, b int)"},
				ByHand: []string{"up table:t/column:twice", "back down table:t/column:twice"},
			},
			"names and text that would end a comment or a statement": {
				Old: []string{"CREATE TABLE {schema}.[a;\"]]b] (id int)"},
				New: []string{
					"CREATE TABLE {schema}.[a;\"]]b] (id int, [x\ny] varchar(20) DEFAULT '-- \n;')",
					"CREATE TABLE {schema}.[line\nDROP TABLE nothing;] (id int)",
					"CREATE INDEX part ON {schema}.[line\nDROP TABLE nothing;] (id) WHERE id > 0",
				},
				ByHand: []string{"up table:line\nDROP TABLE nothing;/index:part", "back down table:line\nDROP TABLE nothing;/index:part"},
			},
		},
	})
	if strings.Contains(name, "2019") {
		return
	}
	t.Run("an ordered columnstore says its order", func(t *testing.T) {
		enginetest.Try(t, db, "DROP TABLE IF EXISTS dbo.dbselect_ordered")
		t.Cleanup(func() { enginetest.Try(t, db, "DROP TABLE IF EXISTS dbo.dbselect_ordered") })
		enginetest.Exec(t, db, "CREATE TABLE dbo.dbselect_ordered (a int, b int)", "CREATE CLUSTERED COLUMNSTORE INDEX cci ON dbo.dbselect_ordered ORDER (b, a)")
		r, err := db.Relation(t.Context(), "dbo", "dbselect_ordered")
		if err != nil {
			t.Fatal(err)
		}
		if got := r.GetIndexes()[0].GetDefinition(); got != "CREATE CLUSTERED COLUMNSTORE INDEX [cci] ON [dbo].[dbselect_ordered] ORDER ([b], [a])" {
			t.Errorf("got %s", got)
		}
	})
}
