package sqlserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqldb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

var (
	_ engine.CommentAlterer  = (*DB)(nil)
	_ engine.ViewAlterer     = (*DB)(nil)
	_ engine.TriggerAlterer  = (*DB)(nil)
	_ engine.TriggerDisabler = (*DB)(nil)
	_ engine.SequenceAlterer = (*DB)(nil)
	_ engine.ViewCreator     = (*DB)(nil)
	_ engine.SequenceCreator = (*DB)(nil)
)

func (*DB) AltersComments()   {}
func (*DB) AltersViews()      {}
func (*DB) AltersTriggers()   {}
func (*DB) DisablesTriggers() {}

// viewQuery is a view's query: its definition's text after the AS that ends the view's name, columns, and
// options.
func viewQuery(definition string) string {
	_, query, found := sqlsplit.CutWord(definition, sqlsplit.TSQL, "AS")
	if !found {
		return ""
	}
	return strings.TrimSpace(query)
}

// viewIndexes are the statements that make a view's indexes again as they were, which ALTER VIEW drops: the clustered one
// first, which the others need, then the statistics made by hand, where the new query has their columns. The clustered
// index is turned off last, which turns the others off.
func (d *DB) viewIndexes(ctx context.Context, schema, name string) ([]string, error) {
	if _, _, made := engine.Planned(ctx, schema, name); made {
		return nil, nil
	}
	r := d.plan.Relation(name)
	if d.plan == nil {
		var err error
		if r, err = d.Relation(ctx, schema, name); err != nil {
			return nil, err
		}
	}
	var out, off []string
	clustered := false
	for _, i := range r.GetIndexes() {
		if !engine.Remains(ctx, name, i.GetName()) {
			continue
		}
		if d.plan != nil {
			if err := indexOnly(i); err != nil {
				return nil, err
			}
		}
		described, err := d.properties(ctx, schema, name, "INDEX", i.GetName(), i.GetName())
		if err != nil {
			return nil, err
		}
		create, turned := append([]string{withSettings(i.GetDefinition(), i.GetSettings(), nil)}, described...), []string{}
		if slices.Contains(i.GetSettings(), disabled) {
			turned = append(turned, turnOff(quote(schema, name), i.GetName()))
		}
		if i.GetMethod() == "clustered" {
			clustered, out, off = true, append(create, out...), append(off, turned...)
			continue
		}
		out, off = append(out, create...), append(turned, off...)
	}
	// Only a view with a clustered index has statistics.
	if !clustered || d.plan != nil {
		return append(out, off...), nil
	}
	kept, err := d.viewStatistics(ctx, schema, name)
	return append(append(out, kept...), off...), err
}

const viewStatisticsSQL = `
SELECT s.name, s.no_recompute, c.name
FROM sys.stats s
JOIN sys.stats_columns sc ON sc.object_id = s.object_id AND sc.stats_id = s.stats_id
JOIN sys.columns c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
WHERE s.object_id = OBJECT_ID(@p1) AND s.user_created = 1
ORDER BY s.stats_id, sc.stats_column_id`

