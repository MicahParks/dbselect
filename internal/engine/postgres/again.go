package postgres

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// triggerNowSQL is what the trigger $3 of a relation has that its definition does not say, and then each partition's copy
// of it.
const triggerNowSQL = `
WITH RECURSIVE tree (oid, depth) AS (
  SELECT t.oid, 0
  FROM pg_catalog.pg_trigger t
  JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
  JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = $1 AND c.relname = $2 AND t.tgname = $3 AND NOT t.tgisinternal
  UNION ALL SELECT t.oid, tree.depth + 1 FROM tree JOIN pg_catalog.pg_trigger t ON t.tgparentid = tree.oid)
SELECT n.nspname, c.relname, t.tgenabled::text, COALESCE(pg_catalog.obj_description(t.oid, 'pg_trigger'), ''),
       COALESCE(pg_catalog.obj_description(t.tgconstraint, 'pg_constraint'), ''),
       ARRAY(SELECT e.extname::text FROM pg_catalog.pg_depend d JOIN pg_catalog.pg_extension e ON e.oid = d.refobjid
             WHERE d.classid = 'pg_catalog.pg_trigger'::regclass AND d.objid = t.oid AND d.refclassid = 'pg_catalog.pg_extension'::regclass AND d.deptype = 'x' ORDER BY 1)
FROM tree
JOIN pg_catalog.pg_trigger t ON t.oid = tree.oid
JOIN pg_catalog.pg_class c ON c.oid = t.tgrelid
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
ORDER BY tree.depth, 1, 2`

// triggerNow is a trigger, or a partition's copy of it, by what its definition does not say.
type triggerNow struct {
	schema, table string
	// fires is tgenabled.
	fires      string
	comment    string
	constraint string
	extensions []string
}

var firing = map[string]string{"O": "ENABLE", "A": "ENABLE ALWAYS", "R": "ENABLE REPLICA", "D": "DISABLE"}

// partNowSQL is what the key, check, foreign key, or index $3 of a table has that no statement which makes one says.
const partNowSQL = `
WITH parts AS (
  SELECT i.indisclustered, i.indisreplident, pg_catalog.format('%I.%I', pn.nspname, pc.relname) AS rel
  FROM pg_catalog.pg_class x
  JOIN pg_catalog.pg_namespace n ON n.oid = x.relnamespace
  CROSS JOIN LATERAL pg_catalog.pg_partition_tree(x.oid) t
  JOIN pg_catalog.pg_index i ON i.indexrelid = t.relid
  JOIN pg_catalog.pg_class pc ON pc.oid = i.indrelid
  JOIN pg_catalog.pg_namespace pn ON pn.oid = pc.relnamespace
  WHERE n.nspname = $1 AND x.relname = $3 AND x.relkind = 'I' AND t.level > 0)
SELECT COALESCE(pg_catalog.obj_description(con.oid, 'pg_constraint'), ''), COALESCE(pg_catalog.obj_description(x.oid, 'pg_class'), ''),
       COALESCE(x.indisclustered, false), COALESCE(x.indisreplident, false), COALESCE(x.spcname::text, ''),
       CASE WHEN con.oid IS NOT NULL THEN COALESCE(x.options, '') ELSE '' END,
       ARRAY(SELECT p.rel FROM parts p WHERE p.indisclustered ORDER BY 1), ARRAY(SELECT p.rel FROM parts p WHERE p.indisreplident ORDER BY 1)
FROM pg_catalog.pg_class c
JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_catalog.pg_constraint con ON con.conrelid = c.oid AND con.conname = $3
LEFT JOIN (SELECT i.indrelid, x.oid, x.relname, i.indisclustered, i.indisreplident, s.spcname, pg_catalog.array_to_string(x.reloptions, ', ') AS options
           FROM pg_catalog.pg_index i
           JOIN pg_catalog.pg_class x ON x.oid = i.indexrelid
           LEFT JOIN pg_catalog.pg_tablespace s ON s.oid = x.reltablespace) x ON x.indrelid = c.oid AND x.relname = $3
WHERE n.nspname = $1 AND c.relname = $2`

type partNow struct {
	constraint, index     string
	clustered, replicates bool
	tablespace, options   string
	// clusteredIn and replicatesIn are the partitions whose own copy of the index has it, by their quoted names.
	clusteredIn, replicatesIn []string
}

// keyEnd is where a key's index takes its options and its tablespace: before what the key says last.
var keyEnd = regexp.MustCompile(` (?:DEFERRABLE|INITIALLY DEFERRED|NOT VALID|NOT ENFORCED)|$`)

