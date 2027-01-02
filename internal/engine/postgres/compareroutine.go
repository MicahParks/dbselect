package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var _ engine.RoutinePlanner = (*PostgreSQL)(nil)

// comparedRoutines leaves bodies unread as they are made: two that call each other have no order.
var comparedRoutines = &engine.RoutineComparison{
	Before:   "SET LOCAL check_function_bodies = off",
	Remade:   remade,
	Resolves: resolved,
	Moved:    moved,
}

// resolved is a source without its strings, a body among them: the types it takes and returns, its defaults, and a
// BEGIN ATOMIC body.
func resolved(source string) string {
	var words []string
	for _, t := range sqlsplit.Tokens(source, sqlsplit.PostgreSQL) {
		if t.Kind != sqlsplit.Literal {
			words = append(words, t.Text)
		}
	}
	return strings.Join(words, " ")
}

// searchPath is the clause pg_get_functiondef writes for a routine's own search path, each schema a string.
var searchPath = regexp.MustCompile(`(?m)^ SET search_path TO .*$`)

func moved(source, from, to string) string {
	head, body, found := strings.Cut(source, "\nAS ")
	head = searchPath.ReplaceAllStringFunc(head, func(clause string) string {
		return strings.ReplaceAll(clause, engine.Literal(from), engine.Literal(to))
	})
	if !found {
		return head
	}
	return head + "\nAS " + body
}

// remade reports what CREATE OR REPLACE refuses: another result, another name for an argument, or a default taken away.
// The arguments a routine takes are of the same types on both sides, which is how they are matched.
func remade(source, target *dbselectv1.RoutineDetails, sameType func(source, target string) bool) bool {
	divided := func(r *dbselectv1.RoutineDetails) (in, out []*dbselectv1.RoutineArgument) {
		for _, a := range r.GetArguments() {
			if a.GetMode() != dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT {
				in = append(in, a)
			}
			if a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_OUT || a.GetMode() == dbselectv1.ArgumentMode_ARGUMENT_MODE_INOUT {
				out = append(out, a)
			}
		}
		return in, out
	}
	in, out := divided(source)
	inWas, outWas := divided(target)
	if !sameType(source.GetReturnType(), target.GetReturnType()) || len(in) != len(inWas) || len(out) != len(outWas) {
		return true
	}
	for i, was := range inWas {
		if was.GetName() != "" && was.GetName() != in[i].GetName() || was.GetHasDefault() && !in[i].GetHasDefault() {
			return true
		}
	}
	for i, was := range outWas {
		if !sameType(out[i].GetDataType(), was.GetDataType()) || len(out) > 1 && was.GetName() != out[i].GetName() {
			return true
		}
	}
	return false
}

func kindWord(kind dbselectv1.RoutineKind) string {
	if kind == dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE {
		return "PROCEDURE"
	}
	return "FUNCTION"
}

// newSource is the source of a change, which must make a routine of its name and kind.
func newSource(schema string, c *dbselectv1.RoutineChange) (engine.RoutineSource, error) {
	p, err := engine.ParseRoutine(c.GetSource(), sqlsplit.PostgreSQL)
	if err != nil {
		return p, err
	}
	named := dbselectv1.RoutineDetails_builder{Schema: new(schema), Name: new(c.GetName()), Kind: c.GetKind().Enum()}.Build()
	return p, p.SameRoutine(named, dbselectv1.RoutinePart_ROUTINE_PART_SOURCE, sameName)
}

func sameName(n sqlsplit.Name, want string) bool {
	return n.Text == want || !n.Quoted && strings.ToLower(n.Text) == want
}

func alone(sql string) engine.Statement {
	st := engine.DDL(trimmed(sql))
	st.Alone = true
	return st
}

func (*PostgreSQL) PlanNewRoutine(schema string, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	p, err := newSource(schema, c)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{alone(p.Creating(ident(schema)))}, nil
}

