package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCompare(t *testing.T) { eachOwned(t, testCompare) }

func testCompare(t *testing.T, _, url string) {
	db := openAs(t, url, "dbselect")
	enginetest.CompareSuite(t, comparing(db))
	t.Run("clauses", func(t *testing.T) { enginetest.ClausesSuite(t, comparing(db), clauses) })
	t.Run("kept snapshot", func(t *testing.T) {
		enginetest.KeptSnapshot(t, db, "dbselect_kept", []string{
			"DROP VIEW IF EXISTS {schema}.noted", "DROP TABLE IF EXISTS {schema}.everything", "DROP TABLE IF EXISTS {schema}.parent",
			"DROP TABLE IF EXISTS {schema}.[odd ]] name.é]", "DROP FUNCTION IF EXISTS {schema}.add_two", "DROP PROCEDURE IF EXISTS {schema}.nothing",
			"DROP SEQUENCE IF EXISTS {schema}.tickets", "DROP SCHEMA IF EXISTS {schema}",
		})
	})
}

// comparing is a compare of two schemas of one database.
func comparing(db engine.DB) enginetest.Comparing {
	comment := func(value, column string) string {
		statement := "EXEC sys.sp_addextendedproperty @name = N'MS_Description', @value = N'" + value +
			"', @level0type = N'SCHEMA', @level0name = N'{schema}', @level1type = N'TABLE', @level1name = N'cmp_t'"
		if column != "" {
			statement += ", @level2type = N'COLUMN', @level2name = N'" + column + "'"
		}
		return statement
	}
	return enginetest.Comparing{
		Source:       db,
		Target:       db,
		SourceSchema: "dbselect_cmp_a",
		TargetSchema: "dbselect_cmp_b",
		Comments:     true,
		Sequences:    true,
		Drop: []string{
			dropTemporal, "DROP VIEW IF EXISTS {schema}.made_v", "DROP VIEW IF EXISTS {schema}.alike_v", "DROP TABLE IF EXISTS {schema}.made", "DROP TABLE IF EXISTS {schema}.alike",
			"DROP VIEW IF EXISTS {schema}.cmp_v", "DROP VIEW IF EXISTS {schema}.cmp_new_v", "DROP VIEW IF EXISTS {schema}.cmp_old_v",
			"DROP TABLE IF EXISTS {schema}.cmp_new", "DROP TABLE IF EXISTS {schema}.cmp_t", "DROP TABLE IF EXISTS {schema}.cmp_old",
			"DROP TABLE IF EXISTS {schema}.cmp_types", "DROP TABLE IF EXISTS {schema}.cmp_parent",
			"DROP SEQUENCE IF EXISTS {schema}.cmp_seq", "DROP SEQUENCE IF EXISTS {schema}.cmp_new_seq", "DROP SEQUENCE IF EXISTS {schema}.cmp_old_seq",
			"DROP SCHEMA IF EXISTS {schema}",
		},
		Setup: []string{
			"CREATE SCHEMA {schema}",
			"CREATE TABLE {schema}.cmp_parent (id int PRIMARY KEY, code varchar(20) NOT NULL)",
			"CREATE SEQUENCE {schema}.cmp_seq AS bigint START WITH 1 INCREMENT BY 1",
		},
		DBML: []string{"indexes' included columns: cmp_t_qty_idx on cmp_t", "partial indexes: cmp_t_expr_idx on cmp_t", "sequences: cmp_new_seq, cmp_seq", "triggers: cmp_trg on cmp_t", "views: cmp_new_v, cmp_v"},
		Types: []string{
			`CREATE TABLE {schema}.cmp_types (id bigint NOT NULL IDENTITY, part smallint NOT NULL, [Unit Price] decimal(10,2) DEFAULT -1.50, note nvarchar(40) DEFAULT N'it''s \ one',
				body nvarchar(max), code varchar(20), fixed char(3), made datetime2 DEFAULT sysutcdatetime(), at datetimeoffset(3), hour time, day date DEFAULT '2026-01-31',
				ok bit NOT NULL DEFAULT 0, [key] uniqueidentifier DEFAULT newid(), raw varbinary(16), ratio float, small real, cash money, amount int DEFAULT (1 + 2), parent_id int,
				CONSTRAINT cmp_types_pk PRIMARY KEY (id, part), CONSTRAINT cmp_types_pair UNIQUE (part, code),
				CONSTRAINT cmp_types_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
				CONSTRAINT cmp_types_kind CHECK (code IN ('a', 'b') OR (part > 0 AND ratio IS NOT NULL)))`,
			"CREATE UNIQUE INDEX cmp_types_day ON {schema}.cmp_types (day)",
		},
		SourceOnly: []string{
			`CREATE TABLE {schema}.cmp_t (id int PRIMARY KEY, parent_id int, qty bigint DEFAULT 0, note varchar(40) DEFAULT 'n',
				kind varchar(10) NOT NULL, added varchar(20),
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON DELETE CASCADE,
				CONSTRAINT cmp_t_qty_check CHECK (qty >= 0))`,
			"CREATE INDEX cmp_t_note_index ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_qty_idx ON {schema}.cmp_t (qty) INCLUDE (note)",
			// SQL Server indexes no expression: a filtered index the editor cannot make either.
			"CREATE INDEX cmp_t_expr_idx ON {schema}.cmp_t (note) WHERE note IS NOT NULL",
			"CREATE TRIGGER {schema}.cmp_trg ON {schema}.cmp_t AFTER INSERT, UPDATE AS SET NOCOUNT ON",
			comment("compared", ""),
			comment("the note", "note"),
			"CREATE VIEW {schema}.cmp_v AS SELECT id, note FROM {schema}.cmp_t WHERE note IS NOT NULL",
			`CREATE TABLE {schema}.cmp_new (id int IDENTITY PRIMARY KEY, label varchar(30) NOT NULL DEFAULT 'x', parent_id int,
				CONSTRAINT cmp_new_label_key UNIQUE (label), CONSTRAINT cmp_new_label_check CHECK (len(label) > 0),
				CONSTRAINT cmp_new_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id))`,
			"CREATE INDEX cmp_new_parent_idx ON {schema}.cmp_new (parent_id)",
			"CREATE VIEW {schema}.cmp_new_v AS SELECT id, label FROM {schema}.cmp_new",
			"ALTER SEQUENCE {schema}.cmp_seq INCREMENT BY 5",
			"CREATE SEQUENCE {schema}.cmp_new_seq AS int START WITH 1 INCREMENT BY 1 CACHE 10",
		},
		TargetOnly: []string{
			`CREATE TABLE {schema}.cmp_t (id int PRIMARY KEY, parent_id int, qty int DEFAULT 0, note varchar(40), kind varchar(10), gone int,
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id),
				CONSTRAINT cmp_t_qty_check CHECK (qty > 0))`,
			"CREATE INDEX cmp_t_note_idx ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_gone_idx ON {schema}.cmp_t (gone)",
			"CREATE TRIGGER {schema}.cmp_trg ON {schema}.cmp_t AFTER INSERT AS SET NOCOUNT ON",
			"CREATE VIEW {schema}.cmp_v AS SELECT id, note FROM {schema}.cmp_t",
			"CREATE TABLE {schema}.cmp_old (id int)",
			"CREATE VIEW {schema}.cmp_old_v AS SELECT id FROM {schema}.cmp_old",
			"CREATE SEQUENCE {schema}.cmp_old_seq AS bigint START WITH 1 INCREMENT BY 1",
		},
	}
}

