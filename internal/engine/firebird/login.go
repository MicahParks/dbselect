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
	b.WriteString("  DECLARE VARIABLE n VARCHAR(63);\n  DECLARE VARIABLE q VARCHAR(126);\n  DECLARE VARIABLE i INTEGER;\n")
	b.WriteString("BEGIN\n")
	b.WriteString("  FOR SELECT TRIM(RDB$RELATION_NAME) FROM RDB$RELATIONS WHERE COALESCE(RDB$SYSTEM_FLAG, 0) = 0 INTO :n DO\n")
	// A quote in a name is doubled by hand: a function of the database's own may be named REPLACE, and would run instead.
	b.WriteString(`  BEGIN
    q = ''; i = 1;
    WHILE (i <= CHAR_LENGTH(n)) DO
    BEGIN
      q = q || SUBSTRING(n FROM i FOR 1);
      IF (SUBSTRING(n FROM i FOR 1) = '"') THEN q = q || '"';
      i = i + 1;
    END
    EXECUTE STATEMENT 'GRANT SELECT ON "' || q || '" TO USER ` + strings.ReplaceAll(user, "'", "''") + "';\n  END\n")
	b.WriteString("END\n")
	return b.String()
}
