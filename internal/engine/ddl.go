package engine

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// ErrUnsupported is a change an engine cannot make. It is wrapped with what the change is.
var ErrUnsupported = errors.New("this database engine does not support")

func unsupported(what string) error {
	return fmt.Errorf("%w %s", ErrUnsupported, what)
}

// ColumnAlterer is an engine that changes a column's type, nullability, and default in place.
type ColumnAlterer interface{ AltersColumns() }

// KeyAlterer is an engine that adds and drops primary and unique keys on a table that exists.
type KeyAlterer interface{ AltersKeys() }

// ForeignKeyAlterer is an engine that adds and drops foreign keys on a table that exists.
type ForeignKeyAlterer interface{ AltersForeignKeys() }

// CheckAlterer is an engine that adds and drops checks on a table that exists.
type CheckAlterer interface{ AltersChecks() }

// IndexCreator is an engine that creates an index on a table that exists.
type IndexCreator interface{ CreatesIndexes() }

// TableRenamer is an engine that renames a table that exists.
type TableRenamer interface{ RenamesTables() }

// CommentAlterer is an engine that sets a table's, a view's, and a column's comment.
type CommentAlterer interface{ AltersComments() }

// ViewAlterer is an engine that replaces a view's query.
type ViewAlterer interface{ AltersViews() }

// TriggerAlterer is an engine that adds, replaces, and drops a table's triggers.
type TriggerAlterer interface{ AltersTriggers() }

// TriggerDisabler is an engine that disables and enables a trigger.
type TriggerDisabler interface{ DisablesTriggers() }

// needs is the capability a change takes beyond ALTER_TABLE, and what to call it where it is lacking.
func needs(change *dbselectv1.TableChange) (dbselectv1.Capability, string) {
	switch change.WhichChange() {
	case dbselectv1.TableChange_AlterColumn_case:
		return dbselectv1.Capability_CAPABILITY_ALTER_COLUMN, "changing a column's type, nullability, or default"
	case dbselectv1.TableChange_AddConstraint_case:
		return constraintCapability(change.GetAddConstraint().GetKind())
	case dbselectv1.TableChange_DropConstraint_case:
		return constraintCapability(change.GetDropConstraint().GetKind())
	case dbselectv1.TableChange_AddIndex_case:
		return dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "creating an index on a table that exists"
	case dbselectv1.TableChange_RenameIndex_case:
		return dbselectv1.Capability_CAPABILITY_CREATE_INDEX, "renaming an index"
	case dbselectv1.TableChange_RenameConstraint_case:
		return dbselectv1.Capability_CAPABILITY_ALTER_KEYS, "renaming a key, a foreign key, or a check"
	case dbselectv1.TableChange_RenameTable_case:
		return dbselectv1.Capability_CAPABILITY_RENAME_TABLE, "renaming a table"
	case dbselectv1.TableChange_SetComment_case, dbselectv1.TableChange_SetColumnComment_case:
		return dbselectv1.Capability_CAPABILITY_ALTER_COMMENTS, "setting a comment"
	case dbselectv1.TableChange_SetViewQuery_case:
		return dbselectv1.Capability_CAPABILITY_ALTER_VIEWS, "replacing a view's query"
	case dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_DropTrigger_case:
		return dbselectv1.Capability_CAPABILITY_ALTER_TRIGGERS, "adding, replacing, or dropping a trigger"
	case dbselectv1.TableChange_SetTriggerEnabled_case:
		return dbselectv1.Capability_CAPABILITY_DISABLE_TRIGGERS, "disabling or enabling a trigger"
	}
	return dbselectv1.Capability_CAPABILITY_UNSPECIFIED, ""
}

func constraintCapability(kind dbselectv1.ConstraintKind) (dbselectv1.Capability, string) {
	switch kind {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		return dbselectv1.Capability_CAPABILITY_ALTER_FOREIGN_KEYS, "adding or dropping a foreign key on a table that exists"
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		return dbselectv1.Capability_CAPABILITY_ALTER_CHECKS, "adding or dropping a check on a table that exists"
	}
	return dbselectv1.Capability_CAPABILITY_ALTER_KEYS, "adding or dropping a key on a table that exists"
}

