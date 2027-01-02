package sqlserver

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// asNamed is a view's or a trigger's definition under the name it has, as renamed is a routine's. kind is the word before
// that name.
func asNamed(definition, kind, schema, name string) string {
	before, after, found := sqlsplit.CutWord(definition, sqlsplit.TSQL, kind)
	parts, rest := sqlsplit.CutName(after, sqlsplit.TSQL)
	if !found || len(parts) == 0 || parts[len(parts)-1].Text == name && (len(parts) == 1 || parts[len(parts)-2].Text == schema) {
		return definition
	}
	return before + kind + " " + quote(schema, name) + rest
}

// module is what a view or a trigger keeps of the session that made it, and what a trigger was given since, none of
// which its definition says.
type module struct {
	nullsOff, identifiersOff bool
	// again gives a trigger its place among its table's, and its extended properties.
	again []string
}

const moduleSQL = `SELECT m.uses_ansi_nulls, m.uses_quoted_identifier FROM sys.sql_modules m WHERE m.object_id = OBJECT_ID(@p1)`

// module reads a view's or a trigger's, and is one of the settings every session has where there is none.
func (d *DB) module(ctx context.Context, schema, name string) (module, error) {
	nulls, identifiers := true, true
	if d.plan == nil {
		err := d.row(ctx, moduleSQL, quote(schema, name)).Scan(&nulls, &identifiers)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return module{}, fmt.Errorf("failed to read what %s was made under: %w", name, err)
		}
	}
	return module{nullsOff: !nulls, identifiersOff: !identifiers}, nil
}

// made are the statements that make one from its definition as it was made.
func (m module) made(definition string) []string {
	var before, after []string
	if m.nullsOff {
		before, after = append(before, "SET ANSI_NULLS OFF"), append(after, "SET ANSI_NULLS ON")
	}
	if m.identifiersOff {
		before, after = append(before, "SET QUOTED_IDENTIFIER OFF"), append(after, "SET QUOTED_IDENTIFIER ON")
	}
	return append(append(append(before, definition), after...), m.again...)
}

const firedSQL = `
SELECT te.type_desc, te.is_first
FROM sys.trigger_events te
WHERE te.object_id = OBJECT_ID(@p1) AND (te.is_first = 1 OR te.is_last = 1)
ORDER BY te.type`

// triggerName is the name a trigger's definition gives it, empty where it is read as having none.
func triggerName(definition string) string {
	_, after, _ := sqlsplit.CutWord(definition, sqlsplit.TSQL, "TRIGGER")
	parts, _ := sqlsplit.CutName(after, sqlsplit.TSQL)
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1].Text
}

// onTable is a CREATE TRIGGER that names its table's schema where it names none: SQL Server looks for a bare name in the
// default schema of the login that runs it, and then in dbo.
func onTable(definition, schema string) string {
	tokens := sqlsplit.Tokens(definition, sqlsplit.TSQL)
	is := func(i int, word string) bool { return i < len(tokens) && strings.EqualFold(tokens[i].Text, word) }
	made := false
	for i, t := range tokens {
		made = made || is(i, "TRIGGER")
		if !made || !is(i, "ON") || t.Kind != sqlsplit.Word {
			continue
		}
		// ON DATABASE and ON ALL SERVER are no table's.
		if i+1 >= len(tokens) || is(i+1, "DATABASE") || is(i+1, "ALL") || is(i+2, ".") {
			break
		}
		r, at := []rune(definition), tokens[i+1].Offset
		return string(r[:at]) + quote(schema) + "." + string(r[at:])
	}
	return definition
}

// trigger reads what the trigger was has, where there is one, for the one of the definition's name that takes its place.
func (d *DB) trigger(ctx context.Context, schema, table, was, name string) (module, error) {
	return again(func() (module, error) { return d.readTrigger(ctx, schema, table, was, name) })
}

func (d *DB) readTrigger(ctx context.Context, schema, table, was, name string) (module, error) {
	if d.plan != nil || name == "" {
		return module{}, nil
	}
	m, err := d.module(ctx, schema, was)
	if err != nil {
		return module{}, err
	}
	rel := quote(schema, name)
	err = d.each(ctx, firedSQL, []any{quote(schema, was)}, func(rows *sql.Rows) error {
		var event string
		var first bool
		if err := rows.Scan(&event, &first); err != nil {
			return err
		}
		place := "Last"
		if first {
			place = "First"
		}
		// The trigger may no longer answer the event.
		m.again = append(m.again, "IF EXISTS (SELECT 1 FROM sys.trigger_events WHERE object_id = OBJECT_ID("+nLiteral(rel)+") AND type_desc = N'"+event+"')"+
			" AND OBJECTPROPERTY(OBJECT_ID("+nLiteral(rel)+"), 'ExecIsInsteadOfTrigger') = 0\n  EXEC sys.sp_settriggerorder @triggername = "+nLiteral(rel)+
			", @order = '"+place+"', @stmttype = '"+event+"'")
		return nil
	})
	if err != nil {
		return module{}, fmt.Errorf("failed to read the order of the table's triggers: %w", err)
	}
	kept, err := d.properties(ctx, schema, table, "TRIGGER", was, name)
	m.again = append(m.again, kept...)
	return m, err
}

