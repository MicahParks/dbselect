package oracle

import (
	"testing"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestTypedCommitHeard(t *testing.T) {
	eachServer(t, func(t *testing.T, s server) {
		db := open(t, s)
		const drop = "DROP TABLE typed_commit PURGE"
		enginetest.Try(t, db, drop)
		enginetest.Exec(t, db, "CREATE TABLE typed_commit (id NUMBER PRIMARY KEY)",
			"CREATE OR REPLACE PROCEDURE typed_commit_add(v NUMBER) IS BEGIN INSERT INTO typed_commit VALUES (v); COMMIT; END;")
		t.Cleanup(func() { enginetest.Exec(t, db, drop, "DROP PROCEDURE typed_commit_add") })
		const insert = "INSERT INTO typed_commit VALUES (%d)"
		c := enginetest.TypedCommits{Driver: Driver{}, URL: s.url(), Kept: "SELECT id FROM typed_commit WHERE id = %d", Ways: map[string][]string{
			"COMMIT":          {insert, "COMMIT %s"},
			"COMMIT WORK":     {insert + "; COMMIT WORK %s"},
			"a block":         {"BEGIN %s INSERT INTO typed_commit VALUES (%d); COMMIT; END;"},
			"a procedure":     {"CALL typed_commit_add(%d) %s"},
			"a schema change": {insert, "COMMENT ON TABLE typed_commit %s IS 'kept'"},
		}}
		enginetest.TypedCommitHeard(t, c)
		c.Call, c.Ways = true, map[string][]string{
			"one call's statement": {"INSERT INTO typed_commit %s VALUES (%d)"},
			"one call's block":     {"BEGIN %s INSERT INTO typed_commit VALUES (%d); END;"},
		}
		enginetest.TypedCommitHeard(t, c)
		enginetest.TypedStop(t, db, map[string]string{
			"DECLARE n NUMBER; BEGIN SELECT COUNT(*) INTO n FROM all_objects, all_objects, all_objects; END;": "the statement was cancelled: " + engine.KeptByThen,
			"INSERT INTO typed_commit SELECT COUNT(*) FROM all_objects, all_objects, all_objects":             "the statement was cancelled",
		})
	})
}
