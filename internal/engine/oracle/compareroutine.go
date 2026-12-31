package oracle

import (
	"context"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.RoutinePlanner = (*DB)(nil)

// comparedRoutines names nothing a routine cannot be made without: Oracle keeps one that does not compile, and it is
// compiled again once what it names is there.
var comparedRoutines = &engine.RoutineComparison{
	Syntax: sqlsplit.Oracle,
	Compiles: func(schema string, c *dbselectv1.RoutineChange) string {
		return "ALTER " + kindWord(c.GetKind()) + " " + quote(schema, c.GetName()) + " COMPILE"
	},
}

func kindWord(kind dbselectv1.RoutineKind) string {
	switch kind {
	case dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE:
		return "PROCEDURE"
	case dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE:
		return "PACKAGE"
	}
	return "FUNCTION"
}

// PlanNewRoutine makes a package's specification, then its body.
func (*DB) PlanNewRoutine(schema string, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	named := dbselectv1.RoutineDetails_builder{Id: new(c.GetId()), Schema: new(schema), Name: new(c.GetName()), Kind: c.GetKind().Enum()}.Build()
	p, err := newSource(named, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, c.GetSource())
	if err != nil {
		return nil, err
	}
	stmts := []engine.Statement{engine.DDL(unslashed(p.Creating(quote(schema))))}
	if c.GetBody() != "" {
		if p, err = newSource(named, dbselectv1.RoutinePart_ROUTINE_PART_BODY, c.GetBody()); err != nil {
			return nil, err
		}
		stmts = append(stmts, engine.DDL(unslashed(p.Creating(quote(schema)))))
	}
	return stmts, nil
}

func (d *DB) PlanChangedRoutine(ctx context.Context, was *dbselectv1.RoutineDetails, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	var stmts []engine.Statement
	for _, part := range []struct {
		part   dbselectv1.RoutinePart
		source string
	}{{dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, c.GetSource()}, {dbselectv1.RoutinePart_ROUTINE_PART_BODY, c.GetBody()}} {
		if strings.TrimSpace(part.source) == "" {
			continue
		}
		plan, err := d.PlanRoutine(ctx, was, part.part, part.source)
		if err != nil {
			return nil, err
		}
		stmts = append(stmts, plan.Statements...)
	}
	if c.GetDropBody() {
		stmts = append(stmts, engine.DDL("DROP PACKAGE BODY "+quote(was.GetSchema(), was.GetName())))
	}
	return stmts, nil
}

func (*DB) PlanDropRoutine(was *dbselectv1.RoutineDetails) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP " + kindWord(was.GetKind()) + " " + quote(was.GetSchema(), was.GetName()))}, nil
}
