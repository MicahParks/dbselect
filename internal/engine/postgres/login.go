package postgres

import (
	"context"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(ctx context.Context, login engine.Login) (string, error) {
	schemas, err := engine.UserSchemas(ctx, d)
	if err != nil {
		return "", err
	}
	return loginScript(login, d.info.Database, schemas, d.cockroach || major(d.info.ServerVersion) < 15), nil
}

// loginScript makes a role that signs in, reads the tables, views, and sequences of each schema, those made later
// included, and holds its transactions read-only. Where every role may create in public (publicCreates: PostgreSQL
// before 15, and CockroachDB, whatever PostgreSQL it reports: 18 on 26.4), only a revoke from PUBLIC stops it, for
// every role: the script says so and leaves it to the customer.
func loginScript(login engine.Login, database string, schemas []string, publicCreates bool) string {
	role := ident(login.Username)
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	line("CREATE ROLE " + role + " LOGIN PASSWORD " + engine.Literal(login.Password) + ";")
	line("ALTER ROLE " + role + " SET default_transaction_read_only = on;")
	line("GRANT CONNECT ON DATABASE " + ident(database) + " TO " + role + ";")
	for _, schema := range schemas {
		s := ident(schema)
		line("GRANT USAGE ON SCHEMA " + s + " TO " + role + ";")
		line("GRANT SELECT ON ALL TABLES IN SCHEMA " + s + " TO " + role + ";")
		line("GRANT SELECT ON ALL SEQUENCES IN SCHEMA " + s + " TO " + role + ";")
		line("ALTER DEFAULT PRIVILEGES IN SCHEMA " + s + " GRANT SELECT ON TABLES TO " + role + ";")
	}
	if publicCreates {
		line("-- Every role may create tables in public. This stops it for every role:")
		line("-- REVOKE CREATE ON SCHEMA public FROM PUBLIC;")
	}
	return b.String()
}

func atoi(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}

// major is a release's major version: 14 of "14.20 (Debian 14.20-1.pgdg13+1)".
func major(version string) int {
	m, _, _ := strings.Cut(version, ".")
	return atoi(m)
}
