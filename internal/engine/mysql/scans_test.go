package mysql

import (
	"errors"
	"slices"
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

func TestRowsOf(t *testing.T) {
	for name, tt := range map[string]struct {
		text, want string
		why        *engine.PassedOver
	}{
		"a query":                  {text: "SELECT 'DELETE' FROM t", want: "SELECT 'DELETE' FROM t"},
		"an update":                {text: "UPDATE LOW_PRIORITY `é` AS x SET a = 'é WHERE', b = (SELECT 1 FROM u WHERE c = 2) WHERE a = 'ü' LIMIT 3", want: "SELECT * FROM `é` AS x WHERE a = 'ü' LIMIT 3"},
		"a delete":                 {text: "DELETE /* é */ QUICK FROM `t` WHERE a = 'é' RETURNING id", want: "SELECT * FROM `t` WHERE a = 'é' "},
		"a delete by another name": {text: "DELETE t FROM t JOIN u ON u.id = t.id WHERE u.a = 1", why: passedTables},
		"a delete that uses":       {text: "DELETE FROM t USING t JOIN u WHERE t.id = u.id", why: passedTables},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := rowsOf(tt.text, sqlsplit.MySQL)
			var why *engine.PassedOver
			if errors.As(err, &why); got != tt.want || why != tt.why {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}

func TestReadExpanded(t *testing.T) {
	got, err := readExpanded("/* select#1 */ select `x`.`é` AS `é` from `d`.`orders` `x` join `d`.`ü` where (`x`.`é` = 'é') order by `x`.`é`,`d`.`ü`.`b` desc limit 10", sqlsplit.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.sort, []string{"`x`.`é`", "`d`.`ü`.`b` desc"}) || got.tables["x"] != (engine.TableName{Schema: "d", Name: "orders"}) || got.tables["ü"].Name != "ü" {
		t.Fatalf("got %+v", got)
	}
	if _, err := readExpanded("/* select#1 */ select 1 from `d`.`a` `x` where exists(/* select#2 */ select 1 from `d`.`b` `x`)", sqlsplit.MySQL); !errors.Is(err, passedUnread) {
		t.Fatalf("one name for two tables: %v", err)
	}
}
