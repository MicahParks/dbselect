package postgres

import (
	"net/url"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestUndo(t *testing.T) {
	eachServer(t, func(t *testing.T, server string) {
		db := testDB(t, server).wrap()
		// A session of its own zone, and formats that lose what a value holds, which an undo reads and writes past. A
		// pooler takes no such parameter.
		if !serverOf(server).pooler {
			at, err := url.Parse(server)
			if err != nil {
				t.Fatal(err)
			}
			query := at.Query()
			query.Set("TimeZone", "America/New_York")
			query.Set("DateStyle", "SQL,DMY")
			query.Set("extra_float_digits", "0")
			at.RawQuery = query.Encode()
			db = testDB(t, at.String()).wrap()
		}
		enginetest.Undo(t, enginetest.Undos{
			DB:     db,
			Schema: db.Info().DefaultSchema,
			Zoned:  "moment",
			Time:   "2026-07-04 12:00:00",
			Drop:   []string{"DROP TABLE IF EXISTS undo_kids, undo_rows, undo_stamped", "DROP FUNCTION IF EXISTS undo_stamp"},
			Setup: []string{
				`CREATE TABLE undo_rows (id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text NOT NULL UNIQUE, note text, f4 real, f8 double precision,
					n numeric, js json, jb jsonb, moment timestamptz, ts timestamp, d date, tm time, iv interval, raw bytea, arr text[], u uuid, b boolean, c char(5),
					vc varchar(9), ip inet, r int4range, m money, g text GENERATED ALWAYS AS (name || '!') STORED)`,
				`INSERT INTO undo_rows (name, note, f4, f8, n, js, jb, moment, ts, d, tm, iv, raw, arr, u, b, c, vc, ip, r, m) VALUES
					('a', repeat('long é ', 5000), 0.1, 0.1::float8 + 0.2::float8, 12345678901234567890.12345678901234567890, '{"b":  1, "a": 1e400, "b": 2}', '{"b": 9007199254740993}',
					 '2026-11-01 01:30:00.123456-05', '2026-03-08 02:30:00.000001', '0044-03-15 BC', '23:59:59.999999', '1 mon -3 days 04:05:06.789', '\x00ff5c', '{a,NULL,"b \"c\"",""}',
					 '00112233-4455-6677-8899-aabbccddeeff', true, 'ab', ' x ', '10.0.0.1/8', '[1,5)', 12.34),
					('b', '', 'NaN', '-Infinity', 'NaN', '[]', 'null', 'infinity', '-infinity', 'infinity', '00:00', '-1 day', '', '{}', '00000000-0000-0000-0000-000000000000', false, '', '', '::1', 'empty', -0.01),
					('c', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
					('d', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL)`,
				"CREATE TABLE undo_kids (id bigint PRIMARY KEY, row_id bigint NOT NULL REFERENCES undo_rows (id) ON DELETE CASCADE)",
				"INSERT INTO undo_kids VALUES (1, 4)",
				"CREATE TABLE undo_stamped (id bigint PRIMARY KEY, name text, stamp text)",
				"INSERT INTO undo_stamped VALUES (1, 'a', 'first')",
				"CREATE FUNCTION undo_stamp() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.stamp := 'stamped ' || coalesce(NEW.stamp, ''); RETURN NEW; END $$",
				"CREATE TRIGGER undo_stamp BEFORE UPDATE ON undo_stamped FOR EACH ROW EXECUTE FUNCTION undo_stamp()",
			},
		})
	})
}
