package across

import (
	"strings"
	"testing"
)

// at is a schema of a server's own, as a connection of its name.
func (c *connections) at(t *testing.T, name, schema string) *place {
	t.Helper()
	for i := range testServers {
		if testServers[i].name == name {
			p := testServers[i].place(t, schema)
			c.open = append(c.open, Source{ID: p.name, Name: p.name, DB: p.db, Engine: p.db.Info().Engine})
			return p
		}
	}
	t.Fatalf("no server %s", name)
	return nil
}

// A column's character set may lack a character that it is compared with, and the server's own may lack one of the
// column's.
func TestCharacterSets(t *testing.T) {
	keys := "CREATE TABLE k (k TEXT)"
	rows := "INSERT INTO k VALUES ('я'), ('é'), ('日'), ('😀'), ('a')"
	for _, name := range []string{"mysql", "mariadb"} {
		t.Run(name, func(t *testing.T) {
			c := &connections{}
			p := c.at(t, name, "dbselect_across_sets")
			c.add(t, "l", lite(t, keys, rows))
			p.run(t, "CREATE TABLE "+p.quoted("t")+" (id INT PRIMARY KEY, latin varchar(20) character set latin1, cyrillic varchar(20) character set cp1251, plain varchar(20) character set ascii, short varchar(20) character set utf8mb3, KEY (latin), KEY (cyrillic))",
				"INSERT INTO "+p.quoted("t")+" VALUES (1, 'é', 'я', 'a', '日'), (2, 'a', 'a', 'b', 'я')",
				"INSERT INTO "+p.quoted("t")+" (id, latin) SELECT n + 3, 'z' FROM (SELECT a.n * 1000 + b.n * 100 + c.n * 10 + d.n AS n FROM "+digitsTable("a")+", "+digitsTable("b")+", "+digitsTable("c")+", "+digitsTable("d")+") x WHERE n < 3000")
			table := name + "." + p.schema + ".t"
			for sql, rows := range map[string][]string{
				"SELECT id FROM " + table + " WHERE latin IN ('😀', 'é', 'я')":               {"1"},
				"SELECT id FROM " + table + " WHERE latin = '😀'":                            nil,
				"SELECT id FROM " + table + " WHERE cyrillic = 'я'":                         {"1"},
				"SELECT id FROM " + table + " WHERE plain IN ('a', 'é')":                    {"1"},
				"SELECT id FROM " + table + " WHERE short IN ('😀', '日')":                    {"1"},
				"SELECT t.id, k.k FROM l.k JOIN " + table + " t ON t.latin = k.k":           {"1|é", "2|a"},
				"SELECT t.id, k.k FROM l.k JOIN " + table + " t ON k.k = t.cyrillic":        {"1|я", "2|a"},
				"SELECT count(*) FROM " + table + " WHERE latin = 'z' AND cyrillic IS NULL": {"3000"},
			} {
				want(t, c, sql, rows...)
			}
		})
	}
	t.Run("sqlserver", func(t *testing.T) {
		c := &connections{}
		p := c.at(t, "sqlserver", "dbselect_across_sets")
		c.add(t, "l", lite(t, keys, rows))
		p.run(t, "CREATE TABLE "+p.quoted("t")+" (id INT PRIMARY KEY, cyrillic varchar(20) COLLATE Cyrillic_General_CI_AS, utf varchar(20) COLLATE Latin1_General_100_CI_AS_SC_UTF8, fixed char(5) COLLATE Cyrillic_General_CI_AS)",
			"CREATE INDEX by_cyrillic ON "+p.quoted("t")+" (cyrillic)",
			"INSERT INTO "+p.quoted("t")+" VALUES (1, N'я', N'日', N'я'), (2, N'a', N'😀', N'a')",
			"INSERT INTO "+p.quoted("t")+" (id, cyrillic) SELECT TOP 3000 ROW_NUMBER() OVER (ORDER BY (SELECT 1)) + 2, 'z' FROM sys.all_columns a")
		table := "sqlserver." + p.schema + ".t"
		for sql, rows := range map[string][]string{
			"SELECT id FROM " + table + " WHERE cyrillic = 'я'":                       {"1"},
			"SELECT id FROM " + table + " WHERE cyrillic IN ('я', '日')":               {"1"},
			"SELECT id FROM " + table + " WHERE fixed = 'я'":                          {"1"},
			"SELECT id FROM " + table + " WHERE utf IN ('日', '😀')":                    {"1", "2"},
			"SELECT t.id, k.k FROM l.k JOIN " + table + " t ON t.cyrillic = k.k":      {"1|я", "2|a"},
			"SELECT t.id, k.k FROM l.k JOIN " + table + " t ON k.k = t.utf":           {"1|日", "2|😀"},
			"SELECT count(*) FROM " + table + " WHERE cyrillic = 'z' AND utf IS NULL": {"3000"},
		} {
			want(t, c, sql, rows...)
		}
	})
}

func digitsTable(name string) string {
	return "(SELECT 0 AS n UNION SELECT 1 UNION SELECT 2 UNION SELECT 3 UNION SELECT 4 UNION SELECT 5 UNION SELECT 6 UNION SELECT 7 UNION SELECT 8 UNION SELECT 9) " + name
}

