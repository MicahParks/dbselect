package mysql

import (
	"os"
	"strings"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

// A query of the server's list is planned where that runs no function of an account that is neither the one that asks nor
// an administrator's. Each such function here refuses to run, which the reason then says.
func TestOthersQueriesAreNotRun(t *testing.T) {
	t.Parallel()
	for name, server := range servers {
		t.Run(name, func(t *testing.T) {
			server.ends(t)
			t.Parallel()
			raw := os.Getenv(server.env)
			if raw == "" {
				t.Skipf("%s is not set", server.env)
			}
			root := enginetest.OpenURL(t, Driver{}, enginetest.As(t, raw, "root", "dbselect"))
			drop := []string{"DROP DATABASE IF EXISTS others", "DROP DATABASE IF EXISTS others_hidden", "DROP USER IF EXISTS 'others_maker'@'%'", "DROP USER IF EXISTS 'others_reader'@'%'"}
			enginetest.Try(t, root, drop...)
			t.Cleanup(func() { enginetest.Try(t, root, drop...) })
			tells := func(name string) string {
				return "CREATE DEFINER = 'others_maker'@'%' FUNCTION " + name + "(x INT) RETURNS INT DETERMINISTIC SQL SECURITY INVOKER BEGIN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'it ran'; RETURN x; END"
			}
			view := "CREATE DEFINER = 'others_maker'@'%' SQL SECURITY "
			enginetest.ExecCommitted(t, root, "CREATE DATABASE others CHARACTER SET utf8mb4", "CREATE DATABASE others_hidden",
				"CREATE USER 'others_maker'@'%' IDENTIFIED BY 'others_Maker1'", "GRANT ALL ON others.* TO 'others_maker'@'%'", "GRANT ALL ON others_hidden.* TO 'others_maker'@'%'",
				"CREATE USER 'others_reader'@'%' IDENTIFIED BY 'others_Reader1'", "GRANT SELECT, SHOW VIEW, EXECUTE ON others.* TO 'others_reader'@'%'",
				"CREATE TABLE others.t (id INT PRIMARY KEY, a INT)", "INSERT INTO others.t VALUES (1, 1), (2, 2), (3, 3)",
				tells("others.tells"), tells("others.`te ll``s`"), tells("others.`1téll$`"), tells("others_hidden.tells_unseen"),
				view+"INVOKER VIEW others.seen AS SELECT MAX(others.tells(1)) AS a FROM others.t",
				view+"INVOKER VIEW others.seen_one AS SELECT (SELECT others.tells(1)) AS a",
				view+"INVOKER VIEW others.seen_again AS SELECT * FROM others.seen",
				view+"DEFINER VIEW others.seen_hidden AS SELECT MAX(others_hidden.tells_unseen(1)) AS a FROM others.t",
				"CREATE FUNCTION others.asks(x INT) RETURNS INT DETERMINISTIC RETURN others.tells(x)",
				"CREATE FUNCTION others.adds(x INT) RETURNS INT DETERMINISTIC RETURN x + 1",
				"CREATE FUNCTION others.asks_hidden(x INT) RETURNS INT DETERMINISTIC RETURN others_hidden.tells_unseen(x)",
				"CREATE VIEW others.plain AS SELECT id, others.adds(a) AS a FROM others.t")
			for name, tt := range map[string]struct{ sql, names string }{
				"in a subquery":                   {"SELECT * FROM t WHERE id = (SELECT tells(a) FROM t LIMIT 1)", "`others`.`tells` of the account others_maker@%"},
				"for a key":                       {"SELECT * FROM others.t WHERE id = others.TELLS(1)", "`others`.`tells`"},
				"in a derived table":              {"SELECT * FROM (SELECT tells(1) AS x) d", "`others`.`tells`"},
				"behind a view":                   {"SELECT * FROM t WHERE id = (SELECT a FROM seen)", "`others`.`tells`"},
				"behind a view of a view":         {"SELECT * FROM t WHERE id = (SELECT a FROM seen_again)", "`others`.`tells`"},
				"behind a view of one row":        {"SELECT * FROM t JOIN seen_one s ON s.a = t.id", "`others`.`tells`"},
				"a name with a space":             {"SELECT * FROM t WHERE id = (SELECT `te ll``s`(a) FROM t LIMIT 1)", "`others`.`te ll``s`"},
				"a name by another accent":        {"SELECT * FROM t WHERE id = (SELECT 1TELL$(a) FROM t LIMIT 1)", "`others`.`1téll$`"},
				"behind a function":               {"SELECT * FROM t WHERE id = (SELECT asks(a) FROM t LIMIT 1)", ""},
				"behind a view, out of sight":     {"SELECT * FROM t WHERE id = (SELECT a FROM seen_hidden)", "tells_unseen`"},
				"behind a function, out of sight": {"SELECT * FROM t WHERE id = (SELECT asks_hidden(a) FROM t LIMIT 1)", ""},
				"an administrator's function":     {"SELECT * FROM t WHERE id = (SELECT adds(a) FROM t LIMIT 1)", "-"},
				"a view of such a function":       {"SELECT * FROM plain WHERE a = 2", "-"},
				"none":                            {"SELECT * FROM t WHERE a = 2", "-"},
			} {
				for who, db := range map[string]engine.DB{"root": root, "a reader": enginetest.OpenURL(t, Driver{}, strings.Replace(enginetest.As(t, raw, "others_reader", "others_Reader1"), "/dbselect", "/others", 1))} {
					t.Run(name+", to "+who, func(t *testing.T) {
						out := enginetest.Suggest(t, db, engine.PlannedQuery{QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new(tt.sql), Sample: new(tt.sql), Database: new("others")}.Build()})
						why := ""
						for _, p := range out.GetPassed() {
							why += p.GetReason()
						}
						if strings.Contains(why, "it ran") {
							t.Errorf("planning ran it: %s", why)
						}
						left := strings.Contains(why, "so it was not planned")
						switch {
						case tt.names == "-" && left && who == "root":
							t.Errorf("passed over for %s", why)
						case tt.names != "-" && (!left || !strings.Contains(why, tt.names)):
							t.Errorf("passed over for %q, which should name %s", why, tt.names)
						case left != (len(out.GetNotes()) == 1):
							t.Errorf("the notes are %q", out.GetNotes())
						}
					})
				}
			}
			t.Run("the customer's own", func(t *testing.T) {
				out := enginetest.Suggest(t, root, engine.PlannedQuery{Typed: true, QueryStatistic: dbselectv1.QueryStatistic_builder{Query: new("SELECT * FROM t WHERE id = (SELECT tells(a) FROM t LIMIT 1)"), Database: new("others")}.Build()})
				if len(out.GetPassed()) != 1 || !strings.Contains(out.GetPassed()[0].GetReason(), "it ran") {
					t.Errorf("it was not planned: %v", out)
				}
			})
		})
	}
}
