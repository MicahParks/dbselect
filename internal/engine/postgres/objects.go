package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var (
	_ engine.CommentAlterer  = (*PostgreSQL)(nil)
	_ engine.ViewAlterer     = (*PostgreSQL)(nil)
	_ engine.TriggerAlterer  = (*PostgreSQL)(nil)
	_ engine.TriggerDisabler = (*PostgreSQL)(nil)
	_ engine.SequenceAlterer = (*PostgreSQL)(nil)
	_ engine.ViewCreator     = (*PostgreSQL)(nil)
	_ engine.SequenceCreator = (*PostgreSQL)(nil)
)

// AltersComments, AltersViews, AltersTriggers, and DisablesTriggers: PostgreSQL's, which CockroachDB is not given
// yet (Tier 2).
func (*PostgreSQL) AltersComments() {}

func (*PostgreSQL) AltersViews() {}

func (*PostgreSQL) AltersTriggers() {}

func (*PostgreSQL) DisablesTriggers() {}

const relationKindSQL = `
SELECT c.relkind::text, COALESCE(pg_catalog.array_to_string(c.reloptions, ', '), '')
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
WHERE n.nspname = $1 AND c.relname = $2`

// relationOf is a relation's kind, as pg_class keeps it, and its options, as WITH takes them: a table's or a
// view's of none where the schema change being planned makes it.
func (d *DB) relationOf(ctx context.Context, schema, name string) (string, string, error) {
	if _, view, ok := engine.Planned(ctx, schema, name); ok {
		if view {
			return "v", "", nil
		}
		return "r", "", nil
	}
	if d.plan != nil {
		return d.plannedKind(schema, name)
	}
	var kind, options string
	err := d.pool.QueryRow(ctx, relationKindSQL, schema, name).Scan(&kind, &options)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	return kind, options, err
}