// Refused is the first change db lacks the capability to make, as ErrUnsupported, or nil: the server refuses
// what the engine's declaration does not grant, whatever a client offers.
func Refused(db DB, changes []*dbselectv1.TableChange) error {
	for _, change := range changes {
		if c, what := needs(change); c != dbselectv1.Capability_CAPABILITY_UNSPECIFIED && !Has(db, c) {
			return unsupported(what)
		}
	}
	return nil
}

// TransactionalDDL is an engine whose ApplyDDL keeps every statement or none.
type TransactionalDDL interface{ RollsBackDDL() }

// A foreign key's actions, which are spliced into a statement as they are.
var onDelete = []string{"", "NO ACTION", "RESTRICT", "CASCADE", "SET NULL", "SET DEFAULT"}

// OnUpdate is a foreign key's clause for its action on update, empty for NO ACTION, which is every engine's default.
func OnUpdate(action string) string {
	if action = strings.ToUpper(strings.TrimSpace(action)); action != "" && action != "NO ACTION" {
		return " ON UPDATE " + action
	}
	return ""
}

// DDL is a statement that changes the schema: it takes no values. Its display ends in one semicolon, a PL/SQL
// block's END; its own.
func DDL(sql string) Statement {
	if strings.HasSuffix(strings.TrimSpace(sql), ";") {
		return Statement{SQL: sql, Display: sql}
	}
	return Statement{SQL: sql, Display: sql + ";"}
}

// ColumnDefinition is a column as CREATE TABLE and ADD COLUMN declare it. Its type and its default are the
// customer's own SQL.
func (d Dialect) ColumnDefinition(c *dbselectv1.ColumnSpec) (string, error) {
	if c.GetName() == "" {
		return "", errors.New("a column needs a name")
	}
	if strings.TrimSpace(c.GetDataType()) == "" {
		return "", fmt.Errorf("column %s needs a type", c.GetName())
	}
	parts := []string{d.Quote(c.GetName()), strings.TrimSpace(c.GetDataType())}
	// Oracle takes a default only before a constraint; the other engines take either order.
	if strings.TrimSpace(c.GetDefaultValue()) != "" {
		clause := "DEFAULT " + strings.TrimSpace(c.GetDefaultValue())
		if d.DefaultName != nil {
			if name := d.DefaultName(c.GetName()); name != "" {
				clause = "CONSTRAINT " + d.Quote(name) + " " + clause
			}
		}
		parts = append(parts, clause)
	}
	switch {
	case !c.GetNullable():
		parts = append(parts, "NOT NULL")
	case d.SaysNull != nil && d.SaysNull(c.GetDataType()):
		parts = append(parts, "NULL")
	}
	return strings.Join(parts, " "), nil
}

// ConstraintClause is a key, a foreign key, or a check as ADD declares it.
func (d Dialect) ConstraintClause(c *dbselectv1.ConstraintSpec) (string, error) {
	action := strings.ToUpper(strings.TrimSpace(c.GetOnDelete()))
	switch c.GetKind() {
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
		if len(c.GetColumns()) == 0 {
			return "", errors.New("a key needs a column")
		}
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY:
		if len(c.GetColumns()) == 0 || len(c.GetColumns()) != len(c.GetReferencedColumns()) {
			return "", errors.New("a foreign key needs as many columns as it references")
		}
		if c.GetReferencedSchema() == "" || c.GetReferencedTable() == "" {
			return "", errors.New("a foreign key needs the table it references")
		}
		if !slices.Contains(onDelete, action) {
			return "", fmt.Errorf("%q is not what a foreign key does on delete", c.GetOnDelete())
		}
		if !slices.Contains(onDelete, strings.ToUpper(strings.TrimSpace(c.GetOnUpdate()))) {
			return "", fmt.Errorf("%q is not what a foreign key does on update", c.GetOnUpdate())
		}
	case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
		if strings.TrimSpace(c.GetCheck()) == "" {
			return "", errors.New("a check needs a condition")
		}
	default:
		return "", errors.New("a constraint to add is a primary key, a unique key, a foreign key, or a check")
	}
	clause := d.Constraint(dbselectv1.Constraint_builder{
		Kind:              c.GetKind().Enum(),
		Columns:           c.GetColumns(),
		Definition:        new(strings.TrimSpace(c.GetCheck())),
		ReferencedSchema:  new(c.GetReferencedSchema()),
		ReferencedTable:   new(c.GetReferencedTable()),
		ReferencedColumns: c.GetReferencedColumns(),
	}.Build(), action)
	if c.GetKind() == dbselectv1.ConstraintKind_CONSTRAINT_KIND_FOREIGN_KEY {
		clause += OnUpdate(c.GetOnUpdate())
	}
	clause, err := d.withClauses(clause, c.GetBeyond())
	if err != nil {
		return "", err
	}
	if c.GetName() != "" && (!d.PrimaryUnnamed || c.GetKind() != dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY) {
		clause = "CONSTRAINT " + d.Quote(c.GetName()) + " " + clause
	}
	return clause, nil
}

