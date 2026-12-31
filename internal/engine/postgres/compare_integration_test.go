package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCompare(t *testing.T) { eachServer(t, testCompare) }

func testCompare(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	enginetest.CompareSuite(t, enginetest.Comparing{
		Source:       db,
		Target:       db,
		SourceSchema: "dbselect_cmp_a",
		TargetSchema: "dbselect_cmp_b",
		Comments:     true,
		Sequences:    true,
		Drop:         []string{"DROP SCHEMA IF EXISTS {schema} CASCADE"},
		Setup: []string{
			"CREATE SCHEMA {schema}",
			"CREATE FUNCTION {schema}.cmp_touch() RETURNS trigger LANGUAGE plpgsql AS $$BEGIN NEW.qty := coalesce(NEW.qty, 0); RETURN NEW; END$$",
			"CREATE TABLE {schema}.cmp_parent (id integer PRIMARY KEY, code varchar(20) NOT NULL)",
			"CREATE SEQUENCE {schema}.cmp_seq",
			"CREATE TYPE {schema}.cmp_mood AS ENUM ('it''s fine', 'a|b')",
		},
		SourceOnly: []string{
			`CREATE TABLE {schema}.cmp_t (id integer PRIMARY KEY, parent_id integer, qty bigint DEFAULT 0, note varchar(40) DEFAULT 'n',
				kind varchar(10) NOT NULL, added varchar(20),
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON DELETE CASCADE,
				CONSTRAINT cmp_t_qty_check CHECK (qty >= 0))`,
			"CREATE INDEX cmp_t_note_index ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_qty_idx ON {schema}.cmp_t (qty)",
			"CREATE INDEX cmp_t_expr_idx ON {schema}.cmp_t (lower(note))",
			"CREATE TRIGGER cmp_trg BEFORE INSERT OR UPDATE ON {schema}.cmp_t FOR EACH ROW EXECUTE FUNCTION {schema}.cmp_touch()",
			"COMMENT ON TABLE {schema}.cmp_t IS 'compared'",
			"COMMENT ON COLUMN {schema}.cmp_t.note IS 'the note'",
			"CREATE VIEW {schema}.cmp_v AS SELECT id, note FROM {schema}.cmp_t WHERE note IS NOT NULL",
			`CREATE TABLE {schema}.cmp_new (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, label varchar(30) NOT NULL DEFAULT 'x',
				parent_id integer REFERENCES {schema}.cmp_parent (id),
				CONSTRAINT cmp_new_label_key UNIQUE (label), CONSTRAINT cmp_new_label_check CHECK (length(label) > 0))`,
			"CREATE INDEX cmp_new_parent_idx ON {schema}.cmp_new (parent_id)",
			"COMMENT ON TABLE {schema}.cmp_new IS 'new'",
			"CREATE VIEW {schema}.cmp_new_v AS SELECT id, label FROM {schema}.cmp_new",
			"ALTER SEQUENCE {schema}.cmp_seq INCREMENT BY 5",
			"CREATE SEQUENCE {schema}.cmp_new_seq",
		},
		TargetOnly: []string{
			`CREATE TABLE {schema}.cmp_t (id integer PRIMARY KEY, parent_id integer, qty integer DEFAULT 0, note varchar(40),
				kind varchar(10), gone integer,
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id),
				CONSTRAINT cmp_t_qty_check CHECK (qty > 0))`,
			"CREATE INDEX cmp_t_note_idx ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_gone_idx ON {schema}.cmp_t (gone)",
			"CREATE TRIGGER cmp_trg BEFORE INSERT ON {schema}.cmp_t FOR EACH ROW EXECUTE FUNCTION {schema}.cmp_touch()",
			"CREATE VIEW {schema}.cmp_v AS SELECT id, note FROM {schema}.cmp_t",
			"CREATE TABLE {schema}.cmp_old (id integer)",
			"CREATE VIEW {schema}.cmp_old_v AS SELECT id FROM {schema}.cmp_old",
			"CREATE SEQUENCE {schema}.cmp_old_seq",
		},
	})
}