// PlanChangedRoutine is CREATE OR REPLACE, which keeps all else of the routine, or for one it refuses a drop, the new
// source, and the owner, the grants, and the comment put back.
func (d *PostgreSQL) PlanChangedRoutine(ctx context.Context, was *dbselectv1.RoutineDetails, c *dbselectv1.RoutineChange) ([]engine.Statement, error) {
	schema := was.GetSchema()
	p, err := newSource(schema, c)
	if err != nil {
		return nil, err
	}
	if !c.GetRemake() {
		return []engine.Statement{alone(p.Replacing(ident(schema)))}, nil
	}
	if err := d.heldArguments(was); err != nil {
		return nil, err
	}
	target := p.Kind + " " + signature(schema, was)
	stmts := []engine.Statement{engine.DDL("DROP " + target), alone(p.Creating(ident(schema)))}
	if d.plan != nil {
		if was.GetComment() != "" {
			stmts = append(stmts, engine.DDL("COMMENT ON "+target+" IS "+literal(was.GetComment())))
		}
		return stmts, nil
	}
	var old kept
	var fresh []grant
	err = d.trial(ctx, func(tx pgx.Tx) (err error) {
		if old, err = keptOf(ctx, tx, schema, was.GetId()); err != nil {
			return err
		}
		fresh, err = freshGrants(ctx, tx, schema)
		return err
	})
	if err != nil {
		return nil, err
	}
	if old.ungranted {
		old.grants = []grant{{}}
	}
	return append(stmts, putBack(target, old, fresh, was.GetComment())...), nil
}

// putBack are the statements that give a routine made again, with the grants a new one has, what the old one had.
func putBack(target string, was kept, now []grant, comment string) []engine.Statement {
	var back []engine.Statement
	for _, g := range now {
		if !slices.Contains(was.grants, g) {
			back = append(back, engine.DDL("REVOKE ALL ON "+target+" FROM "+g.role()))
		}
	}
	for _, g := range was.grants {
		if slices.Contains(now, g) {
			continue
		}
		option := ""
		if g.Option {
			option = " WITH GRANT OPTION"
		}
		back = append(back, engine.DDL("GRANT EXECUTE ON "+target+" TO "+g.role()+option))
	}
	if comment != "" {
		back = append(back, engine.DDL("COMMENT ON "+target+" IS "+literal(comment)))
	}
	if !was.owned {
		back = append(back, engine.DDL("ALTER "+target+" OWNER TO "+ident(was.owner)))
	}
	return back
}

// freshGrantsSQL is whom PostgreSQL lets run a routine the login makes: everyone, or as ALTER DEFAULT PRIVILEGES says,
// and those it adds for the schema.
const freshGrantsSQL = `
WITH login AS (SELECT oid FROM pg_catalog.pg_roles WHERE rolname = current_user),
fresh AS (
  SELECT COALESCE((SELECT d.defaclacl FROM pg_catalog.pg_default_acl d WHERE d.defaclrole = login.oid AND d.defaclnamespace = 0 AND d.defaclobjtype = 'f'),
                  pg_catalog.acldefault('f', login.oid)) AS acl
  FROM login
  UNION ALL
  SELECT d.defaclacl FROM login, pg_catalog.pg_default_acl d JOIN pg_catalog.pg_namespace n ON n.oid = d.defaclnamespace
  WHERE n.nspname = $1 AND d.defaclrole = login.oid AND d.defaclobjtype = 'f'
), granted AS (
  SELECT DISTINCT a.grantee, a.is_grantable FROM login, fresh, pg_catalog.aclexplode(fresh.acl) a
  WHERE a.privilege_type = 'EXECUTE' AND a.grantee <> login.oid
)
SELECT COALESCE(pg_catalog.json_agg(pg_catalog.json_build_object(
         'grantee', CASE WHEN g.grantee = 0 THEN '' ELSE pg_catalog.pg_get_userbyid(g.grantee) END, 'option', g.is_grantable) ORDER BY g.grantee), '[]')::text
FROM granted g`

func freshGrants(ctx context.Context, tx pgx.Tx, schema string) ([]grant, error) {
	var text string
	if err := tx.QueryRow(ctx, freshGrantsSQL, schema).Scan(&text); err != nil {
		return nil, fmt.Errorf("failed to read the grants a new routine has: %w", err)
	}
	var out []grant
	return out, json.Unmarshal([]byte(text), &out)
}

// heldArguments is an error for a routine of a snapshot with an argument whose type is more than one: DROP takes a list of
// routines, and would take another with it.
func (d *PostgreSQL) heldArguments(was *dbselectv1.RoutineDetails) error {
	if d.plan == nil {
		return nil
	}
	for _, a := range was.GetArguments() {
		if err := engine.HeldType(a.GetDataType(), sqlsplit.PostgreSQL); err != nil {
			return fmt.Errorf("the type %q of an argument of %s is %w", a.GetDataType(), was.GetName(), err)
		}
	}
	return nil
}

func (d *PostgreSQL) PlanDropRoutine(was *dbselectv1.RoutineDetails) ([]engine.Statement, error) {
	if err := d.heldArguments(was); err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("DROP " + kindWord(was.GetKind()) + " " + signature(was.GetSchema(), was))}, nil
}
