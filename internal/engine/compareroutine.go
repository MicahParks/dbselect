package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// RoutineComparison is what a compare of routines must know of an engine beyond its RoutineReader.
type RoutineComparison struct {
	Syntax sqlsplit.Syntax
	// Before runs once, before the first routine is made.
	Before string
	// Remade reports a source that cannot replace the target's where it is, so it is dropped and made again. The
	// types of both are read without their own schema's name. Nil is an engine that replaces every one.
	Remade func(source, target *dbselectv1.RoutineDetails, sameType func(source, target string) bool) bool
	// Fixed is why the source's cannot take the target's place at all, empty where it can. Nil is always empty.
	Fixed func(source, target *dbselectv1.RoutineDetails) string
	// Resolves is the part of a source whose names must be there when the routine is made. Nil is none of it.
	Resolves func(source string) string
	// Moved is source with the schema from named to, where it is named and nothing is qualified by it. Nil is none.
	Moved func(source, from, to string) string
	// Compiles is a statement that compiles a routine again, for an engine that keeps one made before what it names.
	Compiles func(schema string, c *dbselectv1.RoutineChange) string
}

// RoutinePlanner is an engine whose compare makes, changes, and drops routines.
type RoutinePlanner interface {
	RoutineAlterer
	// PlanNewRoutine renders a routine the schema does not have, qualified by it.
	PlanNewRoutine(schema string, c *dbselectv1.RoutineChange) ([]Statement, error)
	// PlanChangedRoutine renders a change of was, a routine as Routines reads it now, which keeps its owner and its
	// grants. Statements that must not run without what puts the routine back have a Save.
	PlanChangedRoutine(ctx context.Context, was *dbselectv1.RoutineDetails, c *dbselectv1.RoutineChange) ([]Statement, error)
	PlanDropRoutine(was *dbselectv1.RoutineDetails) ([]Statement, error)
}

// NoPackageBody is RoutineDetails.body_unreadable for a package that has none, against one whose body is not shown.
const NoPackageBody = "the package has no body"

const (
	byHandRoutineKind   = "a function on one side and a procedure or a package on the other is changed by hand"
	byHandRoutineSource = "its source cannot be read, so it is made by hand"
	byHandPackageBody   = "its body cannot be read, so it is made by hand"
)

// ReadCompared is a schema as ReadWhole reads it, with its routines where the engine compares them.
func ReadCompared(ctx context.Context, db DB, schema string) (*dbselectv1.Schema, *SchemaSnapshot, error) {
	reader, ok := db.(RoutinePlanner)
	if !ok {
		return ReadWhole(ctx, db, schema)
	}
	var listed *dbselectv1.Schema
	var snapshot *SchemaSnapshot
	var routines []*dbselectv1.RoutineDetails
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() (err error) {
		listed, snapshot, err = ReadWhole(gctx, db, schema)
		return err
	})
	g.Go(func() (err error) {
		routines, err = reader.Routines(gctx, schema)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, nil, err
	}
	snapshot.Routines = routines
	return listed, snapshot, nil
}

// leftOut is why a compare passes over a routine on whichever side it is, empty where it does not.
func leftOut(r *dbselectv1.RoutineDetails) string {
	switch {
	case r.GetExtension() != "":
		return "the extension " + r.GetExtension() + " made it"
	case r.GetKind() == dbselectv1.RoutineKind_ROUTINE_KIND_AGGREGATE:
		return cmp.Or(r.GetUnreadable(), "it is an aggregate")
	}
	return ""
}

// hiddenBody is why a package's body is not known, empty where it is, or where the package is known to have none.
func hiddenBody(r *dbselectv1.RoutineDetails) string {
	if r.GetKind() != dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE || r.GetBody() != "" || r.GetBodyUnreadable() == NoPackageBody {
		return ""
	}
	return r.GetBodyUnreadable()
}

func routineKind(r *dbselectv1.RoutineDetails) dbselectv1.SchemaObjectKind {
	switch r.GetKind() {
	case dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE:
		return dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_PROCEDURE
	case dbselectv1.RoutineKind_ROUTINE_KIND_PACKAGE:
		return dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_PACKAGE
	}
	return dbselectv1.SchemaObjectKind_SCHEMA_OBJECT_KIND_FUNCTION
}

