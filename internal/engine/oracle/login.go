package oracle

import (
	"context"
	"errors"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(ctx context.Context, login engine.Login) (string, error) {
	schemas, err := engine.UserSchemas(ctx, d)
	if err != nil {
		return "", err
	}
	return loginScript(login, schemas, d.major)
}

// loginScript makes a user that may sign in and read the tables and views of each schema, by READ, which takes
// no lock as SELECT … FOR UPDATE does. From 23 a schema privilege reads tables made later too; before it, a
// block grants each one there is.
func loginScript(login engine.Login, schemas []string, major int) (string, error) {
	if strings.Contains(login.Password, `"`) {
		return "", errors.New("an Oracle password cannot hold a double quote: choose another")
	}
	user := engine.FoldedName(login.Username, quote)
	var b strings.Builder
	b.WriteString("CREATE USER " + user + ` IDENTIFIED BY "` + login.Password + `";` + "\n")
	b.WriteString("GRANT CREATE SESSION TO " + user + ";\n")
	if major >= 23 {
		for _, schema := range schemas {
			b.WriteString("GRANT READ ANY TABLE ON SCHEMA " + quote(schema) + " TO " + user + ";\n")
		}
		return b.String(), nil
	}
	owners := make([]string, len(schemas))
	for i, schema := range schemas {
		owners[i] = engine.Literal(schema)
	}
	b.WriteString("DECLARE\n  failed NUMBER;\n  there NUMBER;\nBEGIN\n")
	b.WriteString("  FOR o IN (SELECT owner, object_name FROM sys.all_objects WHERE owner IN (" + strings.Join(owners, ", ") + ") AND object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW') AND object_name NOT LIKE 'BIN$%') LOOP\n")
	b.WriteString("    BEGIN\n")
	b.WriteString(`      EXECUTE IMMEDIATE 'GRANT READ ON "' || o.owner || '"."' || o.object_name || '" TO ` + strings.ReplaceAll(user, "'", "''") + "';\n")
	b.WriteString("    EXCEPTION WHEN OTHERS THEN\n")
	b.WriteString("      -- Pass over a view with errors, which nobody can read, and what was dropped meanwhile.\n")
	b.WriteString("      failed := SQLCODE;\n")
	b.WriteString("      SELECT COUNT(*) INTO there FROM sys.all_objects WHERE owner = o.owner AND object_name = o.object_name;\n")
	b.WriteString("      IF failed <> -4063 AND (failed <> -942 OR there > 0) THEN\n        RAISE;\n      END IF;\n")
	b.WriteString("    END;\n  END LOOP;\nEND;\n/\n")
	return b.String(), nil
}