var clauses = enginetest.Clauses{
	Source: []string{
		`CREATE TABLE {schema}.made (id int IDENTITY(1000, 10) CONSTRAINT made_pk PRIMARY KEY NONCLUSTERED, c varchar(20) COLLATE Latin1_General_BIN2 CONSTRAINT made_c DEFAULT 'a',
			s int SPARSE NULL, m varchar(20) MASKED WITH (FUNCTION = 'partial(1,"x",0)') NOT NULL, u int, n int, p int, t AS (n + 1) PERSISTED,
			CONSTRAINT made_u UNIQUE CLUSTERED (u), CONSTRAINT made_n CHECK NOT FOR REPLICATION (n > 0), CONSTRAINT made_p FOREIGN KEY (p) REFERENCES {schema}.cmp_parent (id))`,
		"ALTER TABLE {schema}.made NOCHECK CONSTRAINT made_p",
		"CREATE VIEW {schema}.made_v (a, b) WITH SCHEMABINDING AS SELECT id, c FROM {schema}.made",
		`CREATE TABLE {schema}.alike (id int IDENTITY(1000, 10) CONSTRAINT alike_pk PRIMARY KEY NONCLUSTERED, c varchar(20) COLLATE Latin1_General_BIN2,
			s int SPARSE NULL, m varchar(20) MASKED WITH (FUNCTION = 'default()'), u int, added varchar(5) COLLATE Latin1_General_BIN2 MASKED WITH (FUNCTION = 'default()'), t AS (u + 1) PERSISTED,
			CONSTRAINT alike_u UNIQUE CLUSTERED (u))`,
		"CREATE UNIQUE INDEX alike_i ON {schema}.alike (s) WITH (IGNORE_DUP_KEY = ON)",
		"CREATE VIEW {schema}.alike_v (a, b) WITH SCHEMABINDING AS SELECT id, c FROM {schema}.alike",
	},
	Target: []string{
		`CREATE TABLE {schema}.alike (id int IDENTITY CONSTRAINT alike_pk PRIMARY KEY, c varchar(20), s int, m varchar(20), u int, t AS (u + 1), CONSTRAINT alike_u UNIQUE (u))`,
		"CREATE UNIQUE INDEX alike_i ON {schema}.alike (s)",
		"CREATE VIEW {schema}.alike_v (b, a) AS SELECT id, c FROM {schema}.alike",
	},
	Made: []string{"table:made", "view:made_v", "table:alike/column:added", "table:alike/key:alike_pk", "table:alike/key:alike_u", "view:alike_v/query"},
	Hand: []string{
		"table:made/column:t", "table:made/check:made_n", "table:made/foreign-key:made_p",
		"table:alike/index:alike_i", "table:alike/column:id/beyond", "table:alike/column:c/collation", "table:alike/column:s/beyond", "table:alike/column:m/beyond", "table:alike/column:t/beyond",
	},
}
