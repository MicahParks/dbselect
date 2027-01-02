package sqlserver

import (
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// notKept names what a file makes again under the name it had: a snapshot holds no extended property but a comment, nor a
// trigger's place among its table's.
func notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var made, fired []string
	for _, c := range changes {
		table := c.GetAlterTable()
		var dropped, remade []string
		again := func(kind, name string) { remade = append(remade, kind+" "+name) }
		for _, change := range table.GetChanges() {
			dropped = append(dropped, "index "+change.GetDropIndex(), "constraint "+change.GetDropConstraint().GetName(), "trigger "+change.GetDropTrigger())
		}
		// added is made again only where the one of its name is dropped.
		added := func(kind, name string) {
			if name != "" && slices.Contains(dropped, kind+" "+name) {
				again(kind, name)
			}
		}
		for _, change := range table.GetChanges() {
			if change.HasSetViewQuery() {
				for _, i := range plan.Relation(table.GetName()).GetIndexes() {
					again("index", i.GetName())
				}
			}
			if alter := change.GetAlterColumn(); alter.HasDataType() || alter.HasNullable() || alter.HasDefaultValue() {
				was, _ := plan.Column(table.GetName(), alter.GetName())
				if was.GetDefaultValue() != "" && (!alter.HasDefaultValue() || alter.GetDefaultValue() != "") {
					again("default", alter.GetName())
				}
			}
			if change.HasAddIndex() {
				added("index", engine.AddedIndexName(table.GetName(), change.GetAddIndex()))
			}
			added("constraint", change.GetAddConstraint().GetName())
			added("trigger", triggerName(change.GetAddTrigger()))
			if change.HasReplaceTrigger() {
				again("trigger", change.GetReplaceTrigger().GetName())
			}
		}
		for _, what := range remade {
			of := "the " + what + " of " + table.GetName()
			if made = append(made, of); strings.HasPrefix(what, "trigger ") {
				fired = append(fired, of)
			}
		}
	}
	list := func(of []string) string {
		slices.Sort(of)
		return strings.Join(slices.Compact(of), ", ") + "."
	}
	var out []string
	if len(made) > 0 {
		out = append(out, "These are made again, without the extended properties they had, such as a description: "+list(made))
	}
	if len(fired) > 0 {
		out = append(out, "A trigger made again is no longer set as the first or the last to run: "+list(fired))
	}
	return out
}