// routineName is a routine as a difference names it: by its arguments too where its id has them.
func routineName(id, name string) string {
	if strings.HasPrefix(id, name+"(") {
		return id
	}
	return name
}

// routineText is all of a routine's source as a difference shows it.
func routineText(r *dbselectv1.RoutineDetails) string {
	parts := []string{strings.TrimRight(r.GetSource(), " \t\r\n")}
	if r.GetBody() != "" {
		parts = append(parts, strings.TrimRight(r.GetBody(), " \t\r\n"))
	}
	return strings.Join(parts, "\n\n")
}

// routinePairs are both sides' routines by the id they share, each read without its own schema's name, but for those
// a compare passes over.
func (k *comparer) routinePairs(source, target []*dbselectv1.RoutineDetails) (src, tgt map[string]*dbselectv1.RoutineDetails, uncompared []*dbselectv1.UncomparedRoutine) {
	src, tgt = map[string]*dbselectv1.RoutineDetails{}, map[string]*dbselectv1.RoutineDetails{}
	out := map[string]string{}
	for _, side := range []struct {
		routines []*dbselectv1.RoutineDetails
		byID     map[string]*dbselectv1.RoutineDetails
		source   bool
	}{{source, src, true}, {target, tgt, false}} {
		for _, r := range side.routines {
			id := k.read(r.GetId(), side.source)
			side.byID[id] = r
			if why := leftOut(r); why != "" {
				out[id] = why
			}
		}
	}
	pass := func(id, why string) {
		name := ""
		for _, r := range []*dbselectv1.RoutineDetails{src[id], tgt[id]} {
			if r != nil {
				name = routineName(id, r.GetName())
			}
		}
		uncompared = append(uncompared, dbselectv1.UncomparedRoutine_builder{Name: new(name), Reason: new(why)}.Build())
	}
	for _, id := range names(src, tgt) {
		s, t := src[id], tgt[id]
		if why := out[id]; why != "" {
			pass(id, why)
			delete(src, id)
			delete(tgt, id)
			continue
		}
		if s == nil || t == nil || s.GetKind() != t.GetKind() {
			continue
		}
		switch {
		case s.GetSource() == "":
			pass(id, "in the source, "+cmp.Or(s.GetUnreadable(), "its source was not read"))
		case t.GetSource() == "":
			pass(id, "in the target, "+cmp.Or(t.GetUnreadable(), "its source was not read"))
		case hiddenBody(s) != "" && t.GetBody() != "":
			pass(id, "its body, in the source: "+hiddenBody(s))
		case hiddenBody(t) != "" && s.GetBody() != "":
			pass(id, "its body, in the target: "+hiddenBody(t))
		}
	}
	return src, tgt, uncompared
}

// UncomparedRoutines are the routines of either side that Compare passes over: an aggregate, one an extension made,
// and one both sides have whose source is not shown on one of them.
func UncomparedRoutines(source, target *SchemaSnapshot) []*dbselectv1.UncomparedRoutine {
	k := &comparer{fromQualified: qualifier(source.Schema), toQualified: qualifier(target.Schema)}
	_, _, out := k.routinePairs(source.Routines, target.Routines)
	return out
}

// sourceText is a routine's source as it compares: without its own name, which is matched already, or its own schema's.
// Its lines stay as they are but for what ends them: white space counts in a string, and in some languages before a
// statement.
func (k *comparer) sourceText(text string, source bool) string {
	re, schema := k.toQualified, k.to
	if source {
		re, schema = k.fromQualified, k.from
	}
	if k.c.Routines.Moved != nil {
		text = k.c.Routines.Moved(text, schema, "")
	}
	text = re.ReplaceAllString(text, "${1}")
	if p, err := ParseRoutine(text, k.c.Routines.Syntax); err == nil {
		text = p.unnamed()
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t\r")
	}
	return strings.Trim(strings.Join(lines, "\n"), "; \n")
}

