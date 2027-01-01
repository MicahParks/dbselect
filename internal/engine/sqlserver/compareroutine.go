package sqlserver

import (
	"context"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.RoutinePlanner = (*DB)(nil)

var comparedRoutines = &engine.RoutineComparison{Syntax: sqlsplit.TSQL, Fixed: fixed, Resolves: resolved}

const (
	oneValue = "one value"
	// ofQuery is an inline function, whose body is one query, and ofRows one that fills a table it declares.
	ofQuery = "the rows of one query"
	ofRows  = "a table it fills"
)

// returned is what a function gives back, by its source: SQL Server alters a function to no other.
func returned(source string) string {
	tokens := sqlsplit.Tokens(source, sqlsplit.TSQL)
	for i, t := range tokens {
		if t.Depth > 0 || !strings.EqualFold(t.Text, "RETURNS") || i+1 == len(tokens) {
			continue
		}
		switch next := tokens[i+1]; {
		case strings.EqualFold(next.Text, "TABLE"):
			return ofQuery
		case strings.HasPrefix(next.Text, "@"):
			return ofRows
		}
		return oneValue
	}
	return oneValue
}

func fixed(source, target *dbselectv1.RoutineDetails) string {
	if source.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION {
		return ""
	}
	if is, was := returned(source.GetSource()), returned(target.GetSource()); is != was {
		return "SQL Server cannot alter a function that returns " + was + " to return " + is + ", so it is dropped and made by hand"
	}
	return ""
}

// resolved is all of the source of a function that is bound to what it names: an inline one, and one WITH
// SCHEMABINDING. Any other names what it likes until it runs.
func resolved(source string) string {
	if sqlsplit.HasWord(source, sqlsplit.TSQL, "SCHEMABINDING") || returned(source) == ofQuery {
		return source
	}
	return ""
}

// newSource is the source of a change, which must make a routine of its name and kind.
func newSource(schema string, c *dbselectv1.RoutineChange) (engine.RoutineSource, error) {
	p, err := engine.ParseRoutine(c.GetSource(), sqlsplit.TSQL)
	if err != nil {
		return p, err
	}
	named := dbselectv1.RoutineDetails_builder{Schema: new(schema), Name: new(c.GetName()), Kind: c.GetKind().Enum()}.Build()
	return p, p.SameRoutine(named, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, func(n sqlsplit.Name, want string) bool { return strings.EqualFold(n.Text, want) })
}

func (*DB) PlanNewRoutine(schema string, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	p, err := newSource(schema, c)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL(p.Creating(quote(schema)))}, nil
}

// PlanChangedRoutine is ALTER, under the settings the routine was made with, which are put back after it: the statements
// that follow run on the same connection.
func (d *DB) PlanChangedRoutine(ctx context.Context, was *dbselectv1.RoutineDetails, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	if d.plan != nil {
		p, err := newSource(was.GetSchema(), c)
		if err != nil {
			return nil, err
		}
		return []engine.Statement{engine.DDL(p.Altering(quote(was.GetSchema())))}, nil
	}
	plan, err := d.PlanRoutine(ctx, was, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, c.GetSource())
	if err != nil {
		return nil, err
	}
	stmts := append(append([]engine.Statement{}, plan.Setup...), plan.Statements...)
	for _, st := range plan.Setup {
		stmts = append(stmts, engine.DDL(strings.TrimSuffix(st.SQL, "OFF")+"ON"))
	}
	return stmts, nil
}

func (*DB) PlanDropRoutine(was *dbselectv1.RoutineDetails) ([]engine.Statement, error) {
	kind := "FUNCTION"
	if was.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE {
		kind = "PROCEDURE"
	}
	return []engine.Statement{engine.DDL("DROP " + kind + " " + quote(was.GetSchema(), was.GetName()))}, nil
}
