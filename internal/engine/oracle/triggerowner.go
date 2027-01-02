package oracle

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// ownedTrigger is a CREATE TRIGGER that names its schema where it names none: Oracle reads a bare name of a trigger, of
// its table, and of those it follows in the schema of the session that runs it, not in the one it was read from.
func ownedTrigger(definition, owner, tableOwner string) string {
	tokens, runes := sqlsplit.Tokens(definition, sqlsplit.Oracle), []rune(definition)
	word := func(i int, words ...string) bool {
		return i < len(tokens) && slices.ContainsFunc(words, func(w string) bool { return strings.EqualFold(tokens[i].Text, w) })
	}
	var out strings.Builder
	done := 0
	// in gives the name at i a schema, and is where the next token is.
	in := func(i int, schema string) int {
		if i >= len(tokens) {
			return i
		}
		if word(i+1, ".") {
			return i + 3
		}
		out.WriteString(string(runes[done:tokens[i].Offset]) + quote(schema) + ".")
		done = tokens[i].Offset
		return i + 1
	}
	at := slices.IndexFunc(tokens, func(t sqlsplit.Token) bool { return strings.EqualFold(t.Text, "TRIGGER") }) + 1
	if at == 0 {
		return definition
	}
	if word(at, "IF") && word(at+1, "NOT") {
		at += 3
	}
	at = in(at, owner)
	for at < len(tokens) && !word(at, "ON") {
		at++
	}
	switch at++; {
	// An event of the schema's, or of the database's.
	case word(at, "SCHEMA", "DATABASE", "PLUGGABLE") || word(at+1, ".") && word(at+2, "SCHEMA"):
		return definition
	case word(at, "NESTED"):
		for at < len(tokens) && !word(at, "OF") {
			at++
		}
		at++
	}
	at = in(at, tableOwner)
	for ; at < len(tokens) && !word(at, "WHEN", "DECLARE", "BEGIN", "CALL", "COMPOUND"); at++ {
		if word(at, "FOLLOWS", "PRECEDES") {
			for at = in(at+1, owner); word(at, ","); {
				at = in(at+1, owner)
			}
			break
		}
	}
	return out.String() + string(runes[done:])
}

// triggerOf is a trigger's definition as this login runs it to make the trigger in schema.
func (d *DB) triggerOf(schema, definition string) string {
	if d.info.DefaultSchema == schema {
		return definition
	}
	return ownedTrigger(definition, schema, schema)
}

// makesAgain is a trigger whose definition makes it again in schema. It refuses one of another schema's, which Oracle may
// drop with what it is on and not let this login make again.
func (d *DB) makesAgain(schema string, t *dbselectv1.Trigger) (*dbselectv1.Trigger, error) {
	if owner, name, _ := triggerName(t.GetDefinition(), schema); owner != "" && owner != schema {
		return nil, fmt.Errorf("its trigger %s is in another schema, %s, so nothing was changed: drop that trigger in a query tab first, and make it again after", name, owner)
	}
	t = proto.CloneOf(t)
	t.SetDefinition(d.triggerOf(schema, t.GetDefinition()))
	return t, nil
}

// makesAll is a view with each of its triggers as makesAgain has it.
func (d *DB) makesAll(schema string, view *dbselectv1.RelationDetails) (*dbselectv1.RelationDetails, error) {
	view = proto.CloneOf(view)
	for i, t := range view.GetTriggers() {
		made, err := d.makesAgain(schema, t)
		if err != nil {
			return nil, err
		}
		view.GetTriggers()[i] = made
	}
	return view, nil
}

// ownersOf are the schemas of a table's triggers by their names, where changes drop, disable, or enable one: a trigger may
// be in another schema than its table, which may have one of that name on another table.
func (d *DB) ownersOf(ctx context.Context, schema, table string, changes []*dbselectv1.TableChange) (map[string]string, error) {
	owners := map[string]string{}
	changed := func(trigger string) bool {
		return slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool {
			return c.GetDropTrigger() == trigger || c.GetSetTriggerEnabled().GetName() == trigger
		})
	}
	if !slices.ContainsFunc(changes, func(c *dbselectv1.TableChange) bool { return c.HasDropTrigger() || c.HasSetTriggerEnabled() }) {
		return owners, nil
	}
	triggers := d.plan.Relation(table).GetTriggers()
	if d.plan == nil {
		var err error
		if triggers, err = d.triggers(ctx, []any{schema, table}); err != nil {
			return nil, err
		}
	}
	for _, t := range triggers {
		owner, _, _ := triggerName(t.GetDefinition(), schema)
		owner = cmp.Or(owner, schema)
		if other := owners[t.GetName()]; other != "" && changed(t.GetName()) {
			return nil, fmt.Errorf("%s has two triggers %s, one in the schema %s and one in %s, so nothing was changed: change the one you mean in a query tab", table, t.GetName(), other, owner)
		}
		owners[t.GetName()] = owner
	}
	return owners, nil
}