// MySQL takes 50 beside a YEAR for 2050, and 99 for 1999.
func TestYears(t *testing.T) {
	for _, name := range []string{"mysql", "mariadb"} {
		t.Run(name, func(t *testing.T) {
			c := &connections{}
			p := c.at(t, name, "dbselect_across_years")
			p.run(t, "CREATE TABLE "+p.quoted("t")+" (y YEAR)", "INSERT INTO "+p.quoted("t")+" VALUES (1950), (1999), (2026), (0)")
			table := name + "." + p.schema + ".t"
			for sql, rows := range map[string][]string{
				"SELECT y FROM " + table + " WHERE y > 50 AND y < 2001":    {"1950", "1999"},
				"SELECT y FROM " + table + " WHERE y BETWEEN 1 AND 2000":   {"1950", "1999"},
				"SELECT y FROM " + table + " WHERE y < 99":                 {"0"},
				"SELECT y FROM " + table + " WHERE y >= 1999":              {"1999", "2026"},
				"SELECT y FROM " + table + " WHERE y = 99":                 nil,
				"SELECT y FROM " + table + " WHERE y IN (0, 1950)":         {"0", "1950"},
				"SELECT y FROM " + table + " WHERE y = 1999 OR y > 2020.5": {"1999", "2026"},
			} {
				want(t, c, sql, rows...)
			}
		})
	}
}

// PostgreSQL's money is a number, and not the text that it writes one as.
func TestMoney(t *testing.T) {
	c := &connections{}
	p := c.at(t, "postgres", "dbselect_across_money")
	p.run(t, "CREATE TABLE "+p.quoted("t")+" (id int, price money)", "INSERT INTO "+p.quoted("t")+" VALUES (1, 12.34), (2, 1100), (3, -5), (4, NULL)")
	c.add(t, "l", lite(t, "CREATE TABLE s (price NUMERIC)", "INSERT INTO s VALUES (12.34), (1100)"))
	table := "postgres." + p.schema + ".t"
	for sql, rows := range map[string][]string{
		"SELECT sum(price), max(price) FROM " + table:                    {"1107.34|1100"},
		"SELECT id FROM " + table + " WHERE price > 50":                  {"2"},
		"SELECT id FROM " + table + " WHERE price = 12.34":               {"1"},
		"SELECT id FROM " + table + " WHERE price IS NULL":               {"4"},
		"SELECT t.id FROM l.s JOIN " + table + " t ON t.price = s.price": {"1", "2"},
		"SELECT t.id FROM " + table + " t WHERE price IN (1100, -5)":     {"2", "3"},
	} {
		want(t, c, sql, rows...)
	}
}

// A table with no snapshot may lose a row to a write that moves it, which is said where the read takes a while.
func TestMoves(t *testing.T) {
	c := &connections{}
	p := c.at(t, "mysql", "dbselect_across_moves")
	for name, kind := range map[string]string{"moves": "MyISAM", "still": "InnoDB"} {
		p.run(t, "CREATE TABLE "+p.quoted(name)+" (n int) ENGINE="+kind,
			"INSERT INTO "+p.quoted(name)+" SELECT a.n FROM "+digitsTable("a")+", "+digitsTable("b")+", "+digitsTable("c")+", "+digitsTable("d")+", (SELECT 1 UNION SELECT 2) e",
			"ANALYZE TABLE "+p.quoted(name))
		out := want(t, c, "SELECT count(*) FROM mysql."+p.schema+"."+name, "20000")
		if said := strings.Join(out.notices, "; "); strings.Contains(said, "MyISAM has no snapshot") != (name == "moves") || name == "still" && said != "" {
			t.Errorf("%s: %q", name, said)
		}
	}
}

// A table and those that inherit from it may each have a row of one key.
func TestInherited(t *testing.T) {
	c := &connections{}
	p := c.at(t, "postgres", "dbselect_across_heirs")
	p.run(t, "CREATE TABLE "+p.quoted("t")+" (id int PRIMARY KEY, v int)", "CREATE TABLE "+p.quoted("heir")+" () INHERITS ("+p.quoted("t")+")",
		"INSERT INTO "+p.quoted("t")+" VALUES (1, 1), (2, 2)", "INSERT INTO "+p.quoted("heir")+" VALUES (1, 10), (2, 20)")
	c.add(t, "l", lite(t, "CREATE TABLE one (x INT)", "INSERT INTO one VALUES (1), (20), (30)"))
	table := "postgres." + p.schema + ".t"
	want(t, c, "SELECT o.x, t.id, t.v FROM l.one o RIGHT JOIN "+table+" t ON t.v = o.x", "1|1|1", "20|2|20", "NULL|1|10", "NULL|2|2")
	want(t, c, "SELECT o.x, t.id, t.v FROM l.one o FULL JOIN "+table+" t ON t.v = o.x", "1|1|1", "20|2|20", "30|NULL|NULL", "NULL|1|10", "NULL|2|2")
	want(t, c, "SELECT o.x, t.v FROM l.one o JOIN "+table+" t ON t.v = o.x OR t.id = o.x", "1|1", "1|10", "20|20")
}