// objects are the Alterer's hooks for comments, a view's query, and triggers.
func (d *DB) objects(ctx context.Context, a *engine.Alterer, schema, name string) {
	rel := a.Rel
	a.Comment = func(column, comment string) ([]string, error) {
		target := "COLUMN " + rel + "." + ident(column)
		if column == "" {
			kind, _, err := d.relationOf(ctx, schema, name)
			if err != nil {
				return nil, err
			}
			target = commentTarget(relkinds[kind]) + " " + rel
		}
		value := "NULL"
		if comment != "" {
			value = literal(comment)
		}
		return []string{"COMMENT ON " + target + " IS " + value}, nil
	}
	a.ViewQuery = func(query string, head *dbselectv1.ViewHead) ([]string, error) {
		kind, options, err := d.relationOf(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		if kind != "v" {
			return nil, errors.New("only a view's query can be replaced: replacing a materialized view's drops its indexes and grants")
		}
		if head != nil {
			options = head.GetOptions()
		}
		// CREATE OR REPLACE VIEW sets the options to those it names, so the view's are named again.
		with, err := withOptions(options)
		if err != nil {
			return nil, err
		}
		return []string{"CREATE OR REPLACE VIEW " + rel + dialect.ViewColumns(head.GetColumns()) + with + " AS\n" + strings.TrimRight(strings.TrimSpace(query), ";")}, nil
	}
	a.DropTrigger = func(trigger string) string { return "DROP TRIGGER " + ident(trigger) + " ON " + rel }
	a.TriggerName = triggerName
	a.EnableTrigger = func(trigger string, enabled bool) string {
		if enabled {
			return "ALTER TABLE " + rel + " ENABLE TRIGGER " + ident(trigger)
		}
		return "ALTER TABLE " + rel + " DISABLE TRIGGER " + ident(trigger)
	}
}

const sequenceSQL = `
SELECT s.data_type::text, s.start_value::text, s.increment_by::text, s.min_value::text, s.max_value::text,
       s.cache_size::text, s.cycle, COALESCE(s.last_value::text, ''),
       COALESCE((SELECT tn.nspname || '.' || t.relname || '.' || a.attname
                 FROM pg_catalog.pg_depend dep
                 JOIN pg_catalog.pg_class t ON t.oid = dep.refobjid
                 JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace
                 JOIN pg_catalog.pg_attribute a ON a.attrelid = dep.refobjid AND a.attnum = dep.refobjsubid
                 WHERE dep.classid = 'pg_catalog.pg_class'::regclass AND dep.objid = c.oid
                   AND dep.refclassid = 'pg_catalog.pg_class'::regclass AND dep.deptype IN ('a', 'i')
                 LIMIT 1), '')
FROM pg_catalog.pg_sequences s
JOIN pg_catalog.pg_namespace n ON n.nspname = s.schemaname
JOIN pg_catalog.pg_class c ON c.relnamespace = n.oid AND c.relname = s.sequencename
WHERE s.schemaname = $1 AND s.sequencename = $2`

func (d *PostgreSQL) Sequence(ctx context.Context, schema, name string) (*dbselectv1.SequenceDetails, error) {
	var dataType, start, increment, minValue, maxValue, cache, last, ownedBy string
	var cycle bool
	err := d.pool.QueryRow(ctx, sequenceSQL, schema, name).Scan(&dataType, &start, &increment, &minValue, &maxValue, &cache, &cycle, &last, &ownedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrSequenceNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the sequence: %w", err)
	}
	s := dbselectv1.SequenceDetails_builder{
		Schema:     proto.String(schema),
		Name:       proto.String(name),
		DataType:   proto.String(dataType),
		StartValue: proto.String(start),
		Increment:  proto.String(increment),
		MinValue:   proto.String(minValue),
		MaxValue:   proto.String(maxValue),
		Cache:      proto.String(cache),
		Cycle:      proto.Bool(cycle),
		LastValue:  proto.String(last),
		OwnedBy:    proto.String(ownedBy),
	}.Build()
	s.SetDefinition(sequenceDefinition(s))
	return s, nil
}

// sequenceDefinition is a CREATE SEQUENCE of the sequence's settings.
func sequenceDefinition(s *dbselectv1.SequenceDetails) string {
	cycle := "NO CYCLE"
	if s.GetCycle() {
		cycle = "CYCLE"
	}
	return "CREATE SEQUENCE " + ident(s.GetSchema(), s.GetName()) + " AS " + s.GetDataType() +
		"\n    INCREMENT BY " + s.GetIncrement() +
		"\n    MINVALUE " + s.GetMinValue() + " MAXVALUE " + s.GetMaxValue() +
		"\n    START WITH " + s.GetStartValue() +
		"\n    CACHE " + s.GetCache() + " " + cycle + ";\n"
}

// sequenceWords are PostgreSQL's: no NO CACHE, whose least cache is 1.
var sequenceWords = engine.SequenceWords{
	NoMin:   "NO MINVALUE",
	NoMax:   "NO MAXVALUE",
	NoCache: "CACHE 1",
	NoCycle: "NO CYCLE",
	Restart: "RESTART WITH",
}

func (d *PostgreSQL) PlanSequence(_ context.Context, schema, name string, change *dbselectv1.SequenceChange) ([]engine.Statement, error) {
	clauses, err := engine.SequenceClauses(change, sequenceWords)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("ALTER SEQUENCE " + ident(schema, name) + " " + strings.Join(clauses, " "))}, nil
}

func (d *PostgreSQL) PlanCreateView(schema string, view *dbselectv1.NewView) ([]engine.Statement, error) {
	with, err := withOptions(view.GetOptions())
	if err != nil {
		return nil, fmt.Errorf("view %s: %w", view.GetName(), err)
	}
	return []engine.Statement{engine.DDL("CREATE VIEW " + ident(schema, view.GetName()) + dialect.ViewColumns(view.GetColumns()) + with + " AS\n" + view.GetQuery())}, nil
}

func (d *PostgreSQL) PlanDropView(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP VIEW " + ident(schema, name))}, nil
}

func (d *PostgreSQL) PlanCreateSequence(schema, name string, s *dbselectv1.SequenceDetails) ([]engine.Statement, error) {
	st, err := engine.CreateSequence(ident(schema, name), s, sequenceWords, true)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *PostgreSQL) PlanDropSequence(schema, name string) ([]engine.Statement, error) {
	// A sequence that a dropped column owned is gone with it.
	return []engine.Statement{engine.DDL("DROP SEQUENCE IF EXISTS " + ident(schema, name))}, nil
}
