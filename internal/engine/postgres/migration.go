package postgres

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.OfflineDriver = Driver{}
	_ engine.Migrator      = (*offline)(nil)
)

// offline is a PostgreSQL database with no server: it plans, and does nothing else.
type offline struct{ *PostgreSQL }

func (offline) Close() {}

func (Driver) Offline(_ context.Context, e dbselectv1.Engine, version string, plan *engine.Blueprint) (engine.Migrator, error) {
	if e != dbselectv1.Engine_ENGINE_POSTGRESQL {
		return nil, fmt.Errorf("%w a migration's files", engine.ErrUnsupported)
	}
	return &offline{&PostgreSQL{&DB{plan: plan, info: engine.Info{Engine: e, ServerVersion: version}}}}, nil
}

func (d *DB) Blueprint() *engine.Blueprint { return d.plan }

var _ engine.SequenceOwner = (*PostgreSQL)(nil)

func (*PostgreSQL) OwnSequence(schema, sequence, table, column string) string {
	return "ALTER SEQUENCE " + ident(schema, sequence) + " OWNED BY " + ident(schema, table, column)
}

func (d *PostgreSQL) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		// The file is UTF-8 and its strings are standard, whatever the client or the role has set.
		Before: []string{"BEGIN;", "SET LOCAL client_encoding = 'UTF8';", "SET LOCAL standard_conforming_strings = on;"},
		Opens:  inUTC,
		After:  []string{"COMMIT;"},
		Runs: []string{
			"It runs in one transaction: where the database refuses a statement, nothing of it stays.",
			"Run psql with -v ON_ERROR_STOP=1, since it goes on after an error and says nothing of one as it ends, and with -X, which leaves your psqlrc's settings out.",
		},
		Statement: unbound,
		ViewsHold: true,
		Last:      true,
		Owns:      d.OwnSequence,
		NotKept:   notKept,
		Refuses: func(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
			return engine.Held(plan, changes, engine.Holding{Generated: true, Routines: true})
		},
		NotCompared: []string{
			"whether a table is unlogged", "a column's storage and compression", "the storage options of a key's index",
			"whether a trigger fires on a replica", "the comment of a trigger, a key, a check, or an index",
		},
	}
}

// inUTC sets the time zone for a file that converts a column's values between types with one and without, which
// PostgreSQL otherwise reads in the zone of who runs it.
func inUTC(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) (lines, why []string) {
	var columns []string
	for _, c := range changes {
		table := c.GetAlterTable().GetName()
		for _, change := range c.GetAlterTable().GetChanges() {
			alter := change.GetAlterColumn()
			if !alter.HasDataType() {
				continue
			}
			if was, _ := plan.Column(table, alter.GetName()); zoned(was.GetDataType()) != zoned(alter.GetDataType()) {
				columns = append(columns, alter.GetName()+" of "+table)
			}
		}
	}
	if columns == nil {
		return nil, nil
	}
	return []string{"SET LOCAL TimeZone = 'UTC';"}, []string{
		"It reads and writes a time without a zone as UTC, whatever zone you are in, in the values of " + strings.Join(columns, ", ") + ": where they are of another, name that one in SET LOCAL TimeZone.",
	}
}

// zoned reports a type whose values are moments, and are converted to or from any other by the session's time zone.
func zoned(dataType string) bool {
	name := strings.TrimRight(bare(dataType), "[] ")
	return name == "timestamptz" || name == "timetz" || strings.HasSuffix(name, " with time zone")
}

// unbound is a statement with a space after each colon of its code that a name or a string follows, such as an array's
// slice: psql takes the two for a variable of its own.
func unbound(sql string) string {
	r := []rune(sql)
	tokens := sqlsplit.Tokens(sql, sqlsplit.PostgreSQL)
	for i := len(tokens) - 1; i > 0; i-- {
		t, colon := tokens[i], tokens[i-1]
		cast := i > 1 && tokens[i-2].Text == ":" && tokens[i-2].End == colon.Offset
		named := t.Kind != sqlsplit.Mark && !unicode.IsDigit(r[t.Offset])
		if named && colon.Text == ":" && colon.End == t.Offset && !cast {
			r = slices.Insert(r, t.Offset, ' ')
		}
	}
	return engine.Terminated(string(r))
}

func notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	for _, c := range changes {
		if r := c.GetReplaceRoutine(); r.GetRemake() {
			out = append(out, "The routine "+r.GetId()+" cannot be replaced where it is, so it is dropped and made again: who may run it, and who owns it, are set back to a new routine's.")
		}
		table := c.GetAlterTable()
		dropped := map[string]bool{}
		for _, change := range table.GetChanges() {
			dropped[cmp.Or(change.GetDropConstraint().GetName(), change.GetDropIndex())] = true
			switch {
			case change.HasReplaceTrigger():
				out = append(out, "The trigger "+change.GetReplaceTrigger().GetName()+" of "+table.GetName()+" is dropped and made again: its comment is lost, and so is ENABLE ALWAYS or ENABLE REPLICA, if it has them.")
			case change.HasAddIndex() && dropped[change.GetAddIndex().GetName()], change.HasAddConstraint() && dropped[change.GetAddConstraint().GetName()]:
				if name := cmp.Or(change.GetAddIndex().GetName(), change.GetAddConstraint().GetName()); name != "" {
					out = append(out, name+" of "+table.GetName()+" is dropped and made again: its comment and its tablespace are lost, and so is that CLUSTER or the table's replica identity goes by it, if it has them.")
				}
			}
			alter := change.GetAlterColumn()
			if was, _ := plan.Column(table.GetName(), alter.GetName()); alter.HasDataType() && familyOf(was.GetDataType()) == "text" {
				out = append(out, "The column "+alter.GetName()+" of "+table.GetName()+" takes its new type's storage and compression, if it had others.")
			}
		}
	}
	return out
}

// plannedKind is relationOf where no server is read.
func (d *DB) plannedKind(schema, name string) (string, string, error) {
	r := d.plan.Relation(name)
	for kind, is := range relkinds {
		if r != nil && is == r.GetKind() {
			return kind, r.GetOptions(), nil
		}
	}
	return "", "", fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
}

// withOptions is a relation's options as a statement has them.
func withOptions(options string) (string, error) {
	if options == "" {
		return "", nil
	}
	if err := engine.Closed(options, sqlsplit.PostgreSQL); err != nil {
		return "", fmt.Errorf("its options are not a list of them: %w", err)
	}
	return " WITH (" + options + ")", nil
}

// familyOf is the types among which PostgreSQL converts a column's values unasked, empty for a type alone.
func familyOf(dataType string) string {
	name := strings.ToLower(strings.TrimSpace(dataType))
	if strings.HasSuffix(name, "]") {
		return ""
	}
	name, _, _ = strings.Cut(name, "(")
	words := strings.Fields(name)
	if len(words) == 0 {
		return ""
	}
	switch words[0] {
	case "text", "varchar", "character", "char", "bpchar", "name":
		return "text"
	case "smallint", "integer", "bigint", "numeric", "decimal", "real", "double", "money":
		return "number"
	case "date", "timestamp", "timestamptz":
		return "date"
	}
	return ""
}

// plannedType is a column's new type with how its values are converted, where PostgreSQL does not do it unasked: any
// type is written as text unasked.
func (d *DB) plannedType(table, column, dataType string) string {
	was, _ := d.plan.Column(table, column)
	says := func(word string) bool {
		_, _, said := sqlsplit.CutWord(dataType, sqlsplit.PostgreSQL, word)
		return said
	}
	if engine.NamesCollation(was.GetCollation()) && familyOf(dataType) == "text" && !says("COLLATE") && !says("USING") {
		// TYPE sets the collation back to the type's own where it does not say one.
		return dataType + " " + was.GetCollation()
	}
	from, to := familyOf(was.GetDataType()), familyOf(dataType)
	if _, _, cast := sqlsplit.CutWord(dataType, sqlsplit.PostgreSQL, "USING"); cast || to == "text" || from != "" && from == to || bare(was.GetDataType()) == bare(dataType) {
		return dataType
	}
	value := ident(column)
	switch {
	case from == "text":
	case bare(was.GetDataType()) == "boolean" && to == "number", from == "number" && bare(dataType) == "boolean":
		value += "::integer"
	default:
		value += "::pg_catalog.text"
	}
	return dataType + " USING " + value + "::" + dataType
}

// bare is a type without what is in its parentheses.
func bare(dataType string) string {
	name, rest, found := strings.Cut(strings.ToLower(dataType), "(")
	if !found {
		return name
	}
	_, rest, _ = strings.Cut(rest, ")")
	return strings.Join(slices.Concat(strings.Fields(name), strings.Fields(rest)), " ")
}
