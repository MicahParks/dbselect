package clickhouse

import (
	"context"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(ctx context.Context, login engine.Login) (string, error) {
	databases := []string{d.named}
	if d.named == "" {
		var err error
		if databases, err = engine.UserSchemas(ctx, d); err != nil {
			return "", err
		}
	}
	return loginScript(login, databases), nil
}

// loginScript makes a user that reads the tables and views of each database and may do nothing else: not even a
// temporary table, which is its own grant.
func loginScript(login engine.Login, databases []string) string {
	user := quote(login.Username)
	var b strings.Builder
	b.WriteString("CREATE USER " + user + " IDENTIFIED BY " + quoteValue(login.Password) + ";\n")
	for _, database := range databases {
		b.WriteString("GRANT SELECT ON " + quote(database) + ".* TO " + user + ";\n")
	}
	return b.String()
}