func (d *DB) viewStatistics(ctx context.Context, schema, name string) ([]string, error) {
	type made struct {
		name    string
		options string
		columns []string
	}
	all, err := again(func() ([]made, error) {
		var out []made
		err := sqldb.Each(ctx, d.db, viewStatisticsSQL, []any{quote(schema, name)}, func(rows *sql.Rows) error {
			var of, column string
			var still bool
			if err := rows.Scan(&of, &still, &column); err != nil {
				return err
			}
			if len(out) == 0 || out[len(out)-1].name != of {
				out = append(out, made{name: of})
			}
			last := &out[len(out)-1]
			if last.columns = append(last.columns, column); still {
				last.options = " WITH NORECOMPUTE"
			}
			return nil
		})
		return out, err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read the view's statistics: %w", err)
	}
	rel := quote(schema, name)
	var out []string
	for _, s := range all {
		columns, there := make([]string, len(s.columns)), make([]string, len(s.columns))
		for i, c := range s.columns {
			columns[i], there[i] = quote(c), "COL_LENGTH("+nLiteral(rel)+", "+nLiteral(c)+") IS NOT NULL"
		}
		out = append(out, "IF "+strings.Join(there, " AND ")+"\n  CREATE STATISTICS "+quote(s.name)+" ON "+rel+" ("+strings.Join(columns, ", ")+")"+s.options)
	}
	return out, nil
}

// objects are the Alterer's hooks for comments, a view's query, and triggers.
func (d *DB) objects(ctx context.Context, a *engine.Alterer, schema, name string) {
	rel := a.Rel
	a.Syntax = sqlsplit.TSQL
	lookup := func() (string, string, error) {
		if _, view, ok := engine.Planned(ctx, schema, name); ok {
			if view {
				return "V", "", nil
			}
			return "U", "", nil
		}
		if r := d.plan.Relation(name); r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_VIEW {
			return "V", d.plan.Source(name).GetDefinition(), nil
		} else if r != nil {
			return "U", "", nil
		}
		var objectType, definition string
		err := d.row(ctx, "SELECT RTRIM(type), COALESCE(OBJECT_DEFINITION(object_id), '') FROM sys.objects WHERE object_id = OBJECT_ID(@p1)", rel).Scan(&objectType, &definition)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
		}
		return objectType, definition, err
	}
	a.Comment = func(column, comment string) ([]string, error) {
		objectType, _, err := lookup()
		if err != nil {
			return nil, err
		}
		return []string{description(rel, schema, name, objectType == "V", column, comment)}, nil
	}
	a.ViewQuery = func(query string, kept *dbselectv1.ViewHead) ([]string, error) {
		objectType, definition, err := lookup()
		if err != nil {
			return nil, err
		}
		if objectType != "V" {
			return nil, errors.New("only a view's query can be replaced")
		}
		indexes, err := d.viewIndexes(ctx, schema, name)
		if err != nil {
			return nil, err
		}
		if d.plan != nil || kept != nil {
			if kept == nil {
				columns, options := viewParts(definition)
				kept = dbselectv1.ViewHead_builder{Columns: columns, Options: new(options)}.Build()
			}
			head, err := viewHead(kept.GetColumns(), kept.GetOptions())
			if err != nil {
				return nil, err
			}
			m, err := d.module(ctx, schema, name)
			return append(m.made("ALTER VIEW "+rel+head+" AS\n"+strings.TrimRight(strings.TrimSpace(query), ";")), indexes...), err
		}
		head, _, found := sqlsplit.CutWord(definition, sqlsplit.TSQL, "AS")
		if !found {
			return nil, errors.New("the view's definition has no AS")
		}
		// ALTER VIEW keeps the view's permissions, and its header names its columns and options.
		if words := sqlsplit.Words(head, sqlsplit.TSQL, 3); len(words) < 3 || !strings.EqualFold(words[1], "OR") || !strings.EqualFold(words[2], "ALTER") {
			before, after, _ := sqlsplit.CutWord(head, sqlsplit.TSQL, "CREATE")
			head = before + "ALTER" + after
		}
		// A view that was renamed has its old name there, and one without a schema is whichever this login finds.
		if before, after, ok := sqlsplit.CutWord(head, sqlsplit.TSQL, "VIEW"); ok {
			_, rest := sqlsplit.CutName(after, sqlsplit.TSQL)
			head = before + "VIEW " + rel + rest
		}
		m, err := d.module(ctx, schema, name)
		return append(m.made(strings.TrimSpace(head)+" AS\n"+strings.TrimRight(strings.TrimSpace(query), ";")), indexes...), err
	}
	a.DropTrigger = func(trigger string) string { return "DROP TRIGGER " + quote(schema, trigger) }
	a.EnableTrigger = func(trigger string, enabled bool) string {
		verb := "DISABLE"
		if enabled {
			verb = "ENABLE"
		}
		return verb + " TRIGGER " + quote(schema, trigger) + " ON " + rel
	}
	d.keepTriggers(ctx, a, schema, name)
}

