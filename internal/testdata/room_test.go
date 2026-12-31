package testdata

import (
	"strings"
	"testing"
)

// TestGuessRoom fills columns that hold no value twice, whose names say values too few for the rows asked for.
func TestGuessRoom(t *testing.T) {
	db := lite(t, `CREATE TABLE api_keys (id INTEGER PRIMARY KEY, prefix TEXT NOT NULL UNIQUE, status TEXT NOT NULL UNIQUE, rating INTEGER NOT NULL UNIQUE,
		amount DECIMAL(10,2) NOT NULL UNIQUE, number INTEGER NOT NULL UNIQUE, country_code CHAR(2) NOT NULL UNIQUE, plan TEXT NOT NULL)`)
	f := facts(t, db)
	r := recipe(600, "api_keys")
	p := planOf(t, f, r)
	for _, problem := range p.Problems() {
		t.Error(problem)
	}
	if got := p.Tables[0].column("plan").Guess.ID; got != genList {
		t.Errorf("a plan that is not unique is guessed %s", got)
	}
	if _, err := Fill(t.Context(), f, r, Watch{}); err != nil {
		t.Fatal(err)
	}
	if got := text(t, db, "SELECT COUNT(*) FROM api_keys"); got != "600" {
		t.Errorf("%s rows were added", got)
	}
}

// TestLeft is what a column of a type no generator makes is left to.
func TestLeft(t *testing.T) {
	for name, test := range map[string]struct {
		column Column
		want   string
	}{
		"its default": {Column{HasDefault: true, Nullable: true}, genDefault},
		"NULL":        {Column{Nullable: true}, genNull},
		"neither":     {Column{}, genOwn},
		"a default that may be the same each row": {Column{HasDefault: true, Unique: true}, genOwn},
		"a key":                         {Column{HasDefault: true, Nullable: true, Key: true}, genOwn},
		"unique, where NULL is":         {Column{Nullable: true, Unique: true, table: &Table{oneNull: true}}, genOwn},
		"unique, where NULLs are apart": {Column{Nullable: true, Unique: true, table: &Table{}}, genNull},
	} {
		if got := test.column.left().ID; got != test.want {
			t.Errorf("%s: %s, not %s", name, got, test.want)
		}
	}
}

func TestMore(t *testing.T) {
	var got []string
	for n := range uint64(3) {
		got = append(got, more(n, "pair"))
	}
	if all := strings.Join(got, ", "); all != "no more pairs, at most 1 more pair, at most 2 more pairs" {
		t.Error(all)
	}
}