// withClauses is a constraint's clause with those beyond it, each of which the engine knows.
func (d Dialect) withClauses(clause, beyond string) (string, error) {
	if beyond == "" {
		return clause, nil
	}
	if d.Clauses != nil {
		if whole, ok := d.Clauses(clause, beyond); ok {
			return whole, nil
		}
	}
	return "", unsupported("adding a key, a check, or an index with " + beyond)
}

// CreateTable is a table of columns and a primary key, and of the clauses given: more keys, and checks.
func (d Dialect) CreateTable(rel string, t *dbselectv1.TableSpec, clauses ...string) (Statement, error) {
	if len(t.GetColumns()) == 0 {
		return Statement{}, errors.New("a table needs a column")
	}
	lines := make([]string, 0, len(t.GetColumns())+1)
	for _, c := range t.GetColumns() {
		definition, err := d.ColumnDefinition(c)
		if err != nil {
			return Statement{}, err
		}
		lines = append(lines, "  "+definition)
	}
	if len(t.GetPrimaryKey()) > 0 {
		key, err := d.withClauses("PRIMARY KEY ("+d.Columns(t.GetPrimaryKey())+")", t.GetPrimaryKeyBeyond())
		if err != nil {
			return Statement{}, err
		}
		if t.GetPrimaryKeyName() != "" && !d.PrimaryUnnamed {
			key = "CONSTRAINT " + d.Quote(t.GetPrimaryKeyName()) + " " + key
		}
		lines = append(lines, "  "+key)
	}
	for _, clause := range clauses {
		lines = append(lines, "  "+clause)
	}
	statement := "CREATE TABLE " + rel + " (\n" + strings.Join(lines, ",\n") + "\n)"
	if t.GetBeyond() != "" {
		if d.TableOptions == nil {
			return Statement{}, unsupported("making a table with " + t.GetBeyond())
		}
		options, err := d.TableOptions(t.GetBeyond())
		if err != nil {
			return Statement{}, err
		}
		statement += " " + options
	}
	return DDL(statement), nil
}

func DropTable(rel string) Statement {
	return DDL("DROP TABLE " + rel)
}