// again has each trigger, key, check, and index that the statements make be all that the one of the table whose place it
// takes is. A key or an index takes that of one of its own name.
func (d *DB) again(ctx context.Context, schema, table string, changes []*dbselectv1.TableChange, stmts []engine.Statement) ([]engine.Statement, error) {
	if d.cockroach || d.plan != nil {
		return stmts, nil
	}
	after := map[int][]string{}
	for i, c := range changes {
		switch {
		case c.HasReplaceTrigger(), c.HasAddTrigger():
			was, definition := c.GetReplaceTrigger().GetName(), c.GetReplaceTrigger().GetDefinition()+c.GetAddTrigger()
			name := triggerName(definition)
			if was == "" {
				was = name
			}
			trees, err := d.triggerNow(ctx, schema, table, was)
			if err != nil {
				return nil, err
			}
			last, enabled := i, (*bool)(nil)
			for j := i + 1; j < len(changes); j++ {
				if set := changes[j].GetSetTriggerEnabled(); changes[j].HasSetTriggerEnabled() && (set.GetName() == was || set.GetName() == name) {
					last, enabled = j, new(set.GetEnabled())
				}
			}
			more := triggerAgain(ident(schema, table), name, trees, enabled, eachRow(definition))
			if name == "" && len(more) > 0 {
				return nil, fmt.Errorf("the trigger %s has a comment or a setting to keep, and the new statement's name for it can't be read: write the name as it is, or in double quotes", was)
			}
			after[last] = append(after[last], more...)
		case c.GetAddConstraint().GetName() != "", c.HasAddIndex():
			name := c.GetAddConstraint().GetName()
			if c.HasAddIndex() {
				name = engine.AddedIndexName(table, c.GetAddIndex())
			}
			was, err := d.partNow(ctx, schema, table, name)
			if err != nil {
				return nil, err
			}
			indexed := c.HasAddIndex()
			switch c.GetAddConstraint().GetKind() {
			case dbselectv1.ConstraintKind_CONSTRAINT_KIND_PRIMARY_KEY, dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
				indexed = true
			}
			if indexed {
				for j, st := range stmts {
					if st.Change == i {
						stmts[j] = engine.DDL(was.placed(st.SQL, c.HasAddIndex()))
						stmts[j].Change = i
					}
				}
			}
			after[i] = append(after[i], was.again(schema, table, name, c.HasAddConstraint(), indexed)...)
		}
	}
	var out []engine.Statement
	for i, st := range stmts {
		out = append(out, st)
		if i+1 < len(stmts) && stmts[i+1].Change == st.Change {
			continue
		}
		for _, sql := range after[st.Change] {
			made := engine.DDL(sql)
			made.Change = st.Change
			out = append(out, made)
		}
	}
	return out, nil
}

