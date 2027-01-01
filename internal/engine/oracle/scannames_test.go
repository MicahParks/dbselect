package oracle

import (
	"slices"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

func TestValued(t *testing.T) {
	for name, test := range map[string]struct {
		text, want string
		left       bool
	}{
		"none":                     {`"ID"=5 AND "CODE"='a=)'`, `"ID"=5 AND "CODE"='a=)'`, false},
		"its text":                 {`"TOTAL"=4 AND "ID"= (SELECT MAX("ID") FROM "T" "T" WHERE ("A"=1 OR "B"=2)) AND "B"=1`, `"TOTAL"=4 AND "ID"= :SUBQUERY AND "B"=1`, false},
		"its text, of rows around": {`"ID"= (SELECT MAX("ID") FROM "T" "T" WHERE "A"=:B1)`, `"ID"= (SELECT MAX("ID") FROM "T" "T" WHERE "A"=:B1)`, false},
		"left out":                 {`("ID"<=10 AND "T"=3 AND "ID">=)`, `("ID"<=10 AND "T"=3 AND "ID">=:SUBQUERY)`, true},
		"left out in the middle":   {`"ID"= AND "É"=7`, `"ID"=:SUBQUERY AND "É"=7`, true},
	} {
		t.Run(name, func(t *testing.T) {
			if got, left := valued(test.text); got != test.want || left != test.left {
				t.Fatalf("got %s, %v", got, left)
			}
		})
	}
}

func TestScanNames(t *testing.T) {
	table := func(columns ...string) *scannedTable {
		out := &scannedTable{columns: map[string]scannedColumn{}}
		for _, c := range columns {
			out.columns[c] = scannedColumn{kind: heldNumber}
		}
		return out
	}
	of := func(name string) engine.TableName { return engine.TableName{Schema: "S", Name: name} }
	r := &scanReader{
		tables: map[string]engine.TableName{"O": of("ORDERS"), "C": of("CUSTOMERS"), "X": of("GONE")},
		columns: map[engine.TableName]*scannedTable{
			of("ORDERS"): table("ID", "CUSTOMER_ID", "TOTAL"), of("CUSTOMERS"): table("ID", "REGION"), of("GONE"): table(),
		},
	}
	o, c, view := side{names: []string{"O"}}, side{names: []string{"C"}}, side{views: []string{"V"}}
	for name, test := range map[string]struct {
		text   string
		beside side
		// with is a join's other side.
		with *side
		want string
	}{
		"alone":                                 {text: `"ID"=5 AND UPPER("TOTAL")=:B1`, want: `"O"."ID"=5 AND UPPER("O"."TOTAL")=:B1`},
		"named already":                         {text: `"O"."ID"="C"."ID"`, beside: c, want: `"O"."ID"="C"."ID"`},
		"a function of the customer's":          {text: `"S"."F"("ID")=5`, want: `"S"."F"("O"."ID")=5`},
		"beside another's":                      {text: `"CUSTOMER_ID"="C"."ID"`, beside: c, want: `"O"."CUSTOMER_ID"="C"."ID"`},
		"of two tables, the only column":        {text: `"ID"=5 AND "CUSTOMER_ID"="REGION"`, beside: c, want: `"O"."ID"=5 AND "O"."CUSTOMER_ID"="C"."REGION"`},
		"of two tables, beside the other's":     {text: `"REGION"="ID"`, beside: c, want: `"C"."REGION"="O"."ID"`},
		"of two tables, either":                 {text: `"CUSTOMER_ID"="ID"`, beside: c},
		"of a view or the table":                {text: `"CUSTOMER_ID"="TOTAL"`, beside: view},
		"a join":                                {text: `"CUSTOMER_ID"="ID"`, with: &c, want: `"O"."CUSTOMER_ID"="C"."ID"`},
		"a join, an outer one":                  {text: `"CUSTOMER_ID"(+)="ID"`, with: &c, want: `"O"."CUSTOMER_ID"(+)="C"."ID"`},
		"a join of both by name":                {text: `"C"."ID"="ID"`, with: &c, want: `"C"."ID"="O"."ID"`},
		"a join by one name":                    {text: `"ID"="ID"`, with: &c, want: `"O"."ID"="C"."ID"`},
		"a join with a view":                    {text: `"TOTAL"="MAX(REGION)" AND "ITEM_1"="CUSTOMER_ID"`, with: &view, want: `"O"."TOTAL"="V"."MAX(REGION)" AND "V"."ITEM_1"="O"."CUSTOMER_ID"`},
		"a join with a view, by one name":       {text: `"CUSTOMER_ID"="CUSTOMER_ID"`, with: &view, want: `"O"."CUSTOMER_ID"="V"."CUSTOMER_ID"`},
		"a join with a view, either way":        {text: `"CUSTOMER_ID"="TOTAL"`, with: &view},
		"a join with a table that is not known": {text: `"CUSTOMER_ID"="TOTAL"`, with: &side{names: []string{"X"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := r.ofScan(test.text, "O", test.beside)
			if test.with != nil {
				got, ok = r.ofJoin(test.text, o, *test.with)
			}
			if got != test.want || ok != (test.want != "") {
				t.Fatalf("got %s, %v", got, ok)
			}
		})
	}
}

func TestSortedBy(t *testing.T) {
	for name, tt := range map[string]struct {
		projection, query string
		want              []string
	}{
		"one":                      {`(#keys=1; rowset=10) "O"."É"[DATE,7], "O"."ID"[NUMBER,22]`, "", []string{`"O"."É"`}},
		"two":                      {`(#keys=2) "É"[NUMBER,22], "O"."A"[NUMBER,22], "O"."ID"[NUMBER,22]`, "", []string{`"É"`, `"O"."A"`}},
		"two, from the last":       {`(#keys=2) INTERNAL_FUNCTION("O"."É")[7], INTERNAL_FUNCTION("O"."A")[22]`, "", []string{`"O"."É"`, `"O"."A"`}},
		"both ways":                {`(#keys=2) INTERNAL_FUNCTION("O"."É")[7], "O"."A"[NUMBER,22]`, "", nil},
		"where the NULLs go":       {`(#keys=1) "O"."A"[NUMBER,22]`, "SELECT * FROM o ORDER BY a NULLS FIRST", nil},
		"none":                     {`"O"."A"[NUMBER,22]`, "", nil},
		"more keys than are named": {`(#keys=2) "O"."A"[NUMBER,22]`, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			r := &scanReader{query: engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(tt.query)}.Build()}}
			if got := r.sortedBy(&scanRow{projection: tt.projection}); !slices.Equal(got, tt.want) {
				t.Fatalf("got %q", got)
			}
		})
	}
}
