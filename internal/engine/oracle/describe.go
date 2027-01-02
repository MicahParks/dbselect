package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// errCommand refuses a command of SQL*Plus's that the database has no answer for.
var errCommand = errors.New("the command has no answer")

// answer is what answers a command of SQL*Plus's from the catalog.
func answer(ctx context.Context, conn *sql.Conn, cmd *sqlsplit.Command) ([]sqldb.Answer, error) {
	first := func() string {
		if len(cmd.Args) > 0 {
			return strings.Trim(cmd.Args[0], `'"`)
		}
		return ""
	}
	switch cmd.Name {
	case "DESCRIBE":
		return describeObject(ctx, conn, cmd.Args[0])
	case "SHOW ERRORS":
		return errorsOf(cmd.Args)
	case "SHOW USER":
		return []sqldb.Answer{{Query: `SELECT USER AS "User" FROM sys.dual`}}, nil
	case "SHOW CON_NAME":
		return []sqldb.Answer{{Query: `SELECT SYS_CONTEXT('USERENV', 'CON_NAME') AS "CON_NAME" FROM sys.dual`}}, nil
	case "SHOW PARAMETERS", "SHOW SPPARAMETERS":
		view := "sys.v_$parameter"
		if cmd.Name == "SHOW SPPARAMETERS" {
			view = "sys.v_$spparameter"
		}
		return []sqldb.Answer{{
			Query: `SELECT name AS "Name", type AS "Type", display_value AS "Value" FROM ` + view + `
WHERE INSTR(LOWER(name), LOWER(:1)) > 0 OR :2 IS NULL ORDER BY name`,
			Args: []any{first(), first()},
		}}, nil
	}
	return nil, fmt.Errorf("%w: %s", errCommand, cmd.Name)
}

// nameParts is an object's name as SQL reads it: a part in quotes as it stands, another in capitals.
func nameParts(text string) ([]string, error) {
	var parts []string
	var b strings.Builder
	quoted, any := false, false
	for _, c := range text {
		switch {
		case c == '"':
			quoted, any = !quoted, true
		case c == '.' && !quoted:
			parts = append(parts, b.String())
			b.Reset()
			any = false
		case quoted:
			b.WriteRune(c)
		case c == '@':
			return nil, fmt.Errorf("%w: DESCRIBE reads this database alone, not one behind a link", errCommand)
		default:
			b.WriteString(strings.ToUpper(string(c)))
			any = true
		}
	}
	if quoted || !any || len(parts) > 2 {
		return nil, fmt.Errorf("%w: %s is no object's name", errCommand, text)
	}
	return append(parts, b.String()), nil
}

// object is one of the catalog's, and the program inside a package that a name goes on to.
type object struct {
	owner, name, kind, program string
}

// resolveSQL is what a name reaches, its own schema's before a public synonym's.
const resolveSQL = `
SELECT owner, object_name, object_type FROM sys.all_objects
WHERE object_name = :1 AND subobject_name IS NULL
  AND (owner = NVL(:2, SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA'))
         AND object_type IN ('TABLE', 'VIEW', 'MATERIALIZED VIEW', 'PROCEDURE', 'FUNCTION', 'PACKAGE', 'TYPE', 'SYNONYM')
       OR :3 IS NULL AND owner = 'PUBLIC' AND object_type = 'SYNONYM')
ORDER BY CASE owner WHEN 'PUBLIC' THEN 1 ELSE 0 END, CASE object_type WHEN 'TABLE' THEN 0 ELSE 1 END`

func resolve(ctx context.Context, conn *sql.Conn, owner, name string) (*object, error) {
	// A synonym may name another; the server allows no loop, and this bounds one that is being changed.
	for range 16 {
		var o object
		err := conn.QueryRowContext(ctx, resolveSQL, name, owner, owner).Scan(&o.owner, &o.name, &o.kind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if o.kind != "SYNONYM" {
			return &o, nil
		}
		var link sql.NullString
		var tableOwner sql.NullString
		err = conn.QueryRowContext(ctx, "SELECT table_owner, table_name, db_link FROM sys.all_synonyms WHERE owner = :1 AND synonym_name = :2", o.owner, o.name).Scan(&tableOwner, &name, &link)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if link.Valid {
			return nil, fmt.Errorf("%w: %s is a synonym for an object behind a database link", errCommand, o.name)
		}
		owner = tableOwner.String
	}
	return nil, nil
}

func describeObject(ctx context.Context, conn *sql.Conn, text string) ([]sqldb.Answer, error) {
	parts, err := nameParts(text)
	if err != nil {
		return nil, err
	}
	var found *object
	switch len(parts) {
	case 1:
		found, err = resolve(ctx, conn, "", parts[0])
	case 2:
		if found, err = resolve(ctx, conn, parts[0], parts[1]); found == nil && err == nil {
			if found, err = resolve(ctx, conn, "", parts[0]); found != nil {
				found.program = parts[1]
			}
		}
	case 3:
		if found, err = resolve(ctx, conn, parts[0], parts[1]); found != nil {
			found.program = parts[2]
		}
	}
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, fmt.Errorf("%w: no object that this login can see is named %s", errCommand, text)
	}
	switch found.kind {
	case "TABLE", "VIEW", "MATERIALIZED VIEW":
		return []sqldb.Answer{{Query: describedSQL, Args: []any{found.owner, found.name}}}, nil
	case "TYPE":
		return []sqldb.Answer{
			{Query: attributesSQL, Args: []any{found.owner, found.name}},
			{Query: programsSQL, Args: []any{found.owner, found.name, "", ""}, Optional: true},
		}, nil
	case "PACKAGE":
		return []sqldb.Answer{{Query: programsSQL, Args: []any{found.owner, found.name, found.program, found.program}}}, nil
	}
	return []sqldb.Answer{{Query: programSQL, Args: []any{found.owner, found.name}}}, nil
}