func (d *DB) triggerNow(ctx context.Context, schema, table, name string) ([]triggerNow, error) {
	if name == "" {
		return nil, nil
	}
	rows, err := d.pool.Query(ctx, triggerNowSQL, schema, table, name)
	if err != nil {
		return nil, fmt.Errorf("failed to read the trigger %s: %w", name, err)
	}
	defer rows.Close()
	var out []triggerNow
	for rows.Next() {
		var t triggerNow
		if err := rows.Scan(&t.schema, &t.table, &t.fires, &t.comment, &t.constraint, &t.extensions); err != nil {
			return nil, fmt.Errorf("failed to read the trigger %s: %w", name, err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// triggerAgain gives the trigger name, which was just made, what the one it takes the place of has, itself first and then
// its partitions' copies. enabled is what a later change says of it: one that says nothing leaves a trigger on, as it was
// made. A partition has a copy of a trigger only where it runs for each row.
func triggerAgain(rel, name string, was []triggerNow, enabled *bool, eachRow bool) []string {
	var out []string
	now := "O"
	for i, t := range was {
		on, only := rel, ""
		if i > 0 {
			if !eachRow {
				break
			}
			on, only = ident(t.schema, t.table), "ONLY "
		}
		switch {
		case i == 0 && enabled != nil:
			if !*enabled {
				now = "D"
			}
		case i == 0 && t.fires != "D":
			now = t.fires
		}
		// A partitioned table's own setting reaches every partition, so one that differed there is set after it.
		if i == 0 && enabled == nil && now != "O" || i > 0 && t.fires != was[0].fires && t.fires != now {
			out = append(out, "ALTER TABLE "+only+on+" "+firing[t.fires]+" TRIGGER "+ident(name))
		}
		for _, extension := range t.extensions {
			out = append(out, "ALTER TRIGGER "+ident(name)+" ON "+on+" DEPENDS ON EXTENSION "+ident(extension))
		}
		if t.comment != "" {
			out = append(out, "COMMENT ON TRIGGER "+ident(name)+" ON "+on+" IS "+literal(t.comment))
		}
		if t.constraint != "" {
			out = append(out, "COMMENT ON CONSTRAINT "+ident(name)+" ON "+on+" IS "+literal(t.constraint))
		}
	}
	return out
}

func (d *DB) partNow(ctx context.Context, schema, table, name string) (partNow, error) {
	var p partNow
	err := d.pool.QueryRow(ctx, partNowSQL, schema, table, name).Scan(&p.constraint, &p.index, &p.clustered, &p.replicates, &p.tablespace, &p.options, &p.clusteredIn, &p.replicatesIn)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return p, fmt.Errorf("failed to read what %s has: %w", name, err)
	}
	return p, nil
}

// placed is the statement that makes a key or an index, in the tablespace the old one is in. An index's options are the
// statement's own.
func (p partNow) placed(sql string, index bool) string {
	var clauses string
	if !index && storage.MatchString(p.options) {
		clauses = " WITH (" + p.options + ")"
	}
	switch {
	case p.tablespace == "":
	case index:
		clauses += " TABLESPACE " + ident(p.tablespace)
	default:
		clauses += " USING INDEX TABLESPACE " + ident(p.tablespace)
	}
	at := len(sql)
	if !index {
		at = keyEnd.FindStringIndex(masked(sql))[0]
	}
	return sql[:at] + clauses + sql[at:]
}

func (p partNow) again(schema, table, name string, constraint, indexed bool) []string {
	rel := ident(schema, table)
	var out []string
	if indexed && p.clustered {
		out = append(out, "ALTER TABLE "+rel+" CLUSTER ON "+ident(name))
	}
	if indexed && p.replicates {
		out = append(out, "ALTER TABLE "+rel+" REPLICA IDENTITY USING INDEX "+ident(name))
	}
	if indexed && len(p.clusteredIn) > 0 {
		out = append(out, inPartitions(ident(schema, name), "CLUSTER ON", p.clusteredIn))
	}
	if indexed && len(p.replicatesIn) > 0 {
		out = append(out, inPartitions(ident(schema, name), "REPLICA IDENTITY USING INDEX", p.replicatesIn))
	}
	if constraint && p.constraint != "" {
		out = append(out, "COMMENT ON CONSTRAINT "+ident(name)+" ON "+rel+" IS "+literal(p.constraint))
	}
	if indexed && p.index != "" {
		out = append(out, "COMMENT ON INDEX "+ident(schema, name)+" IS "+literal(p.index))
	}
	return out
}

// inPartitions has each partition go by its own copy of a partitioned table's index, which PostgreSQL names as it makes it.
func inPartitions(index, by string, partitions []string) string {
	names := make([]string, len(partitions))
	for i, p := range partitions {
		names[i] = literal(p)
	}
	body := `
DECLARE
  change pg_catalog.text;
BEGIN
  FOR change IN
    SELECT pg_catalog.format('ALTER TABLE %s ` + by + ` %I', i.indrelid::pg_catalog.regclass, x.relname)
    FROM pg_catalog.pg_partition_tree(` + literal(index) + `::pg_catalog.regclass) t
    JOIN pg_catalog.pg_index i ON i.indexrelid OPERATOR(pg_catalog.=) t.relid
    JOIN pg_catalog.pg_class x ON x.oid OPERATOR(pg_catalog.=) i.indexrelid
    WHERE i.indrelid OPERATOR(pg_catalog.=) ANY (ARRAY[` + strings.Join(names, ", ") + `]::pg_catalog.regclass[])
  LOOP
    EXECUTE change;
  END LOOP;
END
`
	// A partition may be named as the quotes are.
	quotes := "$again$"
	for strings.Contains(body, quotes) {
		quotes = "$a" + quotes[1:]
	}
	return "DO " + quotes + body + quotes
}

// triggerName is the name a trigger's statement gives it, empty where it is not read: U&"\0061".
func triggerName(definition string) string {
	_, after, _ := sqlsplit.CutWord(definition, sqlsplit.PostgreSQL, "TRIGGER")
	parts, rest := sqlsplit.CutName(after, sqlsplit.PostgreSQL)
	if len(parts) != 1 || strings.HasPrefix(rest, "&") {
		return ""
	}
	if parts[0].Quoted {
		return parts[0].Text
	}
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, parts[0].Text)
}

// eachRow reports a trigger that runs for each row: FOR EACH ROW, or FOR ROW.
func eachRow(definition string) bool {
	words := sqlsplit.Words(strings.ToUpper(definition), sqlsplit.PostgreSQL, len(definition))
	for i, word := range words {
		if rest := words[i+1:]; word == "FOR" && (len(rest) > 0 && rest[0] == "ROW" || len(rest) > 1 && rest[0] == "EACH" && rest[1] == "ROW") {
			return true
		}
	}
	return false
}
