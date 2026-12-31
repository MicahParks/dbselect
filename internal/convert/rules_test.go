package convert_test

import (
	"reflect"
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/convert"
)

func TestRules(t *testing.T) {
	const (
		postgres  = dbselectv1.Engine_ENGINE_POSTGRESQL
		mysql     = dbselectv1.Engine_ENGINE_MYSQL
		mariadb   = dbselectv1.Engine_ENGINE_MARIADB
		sqlite    = dbselectv1.Engine_ENGINE_SQLITE
		sqlserver = dbselectv1.Engine_ENGINE_SQLSERVER
		oracle    = dbselectv1.Engine_ENGINE_ORACLE
	)
	list := []convert.Rule{{Column: "status", Op: "IN", Values: []string{"new", "it's"}}}
	between := []convert.Rule{{Column: "age", Op: ">=", Values: []string{"0"}}, {Column: "age", Op: "<=", Values: []string{"120"}}}
	tests := map[string]struct {
		engine dbselectv1.Engine
		text   string
		want   []convert.Rule
		unread bool
	}{
		"a list in PostgreSQL": {engine: postgres, text: `((status)::text = ANY ((ARRAY['new'::character varying, 'it''s'::character varying])::text[]))`, want: list},
		"a list in MySQL":      {engine: mysql, text: "(`status` in (_utf8mb4\\'new\\',_utf8mb4\\'it\\\\\\'s\\'))", want: list},
		"a list in MariaDB":    {engine: mariadb, text: "`status` in ('new','it''s')", want: list},
		"a list in SQLite":     {engine: sqlite, text: `status IN ('new', 'it''s')`, want: list},
		"a list in SQL Server": {engine: sqlserver, text: `([status]='new' OR [status]='it''s')`, want: list},
		"a list in Oracle":     {engine: oracle, text: `status IN ('new', 'it''s')`, want: list},
		"a range":              {engine: postgres, text: `((age >= 0) AND (age <= 120))`, want: between},
		"between":              {engine: oracle, text: `age BETWEEN 0 AND 120`, want: between},
		"a value first":        {engine: sqlite, text: `0 < age`, want: []convert.Rule{{Column: "age", Op: ">", Values: []string{"0"}}}},
		"a length":             {engine: sqlserver, text: `(len([code])>=(3))`, want: []convert.Rule{{Column: "code", Op: ">=", Length: true, Values: []string{"3"}}}},
		"two columns":          {engine: postgres, text: `(ends > starts)`, want: []convert.Rule{{Column: "ends", Op: ">", Other: "starts"}}},
		"a rule NULL need not keep": {engine: postgres, text: `((age IS NULL) OR (age > 5))`,
			want: []convert.Rule{{Column: "age", Op: ">", Values: []string{"5"}}}},
		"not NULL":                  {engine: oracle, text: `"status" IS NOT NULL`, want: []convert.Rule{{Column: "status", Op: "IS NOT NULL"}}},
		"two columns, either":       {engine: postgres, text: `((age > 5) OR (code = 'x'))`, unread: true},
		"NULL of another column":    {engine: postgres, text: `((age IS NULL) OR (code = 'x'))`, unread: true},
		"a regular expression":      {engine: postgres, text: `(code ~ '^[a-z]+$')`, unread: true},
		"a sum":                     {engine: postgres, text: `((age + starts) > 5)`, unread: true},
		"one part that is not read": {engine: postgres, text: `((age > 5) AND (code ~ 'x'))`, unread: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := convert.Rules(tt.engine, tt.text, []string{"status", "age", "code", "starts", "ends"})
			if ok == tt.unread {
				t.Fatalf("read %v: %+v", ok, got)
			}
			if ok && !reflect.DeepEqual(got, tt.want) {
				t.Errorf("read %+v, want %+v", got, tt.want)
			}
		})
	}
}
