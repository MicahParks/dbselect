package postgres

import (
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/dbml"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// TestCompareDBMLServerCasts has checks whose casts the server writes itself, which a file's are not told apart from, and
// those that a file says or leaves out.
func TestCompareDBMLServerCasts(t *testing.T) { eachServer(t, testCompareDBMLServerCasts) }

func testCompareDBMLServerCasts(t *testing.T, url string) {
	db := testDB(t, url).wrap()
	const schema = "dbselect_casts"
	drop := "DROP SCHEMA IF EXISTS " + schema + " CASCADE"
	t.Cleanup(func() { enginetest.Try(t, db, drop) })
	enginetest.Exec(t, db, drop, "CREATE SCHEMA "+schema, "CREATE TABLE "+schema+`.t (state varchar(9), price numeric, made timestamp,
		CONSTRAINT state_c CHECK (state <> 'x'), CONSTRAINT price_c CHECK (price > 0), CONSTRAINT made_c CHECK (made > '2020-01-01'),
		CONSTRAINT said_c CHECK (made::date <> '2021-01-01'), CONSTRAINT unsaid_c CHECK (price <> 7))`)
	file, err := dbml.Parse(t.Context(), "Table t {\n state varchar(9)\n price numeric\n made timestamp\n checks {\n"+
		"`state <> 'x'` [name: 'state_c']\n `price > 0` [name: 'price_c']\n `made > '2020-01-01 00:00:00'` [name: 'made_c']\n"+
		"`made <> '2021-01-01'` [name: 'said_c']\n `price::int <> 7` [name: 'unsaid_c']\n }\n}\n")
	if err != nil {
		t.Fatal(err)
	}
	listed, target, err := engine.ReadCompared(t.Context(), db, schema)
	if err != nil {
		t.Fatal(err)
	}
	comparer := db.(engine.SchemaComparer)
	differences, report, err := engine.CompareDBML(t.Context(), file, "", engine.FileTarget{Schema: target, Listed: listed, Comparison: comparer.Comparison(), Words: engine.WordsOf(db)})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range differences {
		t.Errorf("%s: %s | %s", d.GetId(), d.GetSourceText(), d.GetTargetText())
	}
	var got []string
	for _, n := range report.GetNotes() {
		got = append(got, n.GetText())
	}
	want := []string{
		"the check said_c of t is taken as the same, though a cast in it differs: none in the file, ::date in the target",
		"the check unsaid_c of t is taken as the same, though a cast in it differs: ::integer in the file, none in the target",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
}