// description sets or drops the MS_Description extended property of a table, a view, or a column of either,
// which is what SQL Server's tools show as its comment.
func description(rel, schema, name string, view bool, column, comment string) string {
	level1 := "TABLE"
	if view {
		level1 = "VIEW"
	}
	levels := "@level0type = N'SCHEMA', @level0name = " + nLiteral(schema) + ", @level1type = N'" + level1 + "', @level1name = " + nLiteral(name)
	minor := "0"
	if column != "" {
		levels += ", @level2type = N'COLUMN', @level2name = " + nLiteral(column)
		minor = "COLUMNPROPERTY(OBJECT_ID(" + nLiteral(rel) + "), " + nLiteral(column) + ", 'ColumnId')"
	}
	exists := "IF EXISTS (SELECT 1 FROM sys.extended_properties WHERE class = 1 AND major_id = OBJECT_ID(" + nLiteral(rel) + ") AND minor_id = " + minor + " AND name = N'MS_Description')"
	if comment == "" {
		return exists + "\n  EXEC sys.sp_dropextendedproperty @name = N'MS_Description', " + levels
	}
	value := "@value = " + nLiteral(comment) + ", "
	return exists + "\n  EXEC sys.sp_updateextendedproperty @name = N'MS_Description', " + value + levels +
		"\nELSE\n  EXEC sys.sp_addextendedproperty @name = N'MS_Description', " + value + levels
}

const sequenceSQL = `
SELECT TYPE_NAME(s.user_type_id), CAST(s.start_value AS NVARCHAR(40)), CAST(s.increment AS NVARCHAR(40)),
       CAST(s.minimum_value AS NVARCHAR(40)), CAST(s.maximum_value AS NVARCHAR(40)), s.is_cached,
       COALESCE(CAST(s.cache_size AS NVARCHAR(40)), ''), s.is_cycling, COALESCE(CAST(s.last_used_value AS NVARCHAR(40)), '')
FROM sys.sequences s
WHERE s.object_id = OBJECT_ID(@p1)`

func (d *DB) Sequence(ctx context.Context, schema, name string) (*dbselectv1.SequenceDetails, error) {
	var dataType, start, increment, minValue, maxValue, cache, last string
	var cached, cycle bool
	err := d.row(ctx, sequenceSQL, quote(schema, name)).Scan(&dataType, &start, &increment, &minValue, &maxValue, &cached, &cache, &cycle, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrSequenceNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the sequence: %w", err)
	}
	// A cache of no size given is one the server sizes itself.
	cacheClause := "NO CACHE"
	switch {
	case !cached:
		cache = ""
	case cache == "":
		cache, cacheClause = "default", "CACHE"
	default:
		cacheClause = "CACHE " + cache
	}
	cycleClause := "NO CYCLE"
	if cycle {
		cycleClause = "CYCLE"
	}
	return dbselectv1.SequenceDetails_builder{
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
		Definition: proto.String("CREATE SEQUENCE " + quote(schema, name) + " AS " + dataType +
			"\n    START WITH " + start + " INCREMENT BY " + increment +
			"\n    MINVALUE " + minValue + " MAXVALUE " + maxValue +
			"\n    " + cacheClause + " " + cycleClause + ";\n"),
	}.Build(), nil
}

func (d *DB) PlanSequence(_ context.Context, schema, name string, change *dbselectv1.SequenceChange) ([]engine.Statement, error) {
	clauses, err := engine.SequenceClauses(change, engine.SequenceWordsSQL)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{engine.DDL("ALTER SEQUENCE " + quote(schema, name) + " " + strings.Join(clauses, " "))}, nil
}

func (d *DB) PlanCreateView(schema string, view *dbselectv1.NewView) ([]engine.Statement, error) {
	head, err := viewHead(view.GetColumns(), view.GetOptions())
	if err != nil {
		return nil, fmt.Errorf("view %s: %w", view.GetName(), err)
	}
	return []engine.Statement{engine.DDL("CREATE VIEW " + quote(schema, view.GetName()) + head + " AS\n" + view.GetQuery())}, nil
}

func (d *DB) PlanDropView(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP VIEW " + quote(schema, name))}, nil
}

func (d *DB) PlanCreateSequence(schema, name string, s *dbselectv1.SequenceDetails) ([]engine.Statement, error) {
	st, err := engine.CreateSequence(quote(schema, name), s, engine.SequenceWordsSQL, true)
	if err != nil {
		return nil, err
	}
	return []engine.Statement{st}, nil
}

func (d *DB) PlanDropSequence(schema, name string) ([]engine.Statement, error) {
	return []engine.Statement{engine.DDL("DROP SEQUENCE " + quote(schema, name))}, nil
}
