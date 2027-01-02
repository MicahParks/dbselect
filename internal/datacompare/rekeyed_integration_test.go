package datacompare_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/datacompare"
)

// keyText is a column of text whose key tells the case of letters, and one whose does not, empty where the server's
// columns have no such one.
func (p place) keyText(t *testing.T) (exact, folded string) {
	switch p.engine {
	case dbselectv1.Engine_ENGINE_POSTGRESQL:
		p.run(t, "CREATE COLLATION "+p.table("any_case")+" (provider = icu, locale = 'und-u-ks-level2', deterministic = false)")
		return "varchar(40)", "varchar(40) COLLATE " + p.table("any_case")
	case dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB:
		return "varchar(40) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin", "varchar(40) CHARACTER SET latin1 COLLATE latin1_swedish_ci"
	case dbselectv1.Engine_ENGINE_SQLSERVER:
		return "nvarchar(40) COLLATE Latin1_General_100_CS_AS", "varchar(40) COLLATE Latin1_General_100_CI_AS"
	case dbselectv1.Engine_ENGINE_SQLITE:
		return "TEXT", "TEXT COLLATE NOCASE"
	}
	return p.typed("varchar"), ""
}

// codes makes a table keyed by a region and a code, and one whose rows reference it.
func (p place) codes(t *testing.T, code string, rows ...string) {
	integer, text := p.typed("int"), p.typed("varchar")
	p.run(t,
		"CREATE TABLE "+p.table("codes")+" (region "+integer+" NOT NULL, code "+code+" NOT NULL, note "+text+", PRIMARY KEY (region, code))",
		"CREATE TABLE "+p.table("one")+" (code "+code+" NOT NULL PRIMARY KEY, note "+text+")")
	for _, row := range rows {
		p.run(t, "INSERT INTO "+p.table("codes")+" (region, code, note) VALUES (1, "+row+")", "INSERT INTO "+p.table("one")+" (code, note) VALUES ("+row+")")
	}
}

