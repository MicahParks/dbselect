package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

var _ engine.ImpactAssessor = (*DB)(nil)

const (
	blocksWrites = dbselectv1.Blocking_BLOCKING_WRITES
	blocksAll    = dbselectv1.Blocking_BLOCKING_READS_AND_WRITES

	scans    = dbselectv1.TableWork_TABLE_WORK_SCAN
	indexes  = dbselectv1.TableWork_TABLE_WORK_INDEX
	rewrites = dbselectv1.TableWork_TABLE_WORK_REWRITE

	wholeFile = "the whole file"
)

const impactSQL = `
SELECT m.type, m.sql LIKE 'CREATE VIRTUAL%', (SELECT journal_mode FROM pragma_journal_mode),
       (SELECT page_count FROM pragma_page_count('main')) * (SELECT page_size FROM pragma_page_size('main'))
FROM main.sqlite_master m WHERE m.name = ?1 COLLATE NOCASE AND m.type IN ('table', 'view')`

// plainType is a column's type with no constraint after it, each of which is checked against the rows.
var plainType = regexp.MustCompile(`(?i)^(?:|int|integer|tinyint|smallint|mediumint|bigint|text|clob|blob|any|real|double|double precision|float|numeric|decimal` +
	`|boolean|date|datetime|time|timestamp|json|uuid|char|varchar|nchar|nvarchar)(?: ?\(\d+(?:, ?\d+)?\))?$`)

// Assess judges by rules TestImpact measures: the pages each change read and wrote, and whether another connection
// read and wrote meanwhile. SQLite keeps no table's size, and counting one reads it whole, so the file's stands in.
func (d *DB) Assess(ctx context.Context, schema, name string, changes []*dbselectv1.TableChange) (*dbselectv1.TableImpact, error) {
	if _, err := relation(schema, name); err != nil {
		return nil, err
	}
	var kind, journal string
	var virtual bool
	var size int64
	err := d.db.QueryRowContext(ctx, impactSQL, name).Scan(&kind, &virtual, &journal, &size)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the file's size: %w", err)
	}
	out := dbselectv1.TableImpact_builder{Schema: proto.String(schema), Name: proto.String(name), FileSizeBytes: proto.Uint64(uint64(size))}.Build()
	works := func(work dbselectv1.TableWork, reason string) *dbselectv1.ChangeImpact {
		if strings.EqualFold(journal, "wal") {
			return engine.Known(blocksWrites, work, wholeFile, reason+" SQLite locks the whole file for a write, and in WAL mode reads go on.")
		}
		return engine.Gentler(engine.Known(blocksAll, work, wholeFile, reason+" SQLite locks the whole file for a write, and outside WAL mode for reads as well once the change is larger than its cache."),
			"In WAL mode reads go on meanwhile. The file keeps the mode, and every program that opens it must be on the same machine.",
			"PRAGMA journal_mode = WAL;")
	}
	for _, c := range changes {
		out.SetChanges(append(out.GetChanges(), judge(c, virtual, works)))
	}
	return out, nil
}

func judge(c *dbselectv1.TableChange, virtual bool, works func(dbselectv1.TableWork, string) *dbselectv1.ChangeImpact) *dbselectv1.ChangeImpact {
	if virtual {
		return engine.NotKnown("The table is a virtual one, and what a change to it does is its module's to say.")
	}
	if c == nil {
		return works(scans, "It reads the whole table to free its pages.")
	}
	switch c.WhichChange() {
	case dbselectv1.TableChange_AddColumn_case:
		column := c.GetAddColumn()
		value := strings.TrimSpace(column.GetDefaultValue())
		if !plainType.MatchString(strings.TrimSpace(column.GetDataType())) || value != "" && !engine.Constant(value) || value == "" && !column.GetNullable() {
			return engine.NotKnown("dbSelect has no rule for a column of this type, or with this default. SQLite adds one to a table with rows only where its default is a constant.")
		}
		return engine.Instant(blocksWrites, wholeFile)
	case dbselectv1.TableChange_DropColumn_case:
		return works(rewrites, "It takes the column out of every row.")
	case dbselectv1.TableChange_AlterColumn_case, dbselectv1.TableChange_AddConstraint_case, dbselectv1.TableChange_DropConstraint_case:
		return works(rewrites, "SQLite changes this only by making the table again and copying every row.")
	case dbselectv1.TableChange_AddIndex_case:
		return works(indexes, "It reads every row to build the index.")
	case dbselectv1.TableChange_DropIndex_case:
		return works(scans, "It reads the whole index to free its pages.")
	case dbselectv1.TableChange_RenameColumn_case, dbselectv1.TableChange_RenameTable_case,
		dbselectv1.TableChange_SetViewQuery_case, dbselectv1.TableChange_AddTrigger_case, dbselectv1.TableChange_ReplaceTrigger_case, dbselectv1.TableChange_DropTrigger_case:
		return engine.Instant(blocksWrites, wholeFile)
	}
	return engine.NotKnown("dbSelect has no rule for this change.")
}