// Alterer plans the changes to one table. Its dialect spells what every engine spells alike, and the rest is
// the engine's: a nil func is a change it cannot make.
type Alterer struct {
	Dialect Dialect
	// Rel is the table as a statement names it, and Table its own name.
	Rel   string
	Table string
	// CreateIndex is the statement up to the index's columns, and DropIndex the whole of it.
	CreateIndex func(name string, unique bool) string
	DropIndex   func(name string) string
	// RenameIndex and RenameConstraint are the whole statement that renames an index, and a key, a foreign key,
	// or a check. Nil, the engine renames none: PlanSchema drops it and adds it again under the new name.
	RenameIndex      func(name, to string) string
	RenameConstraint func(name, to string) string
	// RenameTable is what follows ALTER TABLE and the table. With it and Rename nil, a table cannot be renamed,
	// and the engine is no TableRenamer: Firebird's.
	RenameTable func(to string) string
	// RenameColumn is what follows ALTER TABLE and the table to rename a column: RENAME COLUMN where nil.
	RenameColumn func(column, to string) string
	// BeforeDropColumn are the statements a column's drop needs before it, none where nil.
	BeforeDropColumn func(column string) ([]string, error)
	// Rename is the whole statement that renames a column, or the table where column is empty, for an engine
	// with no ALTER TABLE for either: SQL Server's sp_rename. It replaces RenameTable.
	Rename func(column, to string) string
	// AddColumn follows ALTER TABLE and the table to add a column: ADD COLUMN where empty; DropColumn, to drop
	// one: DROP COLUMN where empty.
	AddColumn   string
	DropColumn  string
	AlterColumn func(c *dbselectv1.AlterColumn) ([]string, error)
	// Invisible follows ALTER TABLE and the table to leave a column out of a SELECT *, or to have it there.
	Invisible      func(column string, invisible bool) string
	DropConstraint func(c *dbselectv1.DropConstraint) (string, error)
	// Comment sets a comment, the relation's where column is empty; an empty comment drops it.
	Comment func(column, comment string) ([]string, error)
	// ViewQuery replaces a view's query, and its head where one is given: nil keeps the view's.
	ViewQuery func(query string, head *dbselectv1.ViewHead) ([]string, error)
	// Syntax splits a trigger's statement, which must be one CREATE TRIGGER.
	Syntax sqlsplit.Syntax
	// DropTrigger drops a trigger, and ReplaceTrigger replaces one with a CREATE TRIGGER statement: DropTrigger,
	// then the statement, where nil.
	DropTrigger    func(name string) string
	ReplaceTrigger func(name, definition string) ([]string, error)
	// AddTrigger is the statements that add a trigger: the statement alone where nil.
	AddTrigger    func(definition string) ([]string, error)
	EnableTrigger func(name string, enabled bool) string
	// TriggerName is the name a trigger's statement gives it. A trigger that is replaced under another name is then the
	// one that changes after it, by its old name, are of.
	TriggerName func(definition string) string
}

