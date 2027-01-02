package sqlserver

import (
	"cmp"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// Types are SQL Server's own, for a backup, which has no server to ask.
func Types() engine.ConvertTypes { return &DB{utf8: true, json: true} }

// IndexParts are what of a table's indexes their messages do not say, each by the name of an index, and of its columns:
// Bases has the type whose values one made with CREATE TYPE … FROM holds, by the name of the column.
type IndexParts struct {
	Bases               map[string]string
	Descending, Ordered map[string][]string
	Filters, Options    map[string]string
}

// describe writes the definition of each index, and what its key is that one made unasked is not.
func (p *IndexParts) describe(r *dbselectv1.RelationDetails) {
	for _, c := range r.GetConstraints() {
		if i := slices.IndexFunc(r.GetIndexes(), func(i *dbselectv1.Index) bool { return i.GetName() == c.GetName() }); i >= 0 {
			c.SetBeyond(strings.TrimSpace(keyBeyond(c.GetKind(), r.GetIndexes()[i], p.Descending[c.GetName()]) + " " + p.Options[c.GetName()]))
		}
	}
	for _, i := range r.GetIndexes() {
		name := i.GetName()
		i.SetDefinition(strings.TrimSpace(indexDefinition(quote(r.GetSchema(), r.GetName()), i, p.Descending[name], p.Ordered[name], p.Filters[name]) + " " + p.Options[name]))
	}
}

// Describe writes of a backup's table what Relation does of a server's: its columns' categories, and the definitions of
// its keys and its indexes.
func Describe(r *dbselectv1.RelationDetails, parts *IndexParts) {
	for _, c := range r.GetColumns() {
		c.SetCategory(categoryOf(cmp.Or(parts.Bases[c.GetName()], c.GetDataType())))
	}
	defineConstraints(r)
	parts.describe(r)
	engine.CheckColumns(r, sqlsplit.TSQL)
}

// SetHistory says of a temporal table which one keeps its old rows, or of that one whose they are.
func SetHistory(r *dbselectv1.RelationDetails, historySchema, history, schema, name string) {
	if name != "" {
		written := quote(name)
		if schema != r.GetSchema() {
			name, written = schema+"."+name, quote(schema, name)
		}
		r.SetHistoryOf(name)
		r.SetOptions(historyOf + written)
		return
	}
	written := quote(history)
	if historySchema != r.GetSchema() {
		written = quote(historySchema, history)
	}
	r.SetOptions(versioned + " (HISTORY_TABLE = " + written + ")")
}
