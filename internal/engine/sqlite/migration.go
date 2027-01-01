package sqlite

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	_ engine.OfflineDriver = Driver{}
	_ engine.Migrator      = (*offline)(nil)
	_ engine.Rehearser     = (*offline)(nil)
)

// offline is a database in memory with a schema's structure and no row: what is planned against it is read from it,
// and run on it, as on a file.
type offline struct {
	*DB
	plan *engine.Blueprint
	// virtual are the tables a module keeps, which no other database can be given: no change is made to one.
	virtual []*dbselectv1.RelationDetails
}

func (Driver) Offline(ctx context.Context, _ dbselectv1.Engine, version string, plan *engine.Blueprint) (engine.Migrator, error) {
	const memory = ":memory:"
	source := connector{file: memory, alone: true}
	// One connection, never let go of: another would be another database.
	d, err := opened(ctx, engine.Params{OneConnection: true}, memory, source, source)
	if err != nil {
		return nil, err
	}
	d.db.SetConnMaxIdleTime(0)
	if version != "" {
		d.info.ServerVersion, d.minor = version, minorOf(version)
	}
	db := &offline{DB: d, plan: plan}
	if err := db.build(ctx, plan.Now); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// minorOf is a version's second number: 45 of 3.45.1.
func minorOf(version string) int {
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return 0
	}
	minor, _ := strconv.Atoi(parts[1])
	return minor
}

// build makes a schema from its definitions. Each came from a file: it is one CREATE of the kind it stands for, which
// SQLite reads one statement of, and a table filled by a query or kept by a module is refused.
func (d *offline) build(ctx context.Context, schema *engine.SchemaSnapshot) error {
	var indexes, views, triggers []string
	make := func(kind, name, definition string) error {
		tokens, err := tokenize(definition)
		if err != nil {
			return fmt.Errorf("the definition of %s cannot be read: %w", name, err)
		}
		at := func(i int, word string) bool { return i < len(tokens) && tokens[i].is(word) }
		i := 1
		if kind == "INDEX" && at(i, "UNIQUE") {
			i++
		}
		if !at(0, "CREATE") || !at(i, kind) {
			return fmt.Errorf("the definition of %s is not a CREATE %s", name, kind)
		}
		if kind == "TABLE" {
			if _, err := parseDefinition(definition); err != nil {
				return fmt.Errorf("the definition of %s cannot be read: %w", name, err)
			}
		}
		if _, err := d.db.ExecContext(ctx, definition); err != nil {
			return fmt.Errorf("%s cannot be made from its definition: %w", name, err)
		}
		return nil
	}
	for _, r := range schema.Relations {
		if isVirtual(r) {
			d.virtual = append(d.virtual, r)
			continue
		}
		if r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_VIEW {
			views = append(views, r.GetName(), r.GetDefinition())
		} else if err := make("TABLE", r.GetName(), r.GetDefinition()); err != nil {
			return err
		}
		for _, index := range r.GetIndexes() {
			// The index behind a key has the key for its definition.
			if strings.HasPrefix(strings.ToUpper(index.GetDefinition()), "CREATE") {
				indexes = append(indexes, index.GetName(), index.GetDefinition())
			}
		}
		for _, trigger := range r.GetTriggers() {
			triggers = append(triggers, trigger.GetName(), trigger.GetDefinition())
		}
	}
	for _, of := range []struct {
		kind  string
		named []string
	}{{"INDEX", indexes}, {"VIEW", views}, {"TRIGGER", triggers}} {
		for i := 0; i < len(of.named); i += 2 {
			if err := make(of.kind, of.named[i], of.named[i+1]); err != nil {
				return err
			}
		}
	}
	return nil
}

func isVirtual(r *dbselectv1.RelationDetails) bool {
	tokens, err := tokenize(r.GetDefinition())
	return err == nil && len(tokens) > 1 && tokens[0].is("CREATE") && tokens[1].is("VIRTUAL")
}

func (*offline) Blueprint() *engine.Blueprint { return nil }

