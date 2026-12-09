package firebird

import (
	"context"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(_ context.Context, login engine.Login) (string, error) {
	return loginScript(login), nil
}

// loginScript makes a user of the server and grants it SELECT on each table and view of the database there is:
// Firebird grants no schema or database at once, so one made later needs its own grant.
func loginScript(login engine.Login) string {
	user := engine.FoldedName(login.Username, quote)
	var b strings.Builder
	b.WriteString("CREATE USER " + user + " PASSWORD " + engine.Literal(login.Password) + ";\n")
	b.WriteString("EXECUTE BLOCK AS\n")
	b.WriteString("  DECLARE VARIABLE n VARCHAR(63);\n")
	b.WriteString("BEGIN\n")
	b.WriteString("  FOR SELECT TRIM(RDB$RELATION_NAME) FROM RDB$RELATIONS WHERE COALESCE(RDB$SYSTEM_FLAG, 0) = 0 INTO :n DO\n")
	b.WriteString(`    EXECUTE STATEMENT 'GRANT SELECT ON "' || REPLACE(:n, '"', '""') || '" TO USER ` + strings.ReplaceAll(user, "'", "''") + "';\n")
	b.WriteString("END\n")
	return b.String()
}