// unnamed is the statement without its name, and with one way to write what comes before it.
func (p RoutineSource) unnamed() string {
	kind := p.Kind
	if slices.ContainsFunc(strings.Fields(p.head), func(w string) bool { return strings.EqualFold(w, "AGGREGATE") }) {
		kind = "AGGREGATE " + kind
	}
	return strings.TrimSpace(p.comments) + "\n" + kind + " " + strings.TrimSpace(p.rest)
}

// writeSource is the source's text as the target runs it.
func (k *comparer) writeSource(text string) string {
	if k.from != k.to && k.c.Routines.Moved != nil {
		text = k.c.Routines.Moved(text, k.from, k.to)
	}
	return k.write(text)
}

// routines are the schemas' routines, matched by id: a package's specification and its body are one difference.
func (k *comparer) routines(source, target []*dbselectv1.RoutineDetails) {
	if k.c.Routines == nil {
		return
	}
	src, tgt, _ := k.routinePairs(source, target)
	for _, id := range names(src, tgt) {
		s, t := src[id], tgt[id]
		one := s
		if s == nil {
			one = t
		}
		d := difference{kind: routineKind(one), object: routineName(id, one.GetName()), id: "routine:" + id, phase: phaseRoutines}
		switch {
		case t == nil:
			d.action, d.source = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_ADD, routineText(s)
			switch {
			case s.GetSource() == "":
				d.reason = cmp.Or(s.GetUnreadable(), byHandRoutineSource)
			case hiddenBody(s) != "":
				d.reason = byHandPackageBody
			default:
				d.change = dbselectv1.SchemaChange_builder{CreateRoutine: dbselectv1.RoutineChange_builder{
					Id: new(k.write(s.GetId())), Name: new(s.GetName()), Kind: s.GetKind().Enum(),
					Source: new(k.writeSource(s.GetSource())), Body: new(k.writeSource(s.GetBody())),
				}.Build()}.Build()
			}
		case s == nil:
			d.action, d.target, d.destructive = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_DROP, routineText(t), true
			d.change = dbselectv1.SchemaChange_builder{DropRoutine: new(t.GetId())}.Build()
		case s.GetKind() != t.GetKind():
			d.action, d.source, d.target = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, routineText(s), routineText(t)
			d.reason = byHandRoutineKind
		default:
			if !k.routine(&d, s, t) {
				continue
			}
		}
		k.add(d)
	}
}

// routine is a routine both schemas have, false where nothing known of it differs.
func (k *comparer) routine(d *difference, s, t *dbselectv1.RoutineDetails) bool {
	if s.GetSource() == "" || t.GetSource() == "" {
		return false
	}
	c := dbselectv1.RoutineChange_builder{Id: new(t.GetId()), Name: new(t.GetName()), Kind: t.GetKind().Enum()}.Build()
	if k.sourceText(s.GetSource(), true) != k.sourceText(t.GetSource(), false) {
		c.SetSource(k.writeSource(s.GetSource()))
	}
	switch {
	case hiddenBody(s) != "" || hiddenBody(t) != "":
	case s.GetBody() == "" && t.GetBody() != "":
		c.SetDropBody(true)
	case s.GetBody() != "" && k.sourceText(s.GetBody(), true) != k.sourceText(t.GetBody(), false):
		c.SetBody(k.writeSource(s.GetBody()))
	}
	if c.GetSource() == "" && c.GetBody() == "" && !c.GetDropBody() {
		return false
	}
	d.action, d.source, d.target = dbselectv1.DifferenceAction_DIFFERENCE_ACTION_CHANGE, routineText(s), routineText(t)
	if k.c.Routines.Fixed != nil {
		if d.reason = k.c.Routines.Fixed(s, t); d.reason != "" {
			return true
		}
	}
	if k.c.Routines.Remade != nil {
		c.SetRemake(k.c.Routines.Remade(s, t, func(a, b string) bool { return k.read(a, true) == k.read(b, false) }))
	}
	d.change = dbselectv1.SchemaChange_builder{ReplaceRoutine: c}.Build()
	return true
}

// routineTexts are the statements of a change, in the order they run.
func routineTexts(c *dbselectv1.RoutineChange) []string {
	return slices.DeleteFunc([]string{c.GetSource(), c.GetBody()}, func(s string) bool { return s == "" })
}

