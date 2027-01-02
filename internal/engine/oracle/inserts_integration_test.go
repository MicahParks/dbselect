package oracle

import (
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestInsertsBytes(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		enginetest.InsertsBytes(t, enginetest.Inserted{
			DB:     open(t, s),
			Schema: schema,
			Fold:   strings.ToUpper,
			Create: func(table string) string {
				return "CREATE TABLE " + table + " (id NUMBER(9) NOT NULL PRIMARY KEY, photo RAW(20), longest RAW(2000), big BLOB, scan BLOB, old LONG RAW, label VARCHAR2(20))"
			},
			Fill: []string{
				`INSERT INTO inserted_from VALUES (1, HEXTORAW('00FF275C10'), HEXTORAW(RPAD('00FF275C', 4000, '00FF275C')), HEXTORAW('5C7830306666'), HEXTORAW('00'), HEXTORAW('00FF27'), '\x00ff')`,
				"INSERT INTO inserted_from VALUES (2, HEXTORAW('61'), NULL, EMPTY_BLOB(), EMPTY_BLOB(), NULL, 'it''s')",
				"INSERT INTO inserted_from (id) VALUES (3)",
				`DECLARE
  photo BLOB;
  scan BLOB;
BEGIN
  INSERT INTO inserted_from (id, photo, big, scan, label) VALUES (4, HEXTORAW('00FF'), EMPTY_BLOB(), EMPTY_BLOB(), 'it''s') RETURNING big, scan INTO photo, scan;
  FOR n IN 1 .. 50 LOOP
    DBMS_LOB.WRITEAPPEND(photo, 2000, HEXTORAW(RPAD('00FF275C', 4000, '00FF275C')));
  END LOOP;
  DBMS_LOB.WRITEAPPEND(photo, 1, HEXTORAW('41'));
  DBMS_LOB.WRITEAPPEND(scan, 2000, HEXTORAW(RPAD('0102', 4000, '0102')));
  DBMS_LOB.WRITEAPPEND(scan, 1, HEXTORAW('42'));
END;`,
			},
			// An empty LOB is read as NULL, so it is written as one.
			Stored: "id || '|' || NVL(RAWTOHEX(photo), 'NULL') || '|' || NVL(SUBSTR(RAWTOHEX(longest), 1, 20) || LENGTH(RAWTOHEX(longest)), 'NULL') || '|' || NULLIF(DBMS_LOB.GETLENGTH(big), 0) || '|' || RAWTOHEX(DBMS_LOB.SUBSTR(big, 20, 1)) || '|' || NULLIF(DBMS_LOB.GETLENGTH(scan), 0) || '|' || RAWTOHEX(DBMS_LOB.SUBSTR(scan, 20, 1)) || '|' || label",
			Found:  []string{"photo", "longest", "label"},
		})
	})
}
