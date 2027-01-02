package oracle

// PL/SQL takes SYS.DBMS_OUTPUT for a part of an object named SYS in the session's current schema, and looks for the
// schema SYS only where there is none. A session's current schema may be another login's, by a logon trigger, and a
// package of theirs by that name would answer as Oracle's own, with the rights of whoever runs the block. SQL reads
// SYS as the schema alone, a CALL too, and so do the tables that a block's own SQL reads. Nothing in PL/SQL names the
// schema alone. So each block that names a package of Oracle's refuses to go on where there is such an object, and each
// connection refuses to open.

// refusesPlanted is the statement that refuses. A block is compiled before, which runs nothing.
const refusesPlanted = `  DECLARE
    planted NUMBER;
  BEGIN
    IF SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') <> SYS_CONTEXT('USERENV', 'SESSION_USER') THEN
      SELECT COUNT(*) INTO planted FROM sys.all_objects o WHERE o.owner = SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') AND o.object_name = 'SYS';
      IF planted > 0 THEN
        RAISE_APPLICATION_ERROR(-20000, 'The schema ' || SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') || ', in which this login''s sessions begin, has an object named SYS. Oracle would run it in the place of its own packages, with your rights. Drop it first.');
      END IF;
    END IF;
  END;
`

// unplanted is a block that runs only where the names of Oracle's packages in it are Oracle's. Its parameters stay as
// they are.
func unplanted(block string) string { return "BEGIN\n" + refusesPlanted + block + "\nEND;" }