// PlanCreateKeyed is the table with the options its definition ends in, which a compare does not say.
func (d *offline) PlanCreateKeyed(schema, name string, table *dbselectv1.TableSpec, keys []*dbselectv1.ConstraintSpec) ([]engine.Statement, error) {
	stmts, err := d.DB.PlanCreateKeyed(schema, name, table, keys)
	if def, unread := parseDefinition(d.plan.Becoming(name).GetDefinition()); err == nil && unread == nil {
		var options []string
		if def.withoutRowID() {
			options = append(options, "WITHOUT ROWID")
		}
		if def.strict() {
			options = append(options, "STRICT")
		}
		if len(options) > 0 {
			stmts[0].SQL += " " + strings.Join(options, ", ")
		}
	}
	return stmts, err
}

// strict reports a definition whose options after its body hold STRICT.
func (d *definition) strict() bool {
	tokens, err := tokenize(d.text[d.close:])
	return err == nil && slices.ContainsFunc(tokens, func(t token) bool { return t.is("STRICT") })
}

func (d *offline) PlanDrop(schema, name string) ([]engine.Statement, error) {
	if slices.ContainsFunc(d.virtual, func(r *dbselectv1.RelationDetails) bool { return r.GetName() == name }) {
		return nil, fmt.Errorf("%s is a virtual table, whose module alone can make it again: leave it out, and drop it by hand", name)
	}
	return d.DB.PlanDrop(schema, name)
}

func (d *offline) Rehearse(ctx context.Context, stmts []engine.Statement) (*engine.SchemaSnapshot, error) {
	if _, err := d.ApplyDDL(ctx, stmts); err != nil {
		return nil, err
	}
	file, err := engine.TakeSnapshot(ctx, d, Schema, time.Now(), "")
	if err != nil {
		return nil, err
	}
	made := engine.ReadSnapshot(file)
	made.Relations = append(made.Relations, d.virtual...)
	return made, nil
}

func (*offline) MigrationWords() engine.MigrationWords {
	return engine.MigrationWords{
		Runs: []string{
			"It runs in one transaction. The sqlite3 shell goes on after an error and keeps the rest, so run it with -bail: a table that is made again would else be dropped though its rows were not copied.",
		},
		Last:      true,
		Frame:     frame,
		Statement: written,
		NotKept:   notKept,
	}
}

// frame is a file's transaction, with foreign keys off around it where a table is made again: the pragma does nothing
// within one.
func frame(stmts []engine.Statement) (before []string, within []engine.Statement, after []string) {
	keys := func(st engine.Statement) bool { return st.SQL == foreignKeysOff || st.SQL == foreignKeysOn }
	within = slices.DeleteFunc(slices.Clone(stmts), keys)
	within = checksLast(within)
	if !slices.ContainsFunc(stmts, keys) {
		return []string{"BEGIN;"}, within, []string{"COMMIT;"}
	}
	return []string{foreignKeysOff + ";", "BEGIN;"}, within, []string{"COMMIT;", foreignKeysOn + ";"}
}

// written is a statement as a file has it. A foreign key check only lists the rows it finds, so it is asked for in a
// way that fails with one: no other number's abs is an error.
func written(query string) string {
	table, isCheck := strings.CutPrefix(query, keyCheck)
	if !isCheck {
		return engine.Terminated(query)
	}
	tokens, err := tokenize(strings.TrimSuffix(table, ")"))
	if err != nil || len(tokens) != 1 {
		return engine.Terminated(query)
	}
	return "-- An integer overflow here is a row of this table whose foreign key finds no row.\n" +
		"SELECT abs(-9223372036854775808) FROM pragma_foreign_key_check(" + engine.Literal(tokens[0].name()) + ");\n"
}

// notKept are the parts of a table's definition that a table made for a compare is without.
func notKept(plan *engine.Blueprint, changes []*dbselectv1.SchemaChange) []string {
	var out []string
	for _, c := range changes {
		if !c.HasCreateTable() {
			continue
		}
		name := c.GetCreateTable().GetName()
		tokens, err := tokenize(plan.Becoming(name).GetDefinition())
		if err != nil {
			continue
		}
		for i, t := range tokens {
			next := i+1 < len(tokens)
			switch {
			case t.is("AUTOINCREMENT"):
				out = append(out, "The table "+name+" is made without AUTOINCREMENT.")
			case t.is("COLLATE") && next:
				out = append(out, "The table "+name+" is made without COLLATE "+tokens[i+1].name()+".")
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}
