package convert_test

import "testing"

// TestInvisibleKept: a column that SELECT * leaves out is copied with its values. Another Oracle leaves it out too.
func TestInvisibleKept(t *testing.T) {
	make := func(t *testing.T, s place) {
		s.run(t, "CREATE TABLE {s}.GUESTS (ID NUMBER(9) PRIMARY KEY, HID VARCHAR2(20) INVISIBLE DEFAULT 'none' NOT NULL, NAME VARCHAR2(20))",
			"INSERT INTO {s}.GUESTS (ID, HID, NAME) VALUES (1, 'kept', 'a')")
	}
	t.Run("oracle", func(t *testing.T) {
		s, d := two(t, "oracle", "oracle", "invisible")
		make(t, s)
		converted(t, s, d)
		if got := d.text(t, `SELECT MAX(HID || ' ' || (SELECT LISTAGG(column_name, ' ') WITHIN GROUP (ORDER BY column_id) FROM all_tab_cols WHERE owner = TRIM('"' FROM '{s}') AND table_name = 'GUESTS' AND hidden_column = 'NO')) FROM {s}.GUESTS`); got != "kept ID NAME" {
			t.Errorf("the copy holds %q", got)
		}
	})
	t.Run("sqlite", func(t *testing.T) {
		s, d := two(t, "oracle", "sqlite", "invisible")
		make(t, s)
		converted(t, s, d)
		if got := d.text(t, `SELECT hid || ' ' || name FROM guests`); got != "kept a" {
			t.Errorf("the copy holds %q", got)
		}
	})
}