const describedSQL = `
SELECT p.name, COALESCE(CONVERT(NVARCHAR(128), SQL_VARIANT_PROPERTY(p.value, 'BaseType')), ''), COALESCE(%s, '')
FROM sys.extended_properties p
WHERE p.class = %s
ORDER BY p.name`

// properties are the statements that give a table's or a view's index, trigger, or constraint the extended properties it
// has, was by name, again under the name it has now. SQL Server Management Studio shows one as its description.
func (d *DB) properties(ctx context.Context, schema, table, kind, was, name string) ([]string, error) {
	return again(func() ([]string, error) { return d.readProperties(ctx, schema, table, kind, was, name) })
}

func (d *DB) readProperties(ctx context.Context, schema, table, kind, was, name string) ([]string, error) {
	if d.plan != nil {
		return nil, nil
	}
	where, args := "1 AND p.minor_id = 0 AND p.major_id = OBJECT_ID(@p1)", []any{quote(schema, was)}
	if kind == "INDEX" {
		where = "7 AND p.major_id = OBJECT_ID(@p1) AND p.minor_id = INDEXPROPERTY(p.major_id, @p2, 'IndexID')"
		args = []any{quote(schema, table), was}
	}
	var out []string
	err := d.each(ctx, fmt.Sprintf(describedSQL, fmt.Sprintf(variantText, "p.value"), where), args, func(rows *sql.Rows) error {
		var property, of, value string
		if err := rows.Scan(&property, &of, &value); err != nil {
			return err
		}
		typed := nLiteral(value)
		switch of {
		case "", "nvarchar", "nchar":
		case "varchar", "char":
			typed = "CONVERT(VARCHAR(7500), " + typed + ")"
		case "binary", "varbinary":
			typed = "CONVERT(VARBINARY(7500), " + typed + ", 1)"
		default:
			typed = "CONVERT(" + of + ", " + typed + ")"
		}
		if of == "" {
			typed = "NULL"
		}
		out = append(out, "DECLARE @value SQL_VARIANT = "+typed+";\nDECLARE @of SYSNAME = CASE WHEN OBJECTPROPERTY(OBJECT_ID("+nLiteral(quote(schema, table))+"), 'IsView') = 1 THEN 'VIEW' ELSE 'TABLE' END;\n"+
			"EXEC sys.sp_addextendedproperty @name = "+nLiteral(property)+", @value = @value, @level0type = N'SCHEMA', @level0name = "+nLiteral(schema)+
			", @level1type = @of, @level1name = "+nLiteral(table)+", @level2type = N'"+kind+"', @level2name = "+nLiteral(name))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the extended properties of %s: %w", was, err)
	}
	return out, nil
}

// described gives each index and constraint that a table's statements make the extended properties of the one that has its
// name now, which another statement of the table's drops, or of the request's.
func (d *DB) described(ctx context.Context, schema, table string, changes []*dbselectv1.TableChange, stmts []engine.Statement) ([]engine.Statement, error) {
	renamed := map[string]bool{"": true}
	for _, c := range changes {
		renamed[cmp.Or(c.GetRenameIndex().GetName(), c.GetRenameConstraint().GetName())] = true
	}
	last := map[int]int{}
	for i, st := range stmts {
		last[st.Change] = i
	}
	var out []engine.Statement
	for i, st := range stmts {
		out = append(out, st)
		if i < last[st.Change] {
			continue
		}
		c := changes[st.Change]
		kind, name := "CONSTRAINT", c.GetAddConstraint().GetName()
		if c.HasAddIndex() {
			kind, name = "INDEX", engine.AddedIndexName(table, c.GetAddIndex())
		}
		if renamed[name] {
			continue
		}
		again, err := d.properties(ctx, schema, table, kind, name, name)
		if err != nil {
			return nil, err
		}
		for _, sql := range again {
			made := engine.DDL(sql)
			made.Change = st.Change
			out = append(out, made)
		}
	}
	return out, nil
}

// keepTriggers has a trigger that takes the place of one of its name made as that was.
func (d *DB) keepTriggers(ctx context.Context, a *engine.Alterer, schema, name string) {
	a.TriggerName = triggerName
	here := func(definition string) string {
		if d.info.DefaultSchema == schema {
			return definition
		}
		return onTable(definition, schema)
	}
	a.AddTrigger = func(definition string) ([]string, error) {
		definition = here(definition)
		made := triggerName(definition)
		m, err := d.trigger(ctx, schema, name, made, made)
		return m.made(definition), err
	}
	a.ReplaceTrigger = func(trigger, definition string) ([]string, error) {
		definition = here(definition)
		made := triggerName(definition)
		m, err := d.trigger(ctx, schema, name, trigger, made)
		stmts := append([]string{a.DropTrigger(trigger)}, m.made(definition)...)
		if made != "" && made != trigger {
			// CREATE OR ALTER would change another trigger of the name.
			stmts = slices.Insert(stmts, 1, "IF OBJECT_ID("+nLiteral(quote(schema, made))+") IS NOT NULL\n  THROW 50000, "+
				nLiteral("There is already a trigger or another object named "+made+", so nothing was changed.")+", 1")
		}
		return stmts, err
	}
}
