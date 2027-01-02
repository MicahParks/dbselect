package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/go-sql-driver/mysql"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// MariaDB is an open MariaDB server: MySQL's, and its sequences.
type MariaDB struct{ MySQL }

var (
	_ engine.CommentAlterer  = (*MySQL)(nil)
	_ engine.ViewAlterer     = (*MySQL)(nil)
	_ engine.TriggerAlterer  = (*MySQL)(nil)
	_ engine.SequenceAlterer = (*MariaDB)(nil)
	_ engine.ViewCreator     = (*MySQL)(nil)
	_ engine.SequenceCreator = (*MariaDB)(nil)
)

// AltersComments, AltersViews, and AltersTriggers: MySQL's and MariaDB's. Neither disables a trigger.
func (*MySQL) AltersComments() {}

func (*MySQL) AltersViews() {}

func (*MySQL) AltersTriggers() {}

// literal is a string literal as the server's default sql_mode reads it, taking a backslash as an escape.
func literal(s string) string {
	return engine.Literal(strings.ReplaceAll(s, `\`, `\\`))
}

// literal is a string literal as a session of the server's own sql_mode reads it.
func (d *DB) literal(s string) string {
	if d.itself {
		return engine.Literal(s)
	}
	return literal(s)
}

const viewSQL = `
SELECT VIEW_DEFINITION, CHECK_OPTION, SECURITY_TYPE
FROM information_schema.VIEWS
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?`

// objects are the Alterer's hooks for comments, a view's query, and triggers. columns are the table's columns
// as the changes before leave them, for a column's comment, which MODIFY COLUMN sets with the rest of the column. warn
// takes what a view loses.
func (d *DB) objects(ctx context.Context, a *engine.Alterer, schema, name string, columns *definitions, warn func(string)) {
	rel := a.Rel
	a.Comment = func(column, comment string) ([]string, error) {
		if column == "" {
			tableType := "BASE TABLE"
			if _, view, ok := engine.Planned(ctx, schema, name); ok && view {
				tableType = "VIEW"
			} else if r := d.plan.Relation(name); r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_VIEW {
				tableType = "VIEW"
			} else if !ok && r == nil {
				if err := d.db.QueryRowContext(ctx, "SELECT TABLE_TYPE FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", schema, name).Scan(&tableType); err != nil {
					return nil, relationError(err, schema, name)
				}
			}
			if tableType == "VIEW" {
				return nil, errors.New("a view takes no comment on MySQL or MariaDB")
			}
			return []string{"ALTER TABLE " + rel + " COMMENT = " + d.literal(comment)}, nil
		}
		current, err := columns.of(column)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", schema, name, err)
		}
		columns.written[column] = recomment(current, comment, d.literal)
		return []string{"ALTER TABLE " + rel + " MODIFY COLUMN " + quote(column) + " " + columns.written[column]}, nil
	}
	a.ViewQuery = func(query string, kept *dbselectv1.ViewHead) ([]string, error) {
		if d.plan != nil && kept == nil {
			statement, err := viewStatement("CREATE OR REPLACE ", d.plan.Relation(name).GetOptions(), "", rel, query)
			return []string{statement}, err
		}
		var definer string
		if d.plan == nil {
			clause, warning, err := d.viewDefiner(ctx, schema, name)
			if err != nil {
				return nil, err
			}
			definer = clause
			if warning != "" {
				warn(warning)
			}
		}
		if kept != nil {
			statement, err := viewStatement("CREATE OR REPLACE ", kept.GetOptions(), definer, rel+dialect.ViewColumns(kept.GetColumns()), query)
			return []string{statement}, err
		}
		var definition, check, security string
		if err := d.db.QueryRowContext(ctx, viewSQL, schema, name).Scan(&definition, &check, &security); err != nil {
			return nil, relationError(err, schema, name)
		}
		// The view's algorithm is SHOW CREATE VIEW's alone.
		var view, created, charset, collation string
		if err := d.db.QueryRowContext(ctx, "SHOW CREATE VIEW "+rel).Scan(&view, &created, &charset, &collation); err != nil {
			return nil, fmt.Errorf("failed to read the view's definition: %w", err)
		}
		head := "CREATE OR REPLACE "
		if algorithm := algorithmOf(created); algorithm != "" {
			head += "ALGORITHM = " + algorithm + " "
		}
		statement := head + definer + "SQL SECURITY " + security + " VIEW " + rel + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")
		if check == "CASCADED" || check == "LOCAL" {
			statement += "\nWITH " + check + " CHECK OPTION"
		}
		return []string{statement}, nil
	}
	a.DropTrigger = func(trigger string) string { return "DROP TRIGGER IF EXISTS " + quote(schema, trigger) }
}

// relationError is a relation's lookup that found none, or failed.
func relationError(err error, schema, name string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return err
}

// algorithmOf is the ALGORITHM in SHOW CREATE VIEW's text, before VIEW: UNDEFINED, MERGE, or TEMPTABLE.
func algorithmOf(created string) string {
	head, _, _ := strings.Cut(created, " VIEW ")
	_, algorithm, ok := strings.Cut(head, "ALGORITHM=")
	if !ok {
		return ""
	}
	algorithm, _, _ = strings.Cut(algorithm, " ")
	return algorithm
}

// recomment is a column's definition with its comment replaced, or taken out where comment is empty.
func recomment(definition, comment string, literal func(string) string) string {
	words := attributes(definition)
	kept := make([]string, 0, len(words)+2)
	for i := 0; i < len(words); i++ {
		if strings.EqualFold(words[i], "COMMENT") && i+1 < len(words) {
			i++
			continue
		}
		kept = append(kept, words[i])
	}
	if comment != "" {
		kept = append(kept, "COMMENT", literal(comment))
	}
	return strings.Join(kept, " ")
}

// triggerDefinition is a trigger as CREATE TRIGGER makes it again: in its table's schema, which a trigger must be
// in whatever the connection's database, its definer left out, so it becomes the login that runs it, and its
// order among the table's others (FOLLOWS, PRECEDES) too.
func triggerDefinition(schema, table, name, timing, event, statement string) string {
	return "CREATE TRIGGER " + quote(schema, name) + " " + timing + " " + event + " ON " + quote(schema, table) + " FOR EACH ROW " + statement
}

const (
	sequenceSQL = `
SELECT COUNT(*)
FROM information_schema.TABLES
WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND TABLE_TYPE = 'SEQUENCE'`
	// sequenceTypeSQL is MariaDB 11.5's on, which gave a sequence a type: before it, each is a BIGINT.
	sequenceTypeSQL = `
SELECT DATA_TYPE
FROM information_schema.SEQUENCES
WHERE SEQUENCE_SCHEMA = ? AND SEQUENCE_NAME = ?`
)

// unknownTable is MariaDB's refusal of an information_schema table it does not have (ER_UNKNOWN_TABLE).
const unknownTable = 1109

func (d *MariaDB) Sequence(ctx context.Context, schema, name string) (*dbselectv1.SequenceDetails, error) {
	var found int
	if err := d.db.QueryRowContext(ctx, sequenceSQL, schema, name).Scan(&found); err != nil {
		return nil, fmt.Errorf("failed to read the sequence: %w", err)
	}
	if found == 0 {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrSequenceNotFound, schema, name)
	}
	dataType := "bigint"
	var refused *mysql.MySQLError
	err := d.db.QueryRowContext(ctx, sequenceTypeSQL, schema, name).Scan(&dataType)
	if err != nil && (!errors.As(err, &refused) || refused.Number != unknownTable) {
		return nil, fmt.Errorf("failed to read the sequence's type: %w", err)
	}
	rel := quote(schema, name)
	var next, minValue, maxValue, start, increment, cache, cycles string
	var cycle bool
	row := d.db.QueryRowContext(ctx, "SELECT next_not_cached_value, minimum_value, maximum_value, start_value, increment, cache_size, cycle_option, cycle_count FROM "+rel)
	if err := row.Scan(&next, &minValue, &maxValue, &start, &increment, &cache, &cycle, &cycles); err != nil {
		return nil, fmt.Errorf("failed to read the sequence: %w", err)
	}
	var shown, created string
	if err := d.db.QueryRowContext(ctx, "SHOW CREATE SEQUENCE "+rel).Scan(&shown, &created); err != nil {
		return nil, fmt.Errorf("failed to read the sequence's definition: %w", err)
	}
	return dbselectv1.SequenceDetails_builder{
		Schema:       proto.String(schema),
		Name:         proto.String(name),
		DataType:     proto.String(dataType),
		StartValue:   proto.String(start),
		Increment:    proto.String(increment),
		MinValue:     proto.String(minValue),
		MaxValue:     proto.String(maxValue),
		Cache:        proto.String(cache),
		Cycle:        proto.Bool(cycle),
		NextUncached: proto.String(next),
		Definition:   proto.String(created + ";"),
	}.Build(), nil
}

// sequenceWords are MariaDB's: NOCACHE and NOCYCLE.
var sequenceWords = engine.SequenceWords{
	NoMin:   "NO MINVALUE",
	NoMax:   "NO MAXVALUE",
	NoCache: "NOCACHE",
	NoCycle: "NOCYCLE",
	Restart: "RESTART WITH",
}

func (d *MariaDB) PlanSequence(_ context.Context, schema, name string, change *dbselectv1.SequenceChange) ([]engine.Statement, error) {
	clauses, err := engine.SequenceClauses(change, sequenceWords)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("ALTER SEQUENCE " + quote(schema, name) + " " + strings.Join(clauses, " "))}, nil
}

func (d *MySQL) PlanCreateView(schema string, view *dbselectv1.NewView) ([]engine.Statement, error) {
	statement, err := viewStatement("CREATE ", view.GetOptions(), "", quote(schema, view.GetName())+dialect.ViewColumns(view.GetColumns()), view.GetQuery())
	if err != nil {
		return nil, fmt.Errorf("view %s: %w", view.GetName(), err)
	}
	return []engine.Statement{engine.DDL(statement)}, nil
}

func (d *MySQL) PlanDropView(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP VIEW " + quote(schema, name))}, nil
}

// PlanCreateSequence names a type other than BIGINT, which a server before 11.5 takes no other of.
func (d *MariaDB) PlanCreateSequence(schema, name string, s *dbselectv1.SequenceDetails) ([]engine.Statement, error) {
	st, err := engine.CreateSequence(quote(schema, name), s, sequenceWords, !strings.EqualFold(s.GetDataType(), "bigint"))
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *MariaDB) PlanDropSequence(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP SEQUENCE " + quote(schema, name))}, nil
}
