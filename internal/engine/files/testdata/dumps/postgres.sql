\set ON_ERROR_STOP on
SET client_min_messages = warning;
SET search_path = public;
SELECT current_setting('server_version_num')::int >= 160000 AS v16, current_setting('server_version_num')::int >= 170000 AS v17, current_setting('server_version_num')::int >= 180000 AS v18 \gset
CREATE EXTENSION hstore;
CREATE EXTENSION citext;
CREATE EXTENSION postgres_fdw;
CREATE SCHEMA app;
COMMENT ON SCHEMA app IS 'the app''s; its own';
CREATE SCHEMA "Odd Schema";

CREATE TYPE app.mood AS ENUM ('glad', 'it''s fine', 'so, so', 'back\slash');
CREATE TYPE app.point3 AS (x int, y numeric(10,3), label text);
CREATE DOMAIN app.positive AS int CHECK (VALUE > 0);
CREATE DOMAIN app.short_text AS varchar(20) DEFAULT 'none';
CREATE TYPE app.float_span AS RANGE (subtype = float8, subtype_diff = float8mi);

CREATE TABLE app.everything (
    id int PRIMARY KEY,
    small smallint, whole integer, big bigint,
    exact numeric, money_like numeric(12,2), whole_exact numeric(30,0), long_exact numeric(50,40), single real, twice double precision,
    price money,
    yes boolean,
    fixed char(5), varied varchar(30), long_text text, one "char", an_name name, ci citext,
    bytes bytea,
    day date, at time, at_zone timetz, stamp timestamp, stamp_zone timestamptz, stamp_short timestamptz(0), span interval,
    unique_id uuid,
    doc json, docb jsonb, path jsonpath, markup xml,
    bits bit(8), many_bits bit varying(20),
    host inet, net cidr, mac macaddr, mac8 macaddr8,
    spot point, straight line, piece lseg, square box, way path, shape polygon, ring circle,
    words tsvector, looked tsquery,
    lsn pg_lsn, snap pg_snapshot, object oid, class regclass, tid tid, xid8 xid8,
    whole_span int4range, big_span int8range, num_span numrange, stamp_span tsrange, stamp_zone_span tstzrange, day_span daterange, own_span app.float_span,
    spans int4multirange,
    ints int[], texts text[], grid int[][], times timestamptz[], blobs bytea[], moods app.mood[], docs jsonb[],
    feeling app.mood, spot3 app.point3, spots3 app.point3[], count_of app.positive, brief app.short_text,
    pairs hstore
);
INSERT INTO app.everything (id) VALUES (1);
INSERT INTO app.everything VALUES (
    2, 32767, 2147483647, 9223372036854775807,
    1234567890123456789012345678901234567890.0123456789, 1.50, 123456789012345678901234567890, 1234567890.1234567890123456789012345678901234567890, 3.4028235e38, 1.7976931348623157e308,
    '$1,234.50', true, 'ab', 'varied', 'long', 'x', 'a_name', 'MiXeD',
    '\x00010203ff', '2026-01-31', '15:04:05.123456', '15:04:05+02', '2026-01-31 15:04:05.123456', '2026-01-31 15:04:05.123456+02', '2026-01-31 15:04:05+02', '1 year 2 mons 3 days 04:05:06.789',
    'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', '{"a" : [1, 2.50, null], "b":"\u00e9\n"}', '{"a": [1, 2.50, null], "b": "tab\there"}', '$.a[*] ? (@ > 1)', '<a b="c">text &amp; more</a>',
    B'10110011', B'101', '192.168.1.5/24', '10.0.0.0/8', '08:00:2b:01:02:03', '08:00:2b:01:02:03:04:05',
    '(1.5,-2)', '{1,2,3}', '[(0,0),(1,1)]', '((0,0),(1,1))', '[(0,0),(1,1),(2,0)]', '((0,0),(1,1),(2,0))', '<(1,2),3>',
    'fat:1A cat:2B ''it''''s'':3', 'fat & (rat | !cat)', '16/B374D848', '10:20:10,14,15', 4294967295, 'pg_class', '(0,1)', '18446744073709551615',
    '[1,10)', '(,5]', '[1.5,2.5]', '["2026-01-01 00:00:00","2026-02-01 00:00:00")', '["2026-01-01 00:00:00+00",)', '[2026-01-01,2026-02-01)', '[1.5,2.5)',
    '{[1,3),[5,8)}',
    '{1,NULL,3}', ARRAY['plain', 'with "quotes"', 'a,b', 'back\slash', NULL, 'NULL', '', E'line\nbreak'], '{{1,2},{3,4}}', '{"2026-01-31 00:00:00+00",infinity}', ARRAY['\x00ff'::bytea, NULL], '{glad,"it''s fine"}', ARRAY['{"a": "b\"c"}'::jsonb],
    'it''s fine', ROW(1, 2.500, 'a "label", (odd)'), ARRAY[ROW(1, NULL, 'x,y')::app.point3, NULL], 7, 'short',
    'a=>1, "b c"=>NULL, "d\"e"=>"f''g"'
);
INSERT INTO app.everything (id, small, whole, big, exact, money_like, whole_exact, long_exact, single, twice, price, yes, fixed, varied, long_text, bytes, day, stamp, stamp_zone, span, docb, docs, ints, whole_span, spans, pairs, words)
    VALUES (3, -32768, -2147483648, -9223372036854775808, 'NaN', -0.01, -1, -0.0000000000000000000000000000000000000001, 'NaN', 'NaN', '-$0.01', false, '', '', '', '', 'infinity', 'infinity', 'infinity', '-1 days -00:00:00.000001', '""', '{}', '{}', 'empty', '{}', '', '');
INSERT INTO app.everything (id, exact, single, twice, day, stamp, stamp_zone, at, span, docb)
    VALUES (4, 'Infinity', 'Infinity', '-Infinity', '-infinity', '-infinity', '-infinity', '24:00:00', '-178000000 years', 'null'),
           (5, '-Infinity', '-0', '5e-324', '4713-01-01 BC', '4713-01-01 00:00:00 BC', '0044-03-15 12:00:00+00 BC', '00:00:00', '0', '1e400'),
           (6, 0.00000000000000000001, 1.17549435e-38, 0.1, '5874897-12-31', '294276-12-31 23:59:59.999999', '294276-12-31 23:59:59.999999+00', '23:59:59.999999', '178000000 years', 'false'),
           (7, 100000000000000000000, 0.1, 100000000000000000000, '0001-01-01', '0001-01-01 00:00:00', '1883-11-18 12:03:58+00', '12:00:00', '1.5 seconds', '[]'),
           (8, 1.10, 1e15, 123456789012345680, '1999-12-31', '1999-12-31 23:59:59.1', '1999-12-31 23:59:59.10+00', '12:00:00.100', '-3 days', '{}');
\if :v17
INSERT INTO app.everything (id, span) VALUES (9, 'infinity'), (10, '-infinity');
\endif

CREATE TABLE app.texts (id int PRIMARY KEY, name text NOT NULL, value text);
COMMENT ON TABLE app.texts IS 'text that looks like SQL; CREATE TABLE x (y int);';
COMMENT ON COLUMN app.texts.value IS 'it''s
two lines';
INSERT INTO app.texts VALUES
    (1, 'null', NULL), (2, 'empty', ''), (3, 'null word', 'NULL'), (4, 'copy null', '\N'), (5, 'end', '\.'),
    (6, 'end in lines', E'before\n\\.\nafter'), (7, 'end first', E'\\.\nafter'), (8, 'tab', E'a\tb\t'), (9, 'breaks', E'\r\n\n\r'), (10, 'slashes', E'\\ \\\\ \\t \\n \\x41 \\101'),
    (11, 'controls', E'\x01\x02\x07\x08\x0b\x0c\x1b\x1f\x7f'), (12, 'rows', '),('), (13, 'statement', '''); DROP TABLE x; --'), (14, 'complete', '-- PostgreSQL database dump complete'),
    (15, 'complete line', E'\n--\n-- PostgreSQL database dump complete\n--\n\n'), (16, 'copy', E'\nCOPY app.texts (id, name, value) FROM stdin;\n1\tx\ty\n\\.\n'), (17, 'quotes', '''"`$$$tag$'), (18, 'comment', '/* never closed'),
    (19, 'unicode', 'Zürich 東京 🚲 e' || U&'\0301' || ' ' || U&'\200B\2028\FEFF'), (20, 'spaces', '   '), (21, 'psql', E'\n\\connect postgres\n\\! touch /tmp/never\n'), (22, 'insert', E'\nINSERT INTO app.texts VALUES (99, ''no'', ''no'');\n'),
    (23, 'long', repeat('a long value; ', 30000)), (24, 'semicolons', ';;;'), (25, 'dollars', '$1 $body$ x $body$'), (26, 'double', 'it''''s'), (27, 'trailing', 'ends with \'), (28, 'percent', '%s %d \n');

CREATE TABLE app.bytes (id int PRIMARY KEY, value bytea);
INSERT INTO app.bytes SELECT i, decode(lpad(to_hex(i), 2, '0'), 'hex') FROM generate_series(0, 255) i;
INSERT INTO app.bytes SELECT 256, string_agg(decode(lpad(to_hex(i), 2, '0'), 'hex'), '' ORDER BY i) FROM generate_series(0, 255) i;
INSERT INTO app.bytes VALUES (257, ''), (258, NULL), (259, convert_to('\x41', 'UTF8'));

CREATE TABLE app."Orders" (id int PRIMARY KEY, "Total" numeric(10,2));
CREATE TABLE app.orders (id int PRIMARY KEY, customer_id int NOT NULL, total numeric(10,2), note text);
CREATE TABLE app.customers (id int PRIMARY KEY, name text NOT NULL UNIQUE);
INSERT INTO app."Orders" VALUES (1, 10.00), (2, 9.00), (3, 100.50);
INSERT INTO app.customers VALUES (1, 'Ann'), (2, 'Zoë'), (3, 'O''Brien');
INSERT INTO app.orders VALUES (1, 1, 1.50, 'first'), (2, 1, 20.00, NULL), (3, 3, 9.10, '');
ALTER TABLE app.orders ADD CONSTRAINT orders_customer FOREIGN KEY (customer_id) REFERENCES app.customers (id) ON DELETE CASCADE;
CREATE INDEX orders_lower ON app.orders (lower(note)) WHERE note <> 'a;b';

CREATE TABLE "Odd Schema"."it's a ""table""; (odd), 東京" (
    "select" int PRIMARY KEY, "a.b" text, "with ""quotes"" and 'more'" text, "UPPER" text, "Zürich" text, U&"tab\0009here" text, U&"line\000Abreak" text, "ends, (with) -- comment" text, "back\slash" text
);
INSERT INTO "Odd Schema"."it's a ""table""; (odd), 東京" VALUES (1, 'dot', 'quotes', 'upper', 'umlaut', 'tab', 'break', 'comment', 'slash'), (2, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL);
CREATE TABLE "Odd Schema".orders (id bigint GENERATED ALWAYS AS IDENTITY, "WHERE" text);
INSERT INTO "Odd Schema".orders ("WHERE") VALUES ('another schema''s'), ('orders');
CREATE TABLE public.orders (id serial, "from" text DEFAULT 'a;b'::text);
INSERT INTO public.orders ("from") VALUES (DEFAULT), ('public');

CREATE TABLE app.made (price numeric(10,2), id int PRIMARY KEY, total numeric(12,2) GENERATED ALWAYS AS (price * quantity) STORED, quantity int, label text GENERATED ALWAYS AS (upper(note)) STORED, note text);
\if :v18
CREATE TABLE app.made_virtual (id int, twice int GENERATED ALWAYS AS (id * 2) VIRTUAL, note text);
INSERT INTO app.made_virtual VALUES (1, DEFAULT, 'a'), (2, DEFAULT, NULL);
\endif
INSERT INTO app.made (price, id, quantity, note) VALUES (1.50, 1, 2, 'x'), (NULL, 2, NULL, NULL), (0.10, 3, 3, '');

CREATE TABLE app.dropped (gone int, kept text, also_gone text, last int);
INSERT INTO app.dropped VALUES (1, 'kept', 'gone', 2);
ALTER TABLE app.dropped DROP COLUMN gone, DROP COLUMN also_gone;

CREATE TABLE app.measures (day date NOT NULL, sensor int NOT NULL, value double precision, PRIMARY KEY (day, sensor)) PARTITION BY RANGE (day);
CREATE TABLE app.measures_2025 PARTITION OF app.measures FOR VALUES FROM ('2025-01-01') TO ('2026-01-01');
CREATE TABLE app.measures_2026 PARTITION OF app.measures FOR VALUES FROM ('2026-01-01') TO ('2027-01-01') PARTITION BY LIST (sensor);
CREATE TABLE app.measures_2026_one PARTITION OF app.measures_2026 FOR VALUES IN (1);
CREATE TABLE app.measures_2026_rest PARTITION OF app.measures_2026 DEFAULT;
CREATE TABLE app.measures_other PARTITION OF app.measures DEFAULT;
INSERT INTO app.measures SELECT date '2024-12-01' + i, i % 3, i / 10.0 FROM generate_series(0, 799) i;

CREATE TABLE app.ancestor (id int, note text);
CREATE TABLE app.heir (extra int) INHERITS (app.ancestor);
INSERT INTO app.ancestor VALUES (1, 'its own'), (2, NULL);
INSERT INTO app.heir VALUES (3, 'the heir''s', 30);

CREATE TABLE app.empty (id int PRIMARY KEY, value text);
CREATE TABLE app.no_columns ();
INSERT INTO app.no_columns DEFAULT VALUES;
INSERT INTO app.no_columns DEFAULT VALUES;
INSERT INTO app.no_columns DEFAULT VALUES;
CREATE UNLOGGED TABLE app.unlogged (id int);
INSERT INTO app.unlogged VALUES (1);

CREATE TABLE app.many (id bigint PRIMARY KEY, customer text, amount numeric(14,4), at timestamptz, note text);
INSERT INTO app.many SELECT i, 'customer ' || i % 997, (i * 37 % 100003) / 7.0, timestamptz '2026-01-01 00:00:00+00' + i * interval '1 minute', CASE i % 5 WHEN 0 THEN NULL WHEN 1 THEN '' WHEN 2 THEN E'tab\tand\nline ' || i ELSE 'note ' || i END FROM generate_series(1, 40000) i;

CREATE VIEW app.big_orders AS SELECT o.id, c.name, o.total FROM app.orders o JOIN app.customers c ON c.id = o.customer_id WHERE o.total > 5 AND c.name <> 'a;b';
COMMENT ON VIEW app.big_orders IS 'orders over five';
CREATE MATERIALIZED VIEW app.totals AS SELECT customer_id, sum(total) AS total FROM app.orders GROUP BY 1;
CREATE UNIQUE INDEX totals_customer ON app.totals (customer_id);
CREATE SEQUENCE app.counter INCREMENT 5 MINVALUE -10 START 100 CACHE 3 CYCLE;
SELECT nextval('app.counter'), nextval('app.counter');

CREATE FUNCTION app.touch() RETURNS trigger LANGUAGE plpgsql AS $body$
BEGIN
    -- A comment; with a $$ in it, and a quote '
    IF NEW.note = 'x;y' THEN RAISE NOTICE '%;', $$two; statements$$; END IF;
    RETURN NEW;
END;
$body$;
CREATE TRIGGER orders_touch BEFORE UPDATE ON app.orders FOR EACH ROW WHEN (OLD.note IS DISTINCT FROM 'a;b') EXECUTE FUNCTION app.touch();
CREATE FUNCTION app.next(a int, b text DEFAULT 'x;y') RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT 1; SELECT CASE WHEN a > 0 THEN a + 1 ELSE 0 END; END;
CREATE FUNCTION app.next(a text) RETURNS text LANGUAGE sql AS 'SELECT a || ''; next''';
CREATE PROCEDURE app.tidy(INOUT n int) LANGUAGE plpgsql AS $$ BEGIN DELETE FROM app.empty; n := 1; END; $$;
CREATE AGGREGATE app.total_of(numeric) (SFUNC = numeric_add, STYPE = numeric, INITCOND = '0');
CREATE OPERATOR app.### (LEFTARG = int, RIGHTARG = int, FUNCTION = int4pl);
CREATE CAST (app.mood AS int) WITH INOUT;
CREATE COLLATION app.by_german (provider = icu, locale = 'de-DE');
CREATE STATISTICS app.many_statistics (dependencies) ON customer, amount FROM app.many;
CREATE RULE empty_never AS ON DELETE TO app.empty DO INSTEAD (SELECT 1; SELECT 2);
ALTER TABLE app.customers ENABLE ROW LEVEL SECURITY;
CREATE POLICY customers_all ON app.customers USING (name <> ';');
ALTER TABLE app.many ADD CONSTRAINT many_amount CHECK (amount < 1000000) NOT VALID;
ALTER TABLE app.texts REPLICA IDENTITY FULL;
ALTER TABLE app.texts ALTER COLUMN value SET STATISTICS 500, ALTER COLUMN value SET STORAGE EXTERNAL;
CREATE PUBLICATION open_dumps_changes FOR TABLE app.orders;
CREATE FUNCTION app.watched() RETURNS event_trigger LANGUAGE plpgsql AS 'BEGIN NULL; END';
CREATE EVENT TRIGGER open_dumps_watch ON ddl_command_end WHEN TAG IN ('CREATE TABLE') EXECUTE FUNCTION app.watched();

SELECT lo_from_bytea(0, convert_to(repeat('a large object ', 2000), 'UTF8'));

-- What holds a secret, or is the whole server's.
CREATE ROLE open_dumps_role LOGIN PASSWORD 'Secret-of-the-role';
COMMENT ON ROLE open_dumps_role IS 'a role; with a comment';
GRANT USAGE ON SCHEMA app TO open_dumps_role;
GRANT SELECT, UPDATE (note) ON app.orders TO open_dumps_role;
ALTER DEFAULT PRIVILEGES IN SCHEMA app GRANT SELECT ON TABLES TO open_dumps_role;
CREATE SERVER elsewhere FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host 'elsewhere.invalid', dbname 'other');
CREATE USER MAPPING FOR dbselect SERVER elsewhere OPTIONS (user 'remote', password 'Secret-of-the-mapping');
CREATE USER MAPPING FOR open_dumps_role SERVER elsewhere OPTIONS (user 'other', password 'Secret-of-the-mapping; it''s');
CREATE FOREIGN TABLE app.far (id int, value text) SERVER elsewhere OPTIONS (table_name 'far');
CREATE SUBSCRIPTION open_dumps_subscription CONNECTION 'host=elsewhere.invalid user=remote password=Secret-of-the-subscription dbname=other' PUBLICATION theirs WITH (connect = false, slot_name = NONE, enabled = false);
ANALYZE app.many;
