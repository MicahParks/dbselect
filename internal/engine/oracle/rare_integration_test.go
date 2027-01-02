package oracle

import (
	"strconv"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestInexact holds the rare values whose text stores another to what an edit says of them, and the common ones beside
// them to nothing.
func TestInexact(t *testing.T) { eachServer(t, testInexact) }

func testInexact(t *testing.T, s server) {
	db := open(t, s)
	const float64s = "the vector is FLOAT64, and is stored as FLOAT32 where its column names no format"
	if db.narrow {
		enginetest.Inexact(t, enginetest.Inexactness{DB: db, Schema: schema, Fold: strings.ToUpper, Stored: func(string) string { return "DUMP(TO_NCHAR(c), 16)" }, Values: []enginetest.Rare{
			{Type: "NVARCHAR2(20)", Value: `UNISTR('a\65E5')`, Page: lacks, Query: mayLack}, {Type: "NCLOB", Value: `TO_NCLOB(UNISTR('a\65E5'))`, Page: lacks, Query: mayLack},
			{Type: "NVARCHAR2(20)", Value: `UNISTR('\00E9')`, Query: mayLack}, {Type: "NVARCHAR2(20)", Value: "N'plain'"}, {Type: "VARCHAR2(20)", Value: `TO_CHAR(UNISTR('\00E9'))`},
		}})
		return
	}
	rare := []enginetest.Rare{
		{Type: "NVARCHAR2(20)", Value: `UNISTR('a\D83Db')`, Page: half, Query: mayHalf},
		{Type: "NVARCHAR2(20)", Value: `UNISTR('a\FFFDb')`, Query: mayHalf},
		{Type: "NVARCHAR2(20)", Value: `UNISTR('a\FFFDb\DE00')`, Page: half, Query: mayHalf},
		{Type: "NVARCHAR2(20)", Value: `UNISTR('a\D83D\DE00é')`},
		{Type: "NCLOB", Value: `TO_NCLOB(UNISTR('a\D83Db'))`, Page: half, Query: mayHalf},
		{Type: "NCLOB", Value: `TO_NCLOB(UNISTR('a\FFFDb'))`, Query: mayHalf},
		{Type: "VARCHAR2(20)", Value: "UTL_RAW.CAST_TO_VARCHAR2(HEXTORAW('61FF62'))", Page: notText, Query: notText},
		{Type: "VARCHAR2(20)", Value: `'\x61ff62'`}, {Type: "VARCHAR2(20)", Value: "'plain é'"}, {Type: "CLOB", Value: "'plain'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2026-01-02 03:04:05.5 UTC'"},
		{Type: "TIMESTAMP(3) WITH TIME ZONE", Value: "TIMESTAMP '2026-01-02 03:04:05.5 +00:00'"},
		{Type: "XMLTYPE", Value: "XMLTYPE('<a><b>&#32;</b><c x=\"1\">&#9;&#10;</c> <d/></a>')"},
	}
	if s.major >= jsons {
		json := func(value, want string) enginetest.Rare {
			return enginetest.Rare{Type: "JSON", Value: value, Page: want, Query: want}
		}
		rare = append(rare,
			json(`JSON('{"d":{"$oracleDate":"2026-01-02T00:00:00"}}' EXTENDED)`, "the JSON's dates become text"),
			json(`JSON('{"a":[{"t":{"$oracleTimestampTZ":"2026-01-02T00:00:00Z"}}],"r":{"$rawhex":"00FF"}}' EXTENDED)`, "the JSON's dates and bytes become text"),
			json(`JSON('{"f":{"$numberDouble":"0.1"}}' EXTENDED)`, "the JSON's floats become plain numbers"),
			json(`JSON('[{"$intervalYearMonth":"P3M"},{"$numberFloat":"0.5"}]' EXTENDED)`, "the JSON's intervals become text, and its floats become plain numbers"),
			json(`JSON('{"d":"2026-01-02T00:00:00","i":"+00-03","n":0.1,"b":"00FF","e":null,"y":true}')`, ""))
	}
	if s.major >= booleans {
		rare = append(rare,
			enginetest.Rare{Type: "VECTOR", Value: "TO_VECTOR('[0.1,0.5]', *, FLOAT64)", Page: float64s, Query: float64s},
			enginetest.Rare{Type: "VECTOR(2, *)", Value: "TO_VECTOR('[1,2]', *, INT8)", Page: strings.Replace(float64s, "FLOAT64", "INT8", 1), Query: strings.Replace(float64s, "FLOAT64", "INT8", 1)},
			enginetest.Rare{Type: "VECTOR", Value: "TO_VECTOR('[0.1,0.5]', *, FLOAT32)"},
			enginetest.Rare{Type: "VECTOR(2, FLOAT64)", Value: "'[0.1,0.5]'", Query: float64s})
	}
	enginetest.Inexact(t, enginetest.Inexactness{DB: db, Schema: schema, Fold: strings.ToUpper, Values: rare, Stored: func(columnType string) string {
		switch {
		case columnType == "JSON":
			return "JSON_SERIALIZE(c RETURNING VARCHAR2(4000) EXTENDED)"
		case columnType == "XMLTYPE":
			return "XMLSERIALIZE(CONTENT c AS VARCHAR2(4000))"
		case strings.HasPrefix(columnType, "VECTOR"):
			return "VECTOR_DIMENSION_FORMAT(c) || FROM_VECTOR(c)"
		case strings.HasSuffix(columnType, "CLOB"):
			return "DUMP(TO_NCHAR(c), 16)"
		}
		return "DUMP(c, 16)"
	}})
}

// TestRareImports imports an XML element of white space alone, which Oracle empties, and vectors that their column
// rounds, which the import counts.
func TestRareImports(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const drop = "DROP TABLE rare_imports PURGE"
		enginetest.Try(t, db, drop)
		vector := "VARCHAR2(100)"
		if s.major >= booleans {
			vector = "VECTOR"
		}
		enginetest.ExecCommitted(t, db, "CREATE TABLE rare_imports (id NUMBER(9) PRIMARY KEY, x XMLTYPE, v "+vector+")")
		t.Cleanup(func() { enginetest.Try(t, db, drop) })
		var rows []*dbselectv1.Row
		for i, v := range []string{"[0.1,2.5e-3]", "[0.123456789012345,1]", "[16777217]"} {
			rows = append(rows, dbselectv1.Row_builder{Cells: []*dbselectv1.Cell{cell(strconv.Itoa(i + 1)), cell("<a><b> </b><c>\t\n</c></a>"), cell(v)}}.Build())
		}
		imp, err := db.BeginImport(t.Context(), schema, "RARE_IMPORTS", []string{"ID", "X", "V"})
		if err != nil {
			t.Fatal(err)
		}
		if err := imp.Insert(t.Context(), rows); err != nil {
			t.Fatal(err)
		}
		cut := imp.(engine.Cutter).Cut()
		if err := imp.Commit(t.Context()); err != nil {
			t.Fatal(err)
		}
		if s.major >= booleans && (len(cut) != 1 || cut[0].GetColumn() != "V" || cut[0].GetCount() != 2 || cut[0].GetFirstRow() != 2) {
			t.Errorf("the import says %v of two rounded vectors", cut)
		}
		got := enginetest.Answer(t, db, "SELECT COUNT(*) FROM rare_imports WHERE XMLSERIALIZE(CONTENT x AS VARCHAR2(100)) LIKE '%<b> </b>%' AND XMLCAST(XMLQUERY('string-length(/a/c)' PASSING x RETURNING CONTENT) AS NUMBER) = 2")
		if got != "3" {
			t.Errorf("%s of 3 documents kept their white space", got)
		}
	})
}
