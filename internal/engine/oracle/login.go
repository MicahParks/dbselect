package oracle

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

func (d *DB) ReadOnlyLoginScript(ctx context.Context, login engine.Login) (string, error) {
	schemas, err := engine.UserSchemas(ctx, d)
	if err != nil {
		return "", err
	}
	return loginScript(login, schemas, d.info.ServerVersion)
}

// loginScript makes a user that may sign in and read the tables and views of each schema, by READ, which takes
// no lock as SELECT … FOR UPDATE does. From 23 a schema privilege reads tables made later too; before it, a
// block grants each one there is.
func loginScript(login engine.Login, schemas []string, version string) (string, error) {
	if strings.Contains(login.Password, `"`) {
		return "", errors.New("an Oracle password cannot hold a double quote: choose another")
	}
	user := engine.FoldedName(login.Username, quote)
	var b strings.Builder
	b.WriteString("CREATE USER " + user + ` IDENTIFIED BY "` + login.Password + `";` + "\n")
	b.WriteString("GRANT CREATE SESSION TO " + user + ";\n")
	if majorOf(version) >= 23 {
		for _, schema := range schemas {
			b.WriteString("GRANT READ ANY TABLE ON SCHEMA " + quote(schema) + " TO " + user + ";\n")
		}
		return b.String(), nil
	}
	owners := make([]string, len(schemas))
	for i, schema := range schemas {
		owners[i] = engine.Literal(schema)
	}
	b.WriteString("BEGIN\n")
	b.WriteString("  FOR o IN (SELECT owner, object_name FROM sys.all_objects WHERE owner IN (" + strings.Join(owners, ", ") + ") AND object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW') AND object_name NOT LIKE 'BIN$%') LOOP\n")
	b.WriteString(`    EXECUTE IMMEDIATE 'GRANT READ ON "' || o.owner || '"."' || o.object_name || '" TO ` + strings.ReplaceAll(user, "'", "''") + "';\n")
	b.WriteString("  END LOOP;\n")
	b.WriteString("END;\n/\n")
	return b.String(), nil
}

// majorOf is the first number of a version a dot follows: 23 of "26ai (23.26.0.0.0)", 19 of "19.0.0.0.0".
func majorOf(version string) int {
	m := majorVersion.FindStringSubmatch(version)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

var majorVersion = regexp.MustCompile(`(\d+)\.`)
