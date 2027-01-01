package access

import (
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/engine"
)

// TestRemains holds a conversion of the shop to what it takes and what it says stays behind.
func TestRemains(t *testing.T) {
	t.Parallel()
	db, err := (Driver{}).Open(t.Context(), engine.Params{File: "testdata/shop.accdb"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	source, err := db.(engine.AccessFile).ConvertSource(t.Context(), mainSchema)
	if err != nil {
		t.Fatal(err)
	}
	left, err := source.Remains(t.Context(), mainSchema)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, l := range left {
		if strings.Contains(l.Source+l.Why, "hunter2") {
			t.Errorf("%s %s tells a password", l.Kind, l.Name)
		}
		got = append(got, strings.TrimSpace(l.Kind+" "+l.Table+" "+l.Name))
	}
	want := []string{
		"default Customers Joined", "relationship Orders ProductsOrders", "validation rule Products Price rule", "linked table  Invoices", "linked table  Suppliers",
		"saved query  Order list", "form", "form", "form", "report", "report", "macro", "module",
	}
	if !slices.Equal(got, want) {
		t.Errorf("left behind:\n%s", strings.Join(got, "\n"))
	}

	orders, err := source.Relation(t.Context(), mainSchema, "Orders")
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, c := range orders.GetConstraints() {
		keys = append(keys, c.GetName())
	}
	if slices.Contains(keys, "ProductsOrders") || !slices.Contains(keys, "CustomersOrders") {
		t.Errorf("the keys of Orders are %v", keys)
	}
}

func TestInSQL(t *testing.T) {
	t.Parallel()
	const text, long, yes, date = accessfile.ShortText, accessfile.Long, accessfile.Boolean, accessfile.DateTime
	for name, tt := range map[string]struct {
		text string
		kind accessfile.Type
		want string
	}{
		"a number":            {"0", long, "0"},
		"below zero":          {"=-1.5", accessfile.Currency, "-1.5"},
		"text":                {`"it's ""new"""`, text, `'it''s "new"'`},
		"text as a number":    {"7", text, "'7'"},
		"yes":                 {"Yes", yes, "true"},
		"off":                 {"=Off", yes, "false"},
		"now":                 {"=Now()", date, "CURRENT_TIMESTAMP"},
		"today":               {"Date()", date, ""},
		"a date":              {"#1/2/2020#", date, ""},
		"two texts":           {`"a" & "b"`, text, ""},
		"a function":          {"GenUniqueID()", long, ""},
		"text for a number":   {`"7"`, long, ""},
		"nothing":             {"Null", long, "NULL"},
		"a number of a yes":   {"2", yes, ""},
		"a function in a yes": {"IsNull(1)", yes, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := inSQL(tt.text, tt.kind); got != tt.want {
				t.Errorf("%s is %q, not %q", tt.text, got, tt.want)
			}
		})
	}
}

// TestSorted holds the rows of a large file, whose keys are sorted alone, to those SQLite sorts whole.
func TestSorted(t *testing.T) {
	t.Parallel()
	d := shop(t)
	products, err := d.table(mainSchema, "Products")
	if err != nil {
		t.Fatal(err)
	}
	read := func(sql string) []string {
		r, err := d.DataReader(t.Context(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var out []string
		err = r.ReadData(t.Context(), engine.DataStatement{SQL: sql}, make([]engine.DataColumn, 2), func(row [][]byte) error {
			out = append(out, string(row[0])+" "+string(row[1]))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const selected, from, where = `"SKU", "Story"`, `"main"."Products"`, ` WHERE ("SKU" <> 'FERN-1')`
	order := `"SKU" COLLATE BINARY DESC`
	want := read("SELECT " + selected + " FROM " + from + where + " ORDER BY " + order)
	if got := read(products.sorted(0)(selected, from, where, order)); len(got) != 2 || !slices.Equal(got, want) {
		t.Errorf("read %.80q, not %.80q", got, want)
	}
	if products.sorted(1<<40) != nil {
		t.Error("the keys of a small file are sorted alone")
	}
}
