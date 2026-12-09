package sqlserver

import (
	"context"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(_ context.Context, login engine.Login) (string, error) {
	return loginScript(login, d.info.Database), nil
}

// loginScript makes a server login and its user in the database, which reads every table and view there and
// their definitions.
func loginScript(login engine.Login, database string) string {
	name := quote(login.Username)
	var b strings.Builder
	b.WriteString("CREATE LOGIN " + name + " WITH PASSWORD = " + nLiteral(login.Password) + ";\n")
	if database != "" {
		b.WriteString("USE " + quote(database) + ";\n")
	}
	b.WriteString("CREATE USER " + name + " FOR LOGIN " + name + ";\n")
	b.WriteString("ALTER ROLE db_datareader ADD MEMBER " + name + ";\n")
	b.WriteString("GRANT VIEW DEFINITION TO " + name + ";\n")
	return b.String()
}