// changedRoutine is the routine a change of a schema makes or replaces, or nil.
func changedRoutine(c *dbselectv1.SchemaChange) *dbselectv1.RoutineChange {
	switch c.WhichChange() {
	case dbselectv1.SchemaChange_CreateRoutine_case:
		return c.GetCreateRoutine()
	case dbselectv1.SchemaChange_ReplaceRoutine_case:
		return c.GetReplaceRoutine()
	}
	return nil
}

// routinePlans plans a request's routines, each target's as it is now.
type routinePlans struct {
	planner RoutinePlanner
	words   *RoutineComparison
	schema  string
	now     []*dbselectv1.RoutineDetails
}

// plansOf reads the target's routines where a change is of one, and is nil where none is.
func plansOf(ctx context.Context, db DB, words *RoutineComparison, schema string, changes []*dbselectv1.SchemaChange) (*routinePlans, error) {
	if !slices.ContainsFunc(changes, func(c *dbselectv1.SchemaChange) bool { return changedRoutine(c) != nil || c.HasDropRoutine() }) {
		return nil, nil
	}
	planner, ok := db.(RoutinePlanner)
	if !ok || words == nil {
		return nil, unsupported("changing a routine")
	}
	now, err := routinesNow(ctx, planner, schema)
	if err != nil {
		return nil, err
	}
	return &routinePlans{planner: planner, words: words, schema: schema, now: now}, nil
}

func (p *routinePlans) was(id string) (*dbselectv1.RoutineDetails, error) {
	i := slices.IndexFunc(p.now, func(r *dbselectv1.RoutineDetails) bool { return r.GetId() == id })
	if i < 0 {
		return nil, fmt.Errorf("%w: %s.%s", ErrRoutineNotFound, p.schema, id)
	}
	return p.now[i], nil
}

func (p *routinePlans) plan(ctx context.Context, c *dbselectv1.SchemaChange) ([]Statement, error) {
	if c.HasDropRoutine() {
		was, err := p.was(c.GetDropRoutine())
		if err != nil {
			return nil, err
		}
		return p.planner.PlanDropRoutine(was)
	}
	change := changedRoutine(c)
	if change.GetId() == "" || change.GetName() == "" {
		return nil, errors.New("a routine to change needs its id and its name")
	}
	var stmts []Statement
	var err error
	if c.HasCreateRoutine() {
		if change.GetSource() == "" {
			return nil, errors.New("a routine to create needs its source")
		}
		stmts, err = p.planner.PlanNewRoutine(p.schema, change)
	} else {
		var was *dbselectv1.RoutineDetails
		if was, err = p.was(change.GetId()); err != nil {
			return nil, err
		}
		if why := was.GetUneditable(); why != "" {
			return nil, fmt.Errorf("%s cannot be changed: %s", change.GetId(), why)
		}
		stmts, err = p.planner.PlanChangedRoutine(ctx, was, change)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", change.GetId(), err)
	}
	return stmts, nil
}

// Uncompiled names each routine the changes made or replaced that does not compile, with its first error, on an engine
// that keeps one.
func Uncompiled(ctx context.Context, db DB, schema string, changes []*dbselectv1.SchemaChange) ([]string, error) {
	comparer, ok := db.(SchemaComparer)
	if !ok || comparer.Comparison().Routines == nil || comparer.Comparison().Routines.Compiles == nil {
		return nil, nil
	}
	made := map[string]bool{}
	for _, c := range changes {
		if change := changedRoutine(c); change != nil {
			made[change.GetId()] = true
		}
	}
	if len(made) == 0 {
		return nil, nil
	}
	routines, err := db.(RoutineReader).Routines(ctx, schema)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, r := range routines {
		i := slices.IndexFunc(r.GetErrors(), func(e *dbselectv1.CompileError) bool { return !e.GetWarning() })
		if made[r.GetId()] && i >= 0 {
			e := r.GetErrors()[i]
			out = append(out, fmt.Sprintf("%s was saved and does not compile: line %d: %s", r.GetName(), e.GetLine(), e.GetMessage()))
		}
	}
	return out, nil
}
