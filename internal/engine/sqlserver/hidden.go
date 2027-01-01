package sqlserver

import (
	"context"
	"fmt"
)

// filteredSQL is whether a security policy filters a table's rows, the first of its columns whose values this login is
// shown masked, and whether the login may see what policies there are. A policy filters an administrator's reads too.
const filteredSQL = `
SELECT CASE WHEN EXISTS (SELECT 1 FROM sys.security_predicates f JOIN sys.security_policies p ON p.object_id = f.object_id
         WHERE f.target_object_id = o.id AND f.predicate_type = 0 AND p.is_enabled = 1) THEN 1 ELSE 0 END,
       COALESCE((SELECT MIN(c.name) FROM sys.columns c WHERE c.object_id = o.id AND c.is_masked = 1
         AND COALESCE(HAS_PERMS_BY_NAME(@p1, 'OBJECT', 'UNMASK', c.name, 'COLUMN'), HAS_PERMS_BY_NAME(DB_NAME(), 'DATABASE', 'UNMASK'), 0) = 0), ''),
       COALESCE(HAS_PERMS_BY_NAME(@p1, 'OBJECT', 'VIEW DEFINITION'), 0)
FROM (SELECT OBJECT_ID(@p1) AS id) o`

func (d *DB) hidden(ctx context.Context, schema, name string) (why, unsure string, err error) {
	var filtered, seen bool
	var masked string
	if err := d.db.QueryRowContext(ctx, filteredSQL, quote(schema, name)).Scan(&filtered, &masked, &seen); err != nil {
		return "", "", fmt.Errorf("failed to read the table's security policies: %w", err)
	}
	switch {
	case filtered:
		return "a security policy may hide some of its rows from this login", "", nil
	case masked != "":
		return "this login is shown the values of " + masked + " masked", "", nil
	case !seen:
		return "", "this login may not see whether a security policy hides rows from it", nil
	}
	return "", "", nil
}