// Plan renders changes as statements, in their order.
func (a Alterer) Plan(changes []*dbselectv1.TableChange) ([]Statement, error) {
	if len(changes) == 0 {
		return nil, errors.New("nothing to change")
	}
	alter := "ALTER TABLE " + a.Rel + " "
	var stmts []Statement
	// triggers are the new names of those replaced.
	triggers := map[string]string{}
	for i, change := range changes {
		var sql []string
		switch change.WhichChange() {
		case dbselectv1.TableChange_AddColumn_case:
			definition, err := a.Dialect.ColumnDefinition(change.GetAddColumn())
			if err != nil {
				return nil, err
			}
			add := a.AddColumn
			if add == "" {
				add = "ADD COLUMN "
			}
			sql = []string{alter + add + definition}
		case dbselectv1.TableChange_DropColumn_case:
			if change.GetDropColumn() == "" {
				return nil, errors.New("a column to drop needs its name")
			}
			drop := a.DropColumn
			if drop == "" {
				drop = "DROP COLUMN "
			}
			if a.BeforeDropColumn != nil {
				var err error
				if sql, err = a.BeforeDropColumn(change.GetDropColumn()); err != nil {
					return nil, err
				}
			}
			sql = append(sql, alter+drop+a.Dialect.Quote(change.GetDropColumn()))
		case dbselectv1.TableChange_RenameColumn_case:
			rename := change.GetRenameColumn()
			if rename.GetName() == "" || rename.GetNewName() == "" {
				return nil, errors.New("a column to rename needs its name and its new one")
			}
			switch {
			case a.Rename != nil:
				sql = []string{a.Rename(rename.GetName(), rename.GetNewName())}
			case a.RenameColumn != nil:
				sql = []string{alter + a.RenameColumn(rename.GetName(), rename.GetNewName())}
			default:
				sql = []string{alter + "RENAME COLUMN " + a.Dialect.Quote(rename.GetName()) + " TO " + a.Dialect.Quote(rename.GetNewName())}
			}
		case dbselectv1.TableChange_AlterColumn_case:
			if a.AlterColumn == nil {
				return nil, unsupported("changing a column's type, nullability, or default")
			}
			column := change.GetAlterColumn()
			changes := column.HasDataType() || column.HasNullable() || column.HasDefaultValue()
			if column.HasInvisible() && a.Invisible == nil {
				return nil, unsupported("making a column invisible")
			}
			if column.GetName() == "" || !changes && !column.HasInvisible() {
				return nil, errors.New("a column to change needs its name and what changes")
			}
			if column.HasDataType() && strings.TrimSpace(column.GetDataType()) == "" {
				return nil, fmt.Errorf("column %s needs a type", column.GetName())
			}
			if changes {
				var err error
				if sql, err = a.AlterColumn(column); err != nil {
					return nil, err
				}
			}
			if column.HasInvisible() {
				sql = append(sql, alter+a.Invisible(column.GetName(), column.GetInvisible()))
			}
		case dbselectv1.TableChange_AddConstraint_case:
			if a.DropConstraint == nil {
				return nil, unsupported("adding a key, a foreign key, or a check to a table that exists")
			}
			clause, err := a.Dialect.ConstraintClause(change.GetAddConstraint())
			if err != nil {
				return nil, err
			}
			sql = []string{alter + "ADD " + clause}
		case dbselectv1.TableChange_DropConstraint_case:
			if a.DropConstraint == nil {
				return nil, unsupported("dropping a key, a foreign key, or a check")
			}
			dropped, err := a.DropConstraint(change.GetDropConstraint())
			if err != nil {
				return nil, err
			}
			sql = []string{alter + dropped}
		case dbselectv1.TableChange_AddIndex_case:
			index := change.GetAddIndex()
			if len(index.GetColumns()) == 0 {
				return nil, errors.New("an index needs a column")
			}
			if a.CreateIndex == nil {
				return nil, unsupported("creating an index on a table that exists")
			}
			beyond, err := a.Dialect.withClauses("", index.GetBeyond())
			if err != nil {
				return nil, err
			}
			sql = []string{strings.TrimRight(a.CreateIndex(AddedIndexName(a.Table, index), index.GetUnique())+IndexColumns(a.Dialect, index)+" "+beyond, " ")}
		case dbselectv1.TableChange_DropIndex_case:
			if change.GetDropIndex() == "" {
				return nil, errors.New("an index to drop needs its name")
			}
			sql = []string{a.DropIndex(change.GetDropIndex())}
		case dbselectv1.TableChange_RenameIndex_case, dbselectv1.TableChange_RenameConstraint_case:
			rename, hook, what := change.GetRenameIndex(), a.RenameIndex, "an index"
			if change.HasRenameConstraint() {
				rename, hook, what = change.GetRenameConstraint(), a.RenameConstraint, "a constraint"
			}
			if rename.GetName() == "" || rename.GetNewName() == "" {
				return nil, fmt.Errorf("%s to rename needs its name and its new one", what)
			}
			if hook == nil {
				return nil, unsupported("renaming " + what)
			}
			sql = []string{hook(rename.GetName(), rename.GetNewName())}
		case dbselectv1.TableChange_RenameTable_case:
			if change.GetRenameTable() == "" {
				return nil, errors.New("a table to rename needs its new name")
			}
			switch {
			case a.Rename != nil:
				sql = []string{a.Rename("", change.GetRenameTable())}
			case a.RenameTable != nil:
				sql = []string{alter + a.RenameTable(change.GetRenameTable())}
			default:
				return nil, unsupported("renaming a table")
			}
		case dbselectv1.TableChange_SetComment_case:
			if a.Comment == nil {
				return nil, unsupported("setting a comment")
			}
			var err error
			if sql, err = a.Comment("", change.GetSetComment()); err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_SetColumnComment_case:
			comment := change.GetSetColumnComment()
			if comment.GetName() == "" {
				return nil, errors.New("a column's comment needs the column's name")
			}
			if a.Comment == nil {
				return nil, unsupported("setting a comment")
			}
			var err error
			if sql, err = a.Comment(comment.GetName(), comment.GetComment()); err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_SetViewQuery_case:
			query := strings.TrimSpace(change.GetSetViewQuery())
			if query == "" {
				return nil, errors.New("a view needs a query")
			}
			if a.ViewQuery == nil {
				return nil, unsupported("replacing a view's query")
			}
			var err error
			if sql, err = a.ViewQuery(query, change.GetViewHead()); err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_AddTrigger_case:
			if a.DropTrigger == nil {
				return nil, unsupported("adding a trigger")
			}
			definition, err := TriggerStatement(change.GetAddTrigger(), a.Syntax)
			if err != nil {
				return nil, err
			}
			if a.AddTrigger != nil {
				sql, err = a.AddTrigger(definition)
			} else {
				sql = []string{definition}
			}
			if err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_ReplaceTrigger_case:
			replace := change.GetReplaceTrigger()
			if replace.GetName() == "" {
				return nil, errors.New("a trigger to replace needs its name")
			}
			if a.DropTrigger == nil {
				return nil, unsupported("replacing a trigger")
			}
			definition, err := TriggerStatement(replace.GetDefinition(), a.Syntax)
			if err != nil {
				return nil, err
			}
			if a.TriggerName != nil {
				triggers[replace.GetName()] = a.TriggerName(definition)
			}
			if a.ReplaceTrigger != nil {
				sql, err = a.ReplaceTrigger(replace.GetName(), definition)
			} else {
				sql = []string{a.DropTrigger(replace.GetName()), definition}
			}
			if err != nil {
				return nil, err
			}
		case dbselectv1.TableChange_DropTrigger_case:
			if change.GetDropTrigger() == "" {
				return nil, errors.New("a trigger to drop needs its name")
			}
			if a.DropTrigger == nil {
				return nil, unsupported("dropping a trigger")
			}
			sql = []string{a.DropTrigger(change.GetDropTrigger())}
		case dbselectv1.TableChange_SetTriggerEnabled_case:
			enabled := change.GetSetTriggerEnabled()
			if enabled.GetName() == "" {
				return nil, errors.New("a trigger to disable or enable needs its name")
			}
			if a.EnableTrigger == nil {
				return nil, unsupported("disabling or enabling a trigger")
			}
			sql = []string{a.EnableTrigger(cmp.Or(triggers[enabled.GetName()], enabled.GetName()), enabled.GetEnabled())}
		default:
			return nil, errors.New("a change is empty")
		}
		for _, statement := range sql {
			st := DDL(statement)
			st.Change = i
			stmts = append(stmts, st)
		}
	}
	return stmts, nil
}