// describedType is a column's type as its definition writes it.
const describedType = `CASE
         WHEN c.data_type_owner IS NOT NULL AND c.data_type_owner <> 'PUBLIC' THEN c.data_type_owner || '.' || c.data_type
         WHEN c.data_type IN ('CHAR', 'VARCHAR2') THEN c.data_type || '(' || c.char_length || CASE c.char_used WHEN 'C' THEN ' CHAR' END || ')'
         WHEN c.data_type IN ('NCHAR', 'NVARCHAR2') THEN c.data_type || '(' || c.char_length || ')'
         WHEN c.data_type = 'RAW' THEN c.data_type || '(' || c.data_length || ')'
         WHEN c.data_type = 'NUMBER' AND c.data_precision IS NOT NULL THEN 'NUMBER(' || c.data_precision || CASE WHEN c.data_scale <> 0 THEN ',' || c.data_scale END || ')'
         WHEN c.data_type = 'NUMBER' AND c.data_scale = 0 THEN 'NUMBER(38)'
         WHEN c.data_type = 'FLOAT' THEN 'FLOAT(' || c.data_precision || ')'
         ELSE c.data_type END`

const describedSQL = `SELECT c.column_name AS "Name", CASE c.nullable WHEN 'N' THEN 'NOT NULL' END AS "Null?", ` + describedType + ` AS "Type"
FROM sys.all_tab_columns c
WHERE c.owner = :1 AND c.table_name = :2
ORDER BY c.column_id`

const attributesSQL = `SELECT a.attr_name AS "Name",
       CASE WHEN a.attr_type_owner IS NOT NULL THEN a.attr_type_owner || '.' END || a.attr_type_name
         || CASE WHEN a.length IS NOT NULL THEN '(' || a.length || ')'
                 WHEN a.precision IS NOT NULL THEN '(' || a.precision || CASE WHEN a.scale <> 0 THEN ',' || a.scale END || ')' END AS "Type"
FROM sys.all_type_attrs a
WHERE a.owner = :1 AND a.type_name = :2
ORDER BY a.attr_no`

const argumentColumns = `NVL(a.argument_name, CASE a.position WHEN 0 THEN 'RETURN' END) AS "Argument",
       CASE WHEN a.type_name IS NOT NULL THEN a.type_owner || '.' || a.type_name || CASE WHEN a.type_subname IS NOT NULL THEN '.' || a.type_subname END
            ELSE NVL(a.pls_type, a.data_type) END AS "Type", a.in_out AS "In/Out", CASE a.defaulted WHEN 'Y' THEN 'DEFAULT' END AS "Default?"`

// programsSQL is a package's or a type's programs, or the one named, each with its arguments: one without any is a row
// of its own.
const programsSQL = `SELECT p.procedure_name AS "Program",
       CASE WHEN MIN(a.position) OVER (PARTITION BY p.subprogram_id) = 0 THEN 'FUNCTION' ELSE 'PROCEDURE' END AS "Kind",
       ` + argumentColumns + `
FROM sys.all_procedures p LEFT JOIN sys.all_arguments a ON a.owner = p.owner AND a.object_id = p.object_id AND a.subprogram_id = p.subprogram_id
     AND a.data_level = 0 AND a.data_type IS NOT NULL
WHERE p.owner = :1 AND p.object_name = :2 AND p.procedure_name IS NOT NULL AND (p.procedure_name = :3 OR :4 IS NULL)
ORDER BY p.subprogram_id, a.sequence`

// programSQL is a procedure's or a function's own.
const programSQL = `SELECT p.object_name AS "Program", p.object_type AS "Kind",
       ` + argumentColumns + `
FROM sys.all_procedures p LEFT JOIN sys.all_arguments a ON a.owner = p.owner AND a.object_id = p.object_id AND a.package_name IS NULL
     AND a.data_level = 0 AND a.data_type IS NOT NULL
WHERE p.owner = :1 AND p.object_name = :2 AND p.object_type IN ('PROCEDURE', 'FUNCTION')
ORDER BY a.sequence`

// errorsOf is SHOW ERRORS: those of the object it names, as TYPE [schema.]name, or of all of the login's own, the last
// compiled first, where SQL*Plus shows the last one its session compiled.
func errorsOf(args []string) ([]sqldb.Answer, error) {
	const columns = `SELECT e.type AS "Type", e.name AS "Name", e.line AS "Line", e.position AS "Column", e.text AS "Error", e.attribute AS "Severity"
`
	if len(args) == 0 {
		return []sqldb.Answer{{Query: columns + `FROM sys.user_errors e LEFT JOIN sys.user_objects o ON o.object_name = e.name AND o.object_type = e.type
ORDER BY o.last_ddl_time DESC NULLS LAST, e.name, e.type, e.sequence`}}, nil
	}
	parts, err := nameParts(args[len(args)-1])
	if err != nil {
		return nil, err
	}
	if len(args) < 2 || len(parts) > 2 {
		return nil, fmt.Errorf("%w: write SHOW ERRORS alone, or with the object's kind and name: SHOW ERRORS PROCEDURE my_proc", errCommand)
	}
	owner := ""
	if len(parts) == 2 {
		owner = parts[0]
	}
	return []sqldb.Answer{{
		Query: columns + `FROM sys.all_errors e
WHERE e.type = :1 AND e.name = :2 AND e.owner = NVL(:3, SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA'))
ORDER BY e.sequence`,
		Args: []any{strings.ToUpper(strings.Join(args[:len(args)-1], " ")), parts[len(parts)-1], owner},
	}}, nil
}
