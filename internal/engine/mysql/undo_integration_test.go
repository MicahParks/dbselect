package mysql

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestUndo(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			enginetest.Undo(t, enginetest.Undos{
				DB:      open(t, server.env, false).wrap(),
				Schema:  schema,
				Touched: "touched",
				Zoned:   "moment",
				Time:    "2026-07-04 12:00:00",
				Drop:    []string{"DROP TABLE IF EXISTS undo_kids", "DROP TABLE IF EXISTS undo_rows", "DROP TABLE IF EXISTS undo_stamped"},
				Setup: []string{
					`CREATE TABLE undo_rows (id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY, name VARCHAR(20) NOT NULL UNIQUE, note LONGTEXT, f4 FLOAT, f8 DOUBLE, n DECIMAL(40,20),
						js JSON, moment TIMESTAMP(6) NULL, dt DATETIME(3), d DATE, tm TIME(6), y YEAR, vb VARBINARY(10), raw BLOB, bin BINARY(4), b1 BIT(1), b10 BIT(10), e ENUM('x','y'),
						s SET('p','q'), c CHAR(5), pt POINT, big BIGINT UNSIGNED, touched TIMESTAMP(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
						g VARCHAR(30) GENERATED ALWAYS AS (CONCAT(name, '!')) STORED)`,
					`INSERT INTO undo_rows (name, note, f4, f8, n, js, moment, dt, d, tm, y, vb, raw, bin, b1, b10, e, s, c, pt, big) VALUES
						('a', REPEAT('long é ', 5000), 16777217.123, 0.1e0 + 0.2e0, 12345678901234567890.12345678901234567890, '{"b": 9007199254740993, "a": [1.0]}', '2026-11-01 06:30:00.123456',
						 '2026-03-08 02:30:00.001', '1000-01-01', '-838:59:58.999999', 1901, x'00ff5c', x'0001', x'0a', b'1', b'1000000001', 'y', 'p,q', 'ab', ST_GeomFromText('POINT(1.5 0.1)'), 18446744073709551615),
						('b', '', 1.17549e-38, -0.0, 0, 'null', '2038-01-19 03:14:07', '9999-12-31 23:59:59.999', '9999-12-31', '838:59:59', 0, '', '', '', b'0', b'0', 'x', '', '', ST_GeomFromText('POINT(0 0)'), 0),
						('c', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL),
						('d', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL)`,
					"CREATE TABLE undo_kids (id BIGINT NOT NULL PRIMARY KEY, row_id BIGINT NOT NULL, FOREIGN KEY (row_id) REFERENCES undo_rows (id) ON DELETE CASCADE)",
					"INSERT INTO undo_kids VALUES (1, 4)",
					"CREATE TABLE undo_stamped (id BIGINT NOT NULL PRIMARY KEY, name VARCHAR(20), stamp VARCHAR(200))",
					"INSERT INTO undo_stamped VALUES (1, 'a', 'first')",
					"CREATE TRIGGER undo_stamp BEFORE UPDATE ON undo_stamped FOR EACH ROW SET NEW.stamp = CONCAT('stamped ', COALESCE(NEW.stamp, ''))",
				},
			})
		})
	}
}