// TriggerStatement is a trigger's statement as it runs: one statement, split by syntax, that creates a trigger.
// The rest of it is the customer's own SQL.
func TriggerStatement(text string, syntax sqlsplit.Syntax) (string, error) {
	stmts, err := sqlsplit.Split(text, syntax)
	if err != nil {
		return "", err
	}
	if len(stmts) != 1 {
		return "", errors.New("a trigger is one CREATE TRIGGER statement")
	}
	words := sqlsplit.Words(stmts[0].SQL, syntax, triggerWithin)
	if len(words) < 2 || !strings.EqualFold(words[0], "CREATE") || !slices.ContainsFunc(words[1:], func(w string) bool {
		return strings.EqualFold(w, "TRIGGER")
	}) {
		return "", errors.New("a trigger is one CREATE TRIGGER statement")
	}
	return stmts[0].SQL, nil
}

// triggerWithin is how many words may come before TRIGGER: CREATE OR REPLACE EDITIONABLE TRIGGER, or MySQL's
// CREATE DEFINER = `a`@`b` TRIGGER.
const triggerWithin = 8

// CreateIndex begins a CREATE INDEX statement.
func CreateIndex(unique bool) string {
	if unique {
		return "CREATE UNIQUE INDEX "
	}
	return "CREATE INDEX "
}

// IndexColumns is what follows an index's table: its columns, and those it only holds.
func IndexColumns(d Dialect, index *dbselectv1.IndexSpec) string {
	parts := make([]string, len(index.GetColumns()))
	for i, c := range index.GetColumns() {
		if parts[i] = d.Quote(c); slices.Contains(index.GetDescending(), c) {
			parts[i] += " DESC"
		}
	}
	columns := " (" + strings.Join(parts, ", ") + ")"
	if len(index.GetInclude()) > 0 {
		columns += " INCLUDE (" + d.Columns(index.GetInclude()) + ")"
	}
	return columns
}

// NameNow is the name that the column c changes has in the table as it stands, before the changes ahead of c rename it.
func NameNow(changes []*dbselectv1.TableChange, c *dbselectv1.AlterColumn) string {
	name := c.GetName()
	ahead := slices.IndexFunc(changes, func(change *dbselectv1.TableChange) bool { return change.GetAlterColumn() == c })
	for _, change := range slices.Backward(changes[:max(ahead, 0)]) {
		if rename := change.GetRenameColumn(); rename.GetNewName() == name {
			name = rename.GetName()
		}
	}
	return name
}
