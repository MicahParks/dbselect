package postgres

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestDescribeReferenced(t *testing.T) {
	tests := map[string]struct {
		code, message string
		want          bool
	}{
		"no action":                  {code: "23503", message: `update or delete on table "p" violates foreign key constraint "c_p_fkey" on table "c"`, want: true},
		"restrict, PostgreSQL 18":    {code: "23001", message: `update or delete on table "p" violates RESTRICT setting of foreign key constraint "c_p_fkey" on table "c"`, want: true},
		"CockroachDB's delete":       {code: "23503", message: `delete on table "p" violates foreign key constraint "c_p_fkey" on table "c"`, want: true},
		"a row naming a missing key": {code: "23503", message: `insert or update on table "c" violates foreign key constraint "c_p_fkey"`},
		"another restrict violation": {code: "23001", message: `some other restriction`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := describe(&pgconn.PgError{Code: tc.code, Message: tc.message}).GetReferenced(); got != tc.want {
				t.Errorf("referenced = %v, want %v", got, tc.want)
			}
		})
	}
}
