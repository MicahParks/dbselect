package convert_test

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/convert"
)

// TestLongCalled: a document, a vector, and XML longer than a function takes as text reach another Oracle, and a JSON
// document one from another engine.
func TestLongCalled(t *testing.T) {
	t.Run("oracle", func(t *testing.T) {
		s, d := two(t, "oracle", "oracle", "long_called")
		s.run(t, `CREATE TABLE {s}.LONGS (ID NUMBER(9) PRIMARY KEY, J JSON, X XMLTYPE, V VECTOR(3072, FLOAT64))`,
			`INSERT INTO {s}.LONGS (ID, J) SELECT LEVEL, JSON_OBJECT('a' VALUE RPAD(TO_CLOB('é'), 40000, 'é') RETURNING JSON) FROM SYS.DUAL CONNECT BY LEVEL <= 3`,
			// Longer than the 4,000 bytes of a literal, and sent as it is.
			`INSERT INTO {s}.LONGS (ID, J, X) VALUES (4, JSON_OBJECT('a' VALUE RPAD(TO_CLOB('b'), 30000, 'b') RETURNING JSON), XMLTYPE(TO_CLOB('<a>') || RPAD(TO_CLOB('b'), 30000, 'b') || '</a>'))`,
			`UPDATE {s}.LONGS SET X = XMLTYPE(TO_CLOB('<a>') || RPAD(TO_CLOB('é'), 40000, 'é') || '</a>') WHERE ID < 4`,
			`UPDATE {s}.LONGS SET V = (SELECT TO_VECTOR(TO_CLOB('[') || RTRIM(XMLCAST(XMLAGG(XMLELEMENT(E, TO_CHAR(LEVEL / 7, 'TM9') || ',')) AS CLOB), ',') || ']', 3072, FLOAT64) FROM SYS.DUAL CONNECT BY LEVEL <= 3072)`)
		whole(t, s, d, convert.Spec{Tables: []convert.TableSpec{{Source: "LONGS"}}})
	})
	t.Run("postgres", func(t *testing.T) {
		s, d := two(t, "postgres", "oracle", "long_called")
		s.run(t, `CREATE TABLE {s}.longs (id int PRIMARY KEY, j jsonb)`, `INSERT INTO {s}.longs VALUES (1, jsonb_build_object('a', repeat('é', 40000)))`)
		whole(t, s, d, convert.Spec{Tables: []convert.TableSpec{{Source: "longs"}}})
	})
}