// TestKeyChangedInCase has rows whose keys the target's database takes for one of its own, though they are written
// otherwise: each is one change, and a sync writes it. Where a key is one of several, or the row it names is another's,
// nothing is made of them.
func TestKeyChangedInCase(t *testing.T) {
	eachServer(t, "rekeyed", func(t *testing.T, source, target place) {
		exact, _ := source.keyText(t)
		_, folded := target.keyText(t)
		changed := uint64(1)
		if folded == "" {
			folded, changed = exact, 0
		}
		source.codes(t, exact, "'APPLE', 'red'", "'pear', 'green'", "'Fig', 'x'", "'FIG', 'y'", "'plum', 'z'", "'PLUM', 'w'", "'Łódź', 'new'")
		target.codes(t, folded, "'apple', 'red'", "'pear', 'green'", "'fig', 'x'", "'plum', 'z'", "'lime', 'old'")
		for _, r := range compare(t, source, target).Tables {
			// pear and plum are alike, and what fig is cannot be told.
			if got, want := tally(t, r), (counts{5 - changed, changed, 3 - changed, 2}); got != want {
				t.Errorf("%s: %v, want %v", r.Table.Target.Name, got, want)
			}
			if changed == 0 || r.Count(datacompare.Update) == 0 {
				continue
			}
			row, columns := r.Shown(datacompare.Update)[0], r.Table.Compared()
			at := slices.IndexFunc(columns, func(c *datacompare.Column) bool { return c.Target.Name == target.fold("code") })
			if !slices.Equal(row.Changed, []int{at}) || row.Source[at].Text != "APPLE" || row.Target[at].Text != "apple" {
				t.Errorf("%s: the change is %+v", r.Table.Target.Name, row)
			}
		}
		if changed == 0 {
			return
		}
		for _, name := range []string{"codes", "one"} {
			source.run(t, "DELETE FROM "+source.table(name)+" WHERE code IN ('FIG', 'PLUM', 'Łódź')", "UPDATE "+source.table(name)+" SET note = 'blue' WHERE code = 'Fig'")
		}
		r := compare(t, source, target)
		for _, r := range r.Tables {
			if got, want := tally(t, r), (counts{0, 2, 1, 2}); got != want {
				t.Fatalf("%s: %v, want %v", r.Table.Target.Name, got, want)
			}
		}
		// A script first, kept by no one, then the sync.
		var script strings.Builder
		if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(script.String(), "UPDATE "); n != 4 {
			t.Errorf("the script has %d updates:\n%s", n, script.String())
		}
		synced, err := r.Sync(t.Context(), everything(r), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, table := range synced.Tables {
			if table.Written != [3]uint64{0, 2, 1} || table.New != 0 {
				t.Errorf("the sync wrote %+v", table)
			}
		}
		for _, r := range compare(t, source, target).Tables {
			if got, want := tally(t, r), (counts{0, 0, 0, 4}); got != want {
				t.Errorf("after the sync, %s: %v, want %v", r.Table.Target.Name, got, want)
			}
		}
		if got := target.values(t, "SELECT code FROM "+target.table("one")+" ORDER BY code"); got != "APPLE, Fig, pear, plum" {
			t.Errorf("the keys are %s", got)
		}
	})
}

// TestKeyChangedByScript runs a script that changes the case of keys.
func TestKeyChangedByScript(t *testing.T) {
	eachServer(t, "rekeyscript", func(t *testing.T, source, target place) {
		exact, _ := source.keyText(t)
		_, folded := target.keyText(t)
		if folded == "" {
			t.Skip("its keys tell the case of letters")
		}
		source.codes(t, exact, "'APPLE', 'red'", "'pear', 'green'")
		target.codes(t, folded, "'apple', 'blue'", "'PEAR', 'green'")
		var script strings.Builder
		r := compare(t, source, target)
		if _, err := r.Script(t.Context(), everything(r), nil, &script, nil); err != nil {
			t.Fatal(err)
		}
		target.script(t, script.String())
		for _, r := range compare(t, source, target).Tables {
			if got, want := tally(t, r), (counts{0, 0, 0, 2}); got != want {
				t.Errorf("%s: %v, want %v", r.Table.Target.Name, got, want)
			}
		}
	})
}

// TestKeyChangedReferenced changes the case of a key that rows reference, as their own columns change with it. Where
// the reference would write those rows by itself, the two halves stay apart.
func TestKeyChangedReferenced(t *testing.T) {
	for _, action := range []string{"", " ON UPDATE CASCADE"} {
		t.Run("on update"+action, func(t *testing.T) {
			eachServer(t, "rekeyref"+fmt.Sprint(len(action)), func(t *testing.T, source, target place) {
				exact, _ := source.keyText(t)
				_, folded := target.keyText(t)
				if folded == "" {
					t.Skip("its keys tell the case of letters")
				}
				for p, c := range map[*place]struct{ code, value string }{&source: {exact, "'APPLE'"}, &target: {folded, "'apple'"}} {
					p.run(t,
						"CREATE TABLE "+p.table("parents")+" (code "+c.code+" NOT NULL PRIMARY KEY, note "+p.typed("varchar")+")",
						"CREATE TABLE "+p.table("children")+" (id "+p.typed("int")+" NOT NULL PRIMARY KEY, code "+c.code+", CONSTRAINT of_parent FOREIGN KEY (code) REFERENCES "+p.parent("parents")+" (code)"+action+")",
						"INSERT INTO "+p.table("parents")+" (code, note) VALUES ("+c.value+", 'red')",
						"INSERT INTO "+p.table("children")+" (id, code) VALUES (1, "+c.value+")")
				}
				r := compare(t, source, target)
				parents := r.Tables[target.named(r, "parents")]
				want := counts{0, 1, 0, 0}
				if action != "" {
					want = counts{1, 0, 1, 0}
				}
				if got := tally(t, parents); got != want {
					t.Errorf("the parents: %v, want %v", got, want)
				}
				refused, kept := "", "APPLE"
				switch {
				case action != "":
					refused, kept = "could not insert the row code = APPLE in "+target.fold("parents"), "apple"
				case target.engine == dbselectv1.Engine_ENGINE_MYSQL, target.engine == dbselectv1.Engine_ENGINE_MARIADB:
					// InnoDB tells the two keys apart here, where its index does not.
					refused, kept = "1451", "apple"
				}
				if _, err := r.Sync(t.Context(), everything(r), nil); (err == nil) != (refused == "") || err != nil && !strings.Contains(err.Error(), refused) {
					t.Errorf("the sync: %v", err)
				}
				for _, name := range []string{"parents", "children"} {
					if got := target.values(t, "SELECT code FROM "+target.table(name)); got != kept {
						t.Errorf("%s has the key %s, want %s", name, got, kept)
					}
				}
			})
		})
	}
}

// parent is a table as a foreign key of the schema names it.
func (p place) parent(name string) string {
	if p.engine == dbselectv1.Engine_ENGINE_SQLITE {
		return name
	}
	return p.table(name)
}
