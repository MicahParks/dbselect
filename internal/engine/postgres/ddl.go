package postgres

import (
	"cmp"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// tableClauses are what a CREATE statement says after its columns: PARTITION BY its key, USING an access method
// other than heap, and WITH its storage parameters.
type tableClauses struct {
	partitionKey, accessMethod, options string
}

// storage is the USING and WITH clauses, each with a space before it.
func (t tableClauses) storage() string {
	var s string
	if t.accessMethod != "" {
		s += " USING " + t.accessMethod
	}
	if t.options != "" {
		s += " WITH (" + t.options + ")"
	}
	return s
}

// definition assembles a CREATE statement from catalog details. body is the view query for views, or the
// foreign server name for foreign tables.
func definition(r *dbselectv1.RelationDetails, body string, clauses tableClauses) string {
	rel := ident(r.GetSchema(), r.GetName())
	var b strings.Builder
	switch r.GetKind() {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		b.WriteString("CREATE VIEW " + rel + " AS\n" + body + "\n")
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		b.WriteString("CREATE MATERIALIZED VIEW " + rel + clauses.storage() + " AS\n" + body + "\n")
	default:
		keyword := "TABLE"
		if r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE {
			keyword = "FOREIGN TABLE"
		}
		b.WriteString("CREATE " + keyword + " " + rel + " (\n")
		var lines []string
		for _, c := range r.GetColumns() {
			lines = append(lines, "    "+columnDefinition(c))
		}
		if r.GetKind() != dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE {
			for _, con := range r.GetConstraints() {
				lines = append(lines, "    CONSTRAINT "+ident(con.GetName())+" "+con.GetDefinition())
			}
		}
		b.WriteString(strings.Join(lines, ",\n"))
		b.WriteString("\n)")
		if clauses.partitionKey != "" {
			b.WriteString(" PARTITION BY " + clauses.partitionKey)
		}
		if r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE {
			b.WriteString(" SERVER " + ident(body))
		}
		b.WriteString(clauses.storage() + ";\n")
	}

	constraintNames := make(map[string]bool, len(r.GetConstraints()))
	for _, con := range r.GetConstraints() {
		constraintNames[con.GetName()] = true
	}
	for _, idx := range r.GetIndexes() {
		if !constraintNames[idx.GetName()] {
			b.WriteString("\n" + idx.GetDefinition() + ";\n")
		}
	}
	for _, trg := range r.GetTriggers() {
		b.WriteString("\n" + trg.GetDefinition() + ";\n")
	}
	if r.GetComment() != "" {
		b.WriteString("\nCOMMENT ON " + commentTarget(r.GetKind()) + " " + rel + " IS " + engine.Literal(r.GetComment()) + ";\n")
	}
	for _, c := range r.GetColumns() {
		if c.GetComment() != "" {
			b.WriteString("COMMENT ON COLUMN " + rel + "." + ident(c.GetName()) + " IS " + engine.Literal(c.GetComment()) + ";\n")
		}
	}
	return b.String()
}

func columnDefinition(c *dbselectv1.ColumnDetails) string {
	parts := []string{ident(c.GetName()), c.GetDataType()}
	if c.GetCollation() != "" {
		parts = append(parts, c.GetCollation())
	}
	if !c.GetNullable() {
		parts = append(parts, "NOT NULL")
	}
	switch {
	case c.GetGenerated() != "":
		parts = append(parts, "GENERATED ALWAYS AS ("+c.GetGenerated()+") "+cmp.Or(c.GetBeyond(), "STORED"))
	case c.GetIdentity() != "":
		parts = append(parts, "GENERATED "+strings.ToUpper(c.GetIdentity())+" AS IDENTITY")
		if c.GetBeyond() != "" {
			parts = append(parts, c.GetBeyond())
		}
	case c.GetDefaultValue() != "":
		parts = append(parts, "DEFAULT "+c.GetDefaultValue())
	}
	return strings.Join(parts, " ")
}

func commentTarget(kind dbselectv1.RelationKind) string {
	switch kind {
	case dbselectv1.RelationKind_RELATION_KIND_VIEW:
		return "VIEW"
	case dbselectv1.RelationKind_RELATION_KIND_MATERIALIZED_VIEW:
		return "MATERIALIZED VIEW"
	case dbselectv1.RelationKind_RELATION_KIND_FOREIGN_TABLE:
		return "FOREIGN TABLE"
	}
	return "TABLE"
}
