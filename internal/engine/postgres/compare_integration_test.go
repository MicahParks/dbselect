package postgres

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestCompare(t *testing.T) { eachServer(t, testCompare) }

func comparing(db engine.DB) enginetest.Comparing {
	return enginetest.Comparing{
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
		DBML: []string{"functions and procedures: cmp_touch", "indexes' included columns: cmp_t_qty_idx on cmp_t", "sequences: cmp_new_seq, cmp_seq", "triggers: cmp_trg on cmp_t", "views: cmp_new_v, cmp_v"},
		Made: []string{"enum:cmp state", "table:cmp_t/index:cmp_t_expr_idx", "table:cmp_types/index:cmp_types_key"},
		Types: []string{
			`CREATE TYPE {schema}."cmp state" AS ENUM ('new', 'it''s "done"', '1')`,
			`CREATE TABLE {schema}.cmp_types (id serial, part smallint, "Unit Price" numeric(10,2) DEFAULT -1.50, note text DEFAULT E'it''s\none',
				state {schema}."cmp state" DEFAULT 'new' NOT NULL, moods {schema}.cmp_mood[], tags text[] DEFAULT '{}', data jsonb DEFAULT '{"a": [1]}' NOT NULL,
				code varchar(20), fixed char(3), any_text varchar, made timestamptz(3) DEFAULT now(), local_time timestamp DEFAULT CURRENT_TIMESTAMP, hour time,
				span interval, ratio double precision, small real, ok boolean DEFAULT false NOT NULL, bits bit varying(5), key uuid DEFAULT gen_random_uuid(),
				search tsvector, size int4range, day date DEFAULT '2026-01-31', parent_id integer, amount numeric DEFAULT (1 + 2),
				CONSTRAINT cmp_types_pkey PRIMARY KEY (id, part), CONSTRAINT cmp_types_pair UNIQUE (part, code),
				CONSTRAINT cmp_types_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
				CONSTRAINT cmp_types_kind CHECK (code IN ('a', 'b') OR (part > 0 AND ratio IS NOT NULL)))`,
			"CREATE UNIQUE INDEX cmp_types_day ON {schema}.cmp_types (day)",
			"CREATE INDEX cmp_types_key ON {schema}.cmp_types USING hash (key)",
			`COMMENT ON COLUMN {schema}.cmp_types."Unit Price" IS E'it''s a \\ price\nper unit'`,
		},
		SourceOnly: []string{
			`CREATE TABLE {schema}.cmp_t (id integer PRIMARY KEY, parent_id integer, qty bigint DEFAULT 0, note varchar(40) DEFAULT 'n',
				kind varchar(10) NOT NULL, added varchar(20),
				CONSTRAINT cmp_t_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.cmp_parent (id) ON DELETE CASCADE,
				CONSTRAINT cmp_t_qty_check CHECK (qty >= 0))`,
			"CREATE INDEX cmp_t_note_index ON {schema}.cmp_t (note)",
			"CREATE INDEX cmp_t_qty_idx ON {schema}.cmp_t (qty) INCLUDE (note)",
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
	}
}

func testCompare(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	enginetest.CompareSuite(t, comparing(db))
	t.Run("clauses", func(t *testing.T) { enginetest.ClausesSuite(t, comparing(db), clausesIn(db)) })
	t.Run("kept snapshot", func(t *testing.T) {
		enginetest.KeptSnapshot(t, db, "dbselect_kept", []string{"DROP SCHEMA IF EXISTS {schema} CASCADE"})
	})
}

func clausesIn(db engine.DB) enginetest.Clauses {
	// NULLS NOT DISTINCT is 15's.
	distinct := " NULLS NOT DISTINCT"
	if major(db.Info().ServerVersion) < 15 {
		distinct = ""
	}
	return enginetest.Clauses{
		Source: []string{
			`CREATE TABLE {schema}.made (id integer GENERATED BY DEFAULT AS IDENTITY (START WITH 1000 INCREMENT BY 10), c text COLLATE "C" DEFAULT 'a', u integer, n integer, p integer,
				CONSTRAINT made_key PRIMARY KEY (id) DEFERRABLE, CONSTRAINT made_u UNIQUE` + distinct + ` (u) DEFERRABLE INITIALLY DEFERRED,
				CONSTRAINT made_p FOREIGN KEY (p) REFERENCES {schema}.cmp_parent (id) MATCH FULL ON DELETE CASCADE ON UPDATE CASCADE DEFERRABLE INITIALLY DEFERRED,
				CONSTRAINT made_n CHECK (n > 0) NO INHERIT) WITH (fillfactor=70)`,
			"ALTER TABLE {schema}.made ADD CONSTRAINT made_old CHECK (n < 100) NOT VALID",
			"CREATE INDEX made_n_idx ON {schema}.made (n) WITH (fillfactor = 70)",
			"CREATE UNIQUE INDEX made_nd ON {schema}.made (n) INCLUDE (c)" + distinct,
			"CREATE VIEW {schema}.made_v (a, b) WITH (security_barrier=true) AS SELECT id, c FROM {schema}.made",
			`CREATE TABLE {schema}.both (id integer GENERATED BY DEFAULT AS IDENTITY (INCREMENT BY 5), c text COLLATE "C", added text COLLATE "C", u integer, CONSTRAINT both_u UNIQUE (u) DEFERRABLE) WITH (fillfactor=70)`,
			"CREATE INDEX both_u_idx ON {schema}.both (u, id) WITH (fillfactor = 70)",
			"CREATE TABLE {schema}.numbered (id serial PRIMARY KEY)",
			"ALTER SEQUENCE {schema}.cmp_seq OWNED BY {schema}.both.u",
			"CREATE VIEW {schema}.both_v WITH (security_barrier=true) AS SELECT id FROM {schema}.both",
		},
		Target: []string{
			"CREATE TABLE {schema}.both (id integer GENERATED BY DEFAULT AS IDENTITY, c text, u integer, CONSTRAINT both_u UNIQUE (u))",
			"CREATE INDEX both_u_idx ON {schema}.both (u, id)",
			"CREATE VIEW {schema}.both_v AS SELECT id FROM {schema}.both",
		},
		Made: []string{"table:numbered", "sequence:numbered_id_seq", "table:made", "view:made_v", "table:both/column:added", "table:both/key:both_u", "table:both/index:both_u_idx", "view:both_v/query"},
		Hand: []string{"sequence:cmp_seq/owner", "table:both/column:id/beyond", "table:both/column:c/collation", "table:both/options"},
	}
}
