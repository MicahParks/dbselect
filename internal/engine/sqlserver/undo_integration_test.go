package sqlserver

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestUndo(t *testing.T) {
	eachServer(t, func(t *testing.T, _, url string) {
		enginetest.Undo(t, enginetest.Undos{
			DB:     openAs(t, url, "dbselect"),
			Schema: "dbo",
			Drop:   []string{"DROP TABLE IF EXISTS undo_kids", "DROP TABLE IF EXISTS undo_rows", "DROP TABLE IF EXISTS undo_stamped"},
			Setup: []string{
				`CREATE TABLE undo_rows (id BIGINT IDENTITY PRIMARY KEY, name NVARCHAR(20) NOT NULL UNIQUE, note NVARCHAR(MAX), f4 REAL, f8 FLOAT, n DECIMAL(38,20), m MONEY, vc VARCHAR(20), c NCHAR(5),
					dt DATETIME, d2 DATETIME2(7), sd SMALLDATETIME, zoned DATETIMEOFFSET(7), d DATE, tm TIME(7), raw VARBINARY(MAX), bin BINARY(4), u UNIQUEIDENTIFIER, b BIT, x XML,
					h HIERARCHYID, v ROWVERSION, g AS (name + N'!') PERSISTED)`,
				`INSERT INTO undo_rows (name, note, f4, f8, n, m, vc, c, dt, d2, sd, zoned, d, tm, raw, bin, u, b, x, h) VALUES
					(N'a', REPLICATE(CAST(N'long é ' AS NVARCHAR(MAX)), 5000), 0.1, CAST(0.1 AS FLOAT) + CAST(0.2 AS FLOAT), 123456789012345678.12345678901234567890, 922337203685477.5807, 'café', N'ab',
					 '2026-03-08T02:30:00.997', '0001-01-01T00:00:00.0000001', '2026-03-08T02:30:00', '2026-11-01T01:30:00.1234567-05:00', '9999-12-31', '23:59:59.9999999', 0x00FF5C, 0x0A,
					 '00112233-4455-6677-8899-AABBCCDDEEFF', 1, N'<a b="1">é<c/></a>', '/1/2/'),
					(N'b', N'', -1.18E-38, 1.7976931348623157E308, 0, -0.0001, '', N'', '1753-01-01', '9999-12-31T23:59:59.9999999', '1900-01-01', '0001-01-01T14:00:00+14:00', '0001-01-01', '00:00',
					 0x, 0x, '00000000-0000-0000-0000-000000000000', 0, N'', '/')`,
				"INSERT INTO undo_rows (name) VALUES (N'c'), (N'd')",
				"CREATE TABLE undo_kids (id BIGINT NOT NULL PRIMARY KEY, row_id BIGINT NOT NULL REFERENCES undo_rows (id) ON DELETE CASCADE)",
				"INSERT INTO undo_kids VALUES (1, 4)",
				"CREATE TABLE undo_stamped (id BIGINT NOT NULL PRIMARY KEY, name NVARCHAR(20), stamp NVARCHAR(200))",
				"INSERT INTO undo_stamped VALUES (1, N'a', N'first')",
				"CREATE TRIGGER undo_stamp ON undo_stamped AFTER UPDATE AS UPDATE s SET stamp = N'stamped ' + COALESCE(s.stamp, N'') FROM undo_stamped s JOIN inserted i ON i.id = s.id",
			},
		})
	})
}
