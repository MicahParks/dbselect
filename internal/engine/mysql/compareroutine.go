package mysql

import (
	"context"
	"errors"
	"regexp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.RoutinePlanner = (*MySQL)(nil)
	_ engine.RoutinePlanner = (*MariaDB)(nil)
)

// comparedRoutines names nothing a routine cannot be made without: a body is not resolved until it runs.
var comparedRoutines = &engine.RoutineComparison{Syntax: sqlsplit.MySQL}

// newSource is the source of a change, which must make a routine of its name and kind.
func newSource(schema string, c *dbselectv1.RoutineChange) (engine.RoutineSource, error) {
	p, err := engine.ParseRoutine(c.GetSource(), sqlsplit.MySQL)
	if err != nil {
		return p, err
	}
	named := dbselectv1.RoutineDetails_builder{Schema: new(schema), Name: new(c.GetName()), Kind: c.GetKind().Enum()}.Build()
	return p, p.SameRoutine(named, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, func(n sqlsplit.Name, want string) bool { return strings.EqualFold(n.Text, want) })
}

func (*MySQL) PlanNewRoutine(schema string, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	p, err := newSource(schema, c)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL(p.Creating(quote(schema)))}, nil
}

// routineDefiner is the login SHOW CREATE names, whose rights a routine runs with.
var routineDefiner = regexp.MustCompile("^CREATE (DEFINER=(?:`(?:[^`]|``)*`|[^ @`]+)(?:@(?:`(?:[^`]|``)*`|[^ `]+))?) ")

// PlanChangedRoutine is the save of the routine's own tab, which puts the old one back where the new is refused. The
// source is the compare's, which names no definer, so the routine's own is kept.
func (d *MySQL) PlanChangedRoutine(ctx context.Context, was *dbselectv1.RoutineDetails, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	schema := was.GetSchema()
	p, err := newSource(schema, c)
	if err != nil {
		return nil, err
	}
	if d.plan != nil {
		if d.mariaDB() {
			return []engine.Statement{engine.DDL(p.Replacing(quote(schema)))}, nil
		}
		return []engine.Statement{engine.DDL("DROP " + p.Kind + " " + quote(schema, was.GetName())), engine.DDL(p.Creating(quote(schema)))}, nil
	}
	made, err := d.showCreate(ctx, schema, p.Kind, was.GetName())
	if err != nil {
		return nil, err
	}
	definer := routineDefiner.FindStringSubmatch(made.source)
	if definer == nil {
		return nil, errors.New("the login it runs as could not be read, so it could not be kept")
	}
	plan, err := d.PlanRoutine(ctx, was, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, p.With(definer[1]))
	if err != nil {
		return nil, err
	}
	stmts := append(append([]engine.Statement{}, plan.Setup...), plan.Statements...)
	if len(plan.Setup) > 0 {
		// The save has a connection of its own: these are for whoever runs the statements on one.
		var mode, collation string
		if err := d.db.QueryRowContext(ctx, "SELECT @@SESSION.sql_mode, @@SESSION.collation_connection").Scan(&mode, &collation); err != nil {
			return nil, err
		}
		stmts = append(stmts, engine.DDL("SET SESSION sql_mode = "+engine.Literal(mode)), engine.DDL("SET SESSION collation_connection = "+engine.Literal(collation)))
	}
	for i := range stmts {
		stmts[i].Save = &plan
	}
	return stmts, nil
}

func (*MySQL) PlanDropRoutine(was *dbselectv1.RoutineDetails) ([]engine.Statement, error) {
	kind, _, _ := strings.Cut(was.GetId(), " ")
	return []engine.Statement{engine.DDL("DROP " + kind + " " + quote(was.GetSchema(), was.GetName()))}, nil
}
