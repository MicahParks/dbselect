package postgres

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestAnswered(t *testing.T) {
	said := func(severity, code string) error {
		return &pgconn.PgError{Severity: severity, SeverityUnlocalized: severity, Code: code}
	}
	for name, c := range map[string]struct {
		err  error
		want bool
	}{
		"a deferred constraint":                    {said("ERROR", "23505"), true},
		"a transaction that had failed":            {pgx.ErrTxCommitRollback, true},
		"a session that an administrator ended":    {said("FATAL", "57P01"), true},
		"one past transaction_timeout":             {said("FATAL", "25P04"), true},
		"PgBouncer, its server lost":               {said("FATAL", "08P01"), false},
		"Supavisor, its server lost":               {said("FATAL", "XX000"), false},
		"PgCat, its server lost":                   {said("FATAL", "58000"), false},
		"a log that can't be written":              {said("PANIC", "53100"), false},
		"CockroachDB, where it does not know":      {said("ERROR", "40003"), false},
		"a server older than the severity's field": {&pgconn.PgError{Severity: "ERROR", Code: "23505"}, true},
		"a lost connection":                        {errors.New("unexpected EOF"), false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := answered(c.err); got != c.want {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}
