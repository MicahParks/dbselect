CREATE SCHEMA {schema}

CREATE TYPE {schema}.mood AS ENUM ('it''s fine', 'a|b', '"quoted"', '')

CREATE SEQUENCE {schema}.tickets AS integer INCREMENT BY 5 MINVALUE 10 MAXVALUE 9000 START WITH 20 CYCLE

COMMENT ON SEQUENCE {schema}.tickets IS 'numbers a customer reads'

CREATE FUNCTION {schema}.touch() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.note := coalesce(NEW.note, ''); -- a semicolon; and a quote '
  RETURN NEW;
END$$

CREATE FUNCTION {schema}.add(a integer, b integer DEFAULT 2) RETURNS integer LANGUAGE sql IMMUTABLE AS 'SELECT a + b'

CREATE FUNCTION {schema}.add(a text, b text) RETURNS text LANGUAGE sql AS 'SELECT a || b'

CREATE PROCEDURE {schema}.nothing() LANGUAGE sql AS 'SELECT 1'

CREATE TABLE {schema}.parent (id integer PRIMARY KEY, code varchar(20) NOT NULL UNIQUE)

CREATE TABLE {schema}.everything (id bigint GENERATED ALWAYS AS IDENTITY, part smallint, "Unit Price" numeric(10,2) DEFAULT -1.50,
  note text DEFAULT E'it''s\none', state {schema}.mood DEFAULT 'a|b' NOT NULL, moods {schema}.mood[], tags text[] DEFAULT '{}',
  data jsonb DEFAULT '{"a": [1]}' NOT NULL, ticket integer DEFAULT nextval('{schema}.tickets'), made timestamptz(3) DEFAULT now(),
  parent_id integer, total numeric GENERATED ALWAYS AS (part * 2) STORED, during tstzrange,
  CONSTRAINT everything_pkey PRIMARY KEY (id, part), CONSTRAINT everything_pair UNIQUE (part, note),
  CONSTRAINT everything_parent_fk FOREIGN KEY (parent_id) REFERENCES {schema}.parent (id) ON UPDATE CASCADE ON DELETE SET NULL,
  CONSTRAINT everything_kind CHECK (note IN ('a', 'b') OR (part > 0 AND ticket IS NOT NULL)),
  CONSTRAINT everything_during EXCLUDE USING gist (during WITH &&)) WITH (fillfactor = 70)

CREATE UNIQUE INDEX everything_day ON {schema}.everything (made) WHERE part > 0

CREATE INDEX everything_lower ON {schema}.everything (lower(note)) INCLUDE (part)

CREATE INDEX everything_data ON {schema}.everything USING gin (data)

COMMENT ON TABLE {schema}.everything IS E'one line\nand another\r\n\twith a tab, "quotes", a \\ and é ✓'

COMMENT ON COLUMN {schema}.everything."Unit Price" IS 'in <euros> & cents'

COMMENT ON INDEX {schema}.everything_day IS 'one a day'

CREATE TRIGGER everything_touch BEFORE INSERT OR UPDATE ON {schema}.everything FOR EACH ROW WHEN (NEW.part > 0) EXECUTE FUNCTION {schema}.touch()

CREATE TRIGGER everything_off AFTER DELETE ON {schema}.everything FOR EACH ROW EXECUTE FUNCTION {schema}.touch()

ALTER TABLE {schema}.everything DISABLE TRIGGER everything_off

CREATE TABLE {schema}."odd "" name.é" (" a b" integer, "SELECT" text)

CREATE TABLE {schema}.days (id integer, day date NOT NULL) PARTITION BY RANGE (day)

CREATE TABLE {schema}.days_2026 PARTITION OF {schema}.days FOR VALUES FROM ('2026-01-01') TO ('2027-01-01')

CREATE VIEW {schema}.noted WITH (security_barrier = true) AS SELECT id, note FROM {schema}.everything WHERE note IS NOT NULL

COMMENT ON VIEW {schema}.noted IS 'the noted'

CREATE MATERIALIZED VIEW {schema}.counted AS SELECT state, count(*) AS n FROM {schema}.everything GROUP BY state

CREATE UNIQUE INDEX counted_state ON {schema}.counted (state)
