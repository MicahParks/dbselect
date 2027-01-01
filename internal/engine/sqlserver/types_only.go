package sqlserver

import (
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Types are SQL Server's own, for a backup, which has no server to ask.
func Types() engine.ConvertTypes { return &DB{utf8: true, json: true} }

// Describe writes of a backup's table what Relation does of a server's: its columns' categories, and the definitions of
// its keys and its indexes. descending and filters are by the name of an index.
func Describe(r *dbselectv1.RelationDetails, descending map[string][]string, filters map[string]string) {
	for _, c := range r.GetColumns() {
		c.SetCategory(categoryOf(c.GetDataType()))
	}
	for _, c := range r.GetConstraints() {
		onDelete := c.GetOnDelete()
		if onDelete == "NO ACTION" {
			onDelete = ""
		}
		c.SetDefinition(dialect.Constraint(c, onDelete) + engine.OnUpdate(c.GetOnUpdate()))
	}
	for _, i := range r.GetIndexes() {
		i.SetDefinition(indexDefinition(quote(r.GetSchema(), r.GetName()), i, descending[i.GetName()], nil, filters[i.GetName()]))
	}
	engine.CheckColumns(r, sqlsplit.TSQL)
}
