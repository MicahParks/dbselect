package convert_test

import (
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/datacompare"
)

// TestTypedJSONKept: a date, a float, and bytes inside a JSON value are still those in another Oracle, converted or
// synced, and both tell one from its text.
func TestTypedJSONKept(t *testing.T) {
	for _, server := range []string{"oracle", "oracle21"} {
		t.Run(server, func(t *testing.T) {
			s, d := two(t, server, server, "typed_json")
			s.run(t, `CREATE TABLE {s}.DOCS (ID NUMBER(9) PRIMARY KEY, C JSON)`,
				`INSERT INTO {s}.DOCS VALUES (1, JSON_OBJECT('d' VALUE DATE '2026-03-04', 't' VALUE TIMESTAMP '2026-03-04 05:06:07.123', 'f' VALUE 0.1F, 'r' VALUE HEXTORAW('00FF') RETURNING JSON))`,
				`INSERT INTO {s}.DOCS VALUES (2, JSON('{"_id":{"$oid":"5f9d88b2c8d1e4a3b2c1d0e9"}}'))`,
				`INSERT INTO {s}.DOCS VALUES (3, JSON('{"b":1,"a":[1.50,null]}'))`,
				// Longer than a literal, so it is bound and read as a LOB.
				`INSERT INTO {s}.DOCS SELECT 4, JSON_ARRAYAGG(JSON_OBJECT('n' VALUE LEVEL, 'd' VALUE DATE '2026-03-04' + LEVEL RETURNING JSON) RETURNING JSON) FROM SYS.DUAL CONNECT BY LEVEL <= 2000`,
				`INSERT INTO {s}.DOCS VALUES (5, NULL)`)
			const held = `SELECT LISTAGG(ID || ' ' || LENGTH(V) || ' ' || SUBSTR(V, 1, 300), ', ') WITHIN GROUP (ORDER BY ID) FROM (SELECT ID, TO_CLOB(JSON_SERIALIZE(C RETURNING CLOB EXTENDED)) AS V FROM {s}.DOCS)`
			// Oracle's snapshot reader refuses a table made in the last seconds.
			time.Sleep(4 * time.Second)
			want := s.text(t, held)
			out := whole(t, s, d, convert.Spec{Tables: []convert.TableSpec{{Source: "DOCS"}}})
			if got := d.text(t, held); got != want {
				t.Errorf("the copy holds\n%s\nwant\n%s", got, want)
			}
			// Only the date's type goes, not its text.
			d.run(t, `UPDATE {s}.DOCS SET C = JSON(JSON_SERIALIZE(C RETURNING CLOB)) WHERE ID = 1`, `DELETE FROM {s}.DOCS WHERE ID = 4`)
			if prove(t, out).Tables[0].Same() {
				t.Error("a date became its text, and the proof says the same")
			}
			time.Sleep(4 * time.Second)
			plan, err := datacompare.NewPlan(t.Context(), datacompare.Side{DB: s.db, Schema: s.schema}, datacompare.Side{DB: d.db, Schema: d.schema}, []datacompare.Spec{{Source: "DOCS", Target: "DOCS"}}, true)
			if err != nil {
				t.Fatal(err)
			}
			r, err := plan.Compare(t.Context(), nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			table := r.Tables[0]
			if table.Err != nil || table.Count(datacompare.Update) != 1 || table.Count(datacompare.Insert) != 1 || table.Count(datacompare.Delete) != 0 {
				t.Fatalf("the compare finds %d updates, %d inserts, and %d deletes: %v", table.Count(datacompare.Update), table.Count(datacompare.Insert), table.Count(datacompare.Delete), table.Err)
			}
			picks := datacompare.TableSelection{Table: 0}
			for _, k := range []datacompare.Kind{datacompare.Insert, datacompare.Update} {
				picks.Picks[k] = datacompare.Pick{All: true, Rows: table.Count(k)}
			}
			if _, err := r.Sync(t.Context(), datacompare.Selection{Tables: []datacompare.TableSelection{picks}}, nil); err != nil {
				t.Fatal(err)
			}
			if got := d.text(t, held); got != want {
				t.Errorf("the sync holds\n%s\nwant\n%s", got, want)
			}
		})
	}
}
