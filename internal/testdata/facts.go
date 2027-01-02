package testdata

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/datacompare"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	readers = 4
	// countedRows is the planner's estimate past which a table's rows are not counted.
	countedRows = 5_000_000
	// mostParents is how many of a table's rows a foreign key picks from.
	mostParents = 100_000
	// mostKept is how many values of a unique key a fill keeps apart from those there, and plannedKept a plan.
	mostKept    = 10_000_000
	plannedKept = 100_000
	// mostPicked is how many values a column of another table is picked from.
	mostPicked = 10_000
)

// Facts are what a schema's catalog and its rows say to a plan. They hold what one plan read for the next.
type Facts struct {
	DB     engine.Filler
	Schema string

	rules   engine.FillRules
	tables  []*tableFacts
	outside map[[2]string]*tableFacts
	seen    *seen
}

type tableFacts struct {
	schema, name string
	rel          *dbselectv1.RelationDetails
	data         engine.DataTable
	types        []engine.ColumnType
	// known is false for a column whose type the app writes no value of.
	known []bool
	// uniques are the columns of each unique key, the shortest first.
	uniques [][]string
	checks  []check
	refusal string
	// owned are the columns a sequence of their own numbers, and called those whose default calls one that is not.
	owned, called map[string]bool
}

type check struct {
	text  string
	rules []convert.Rule
	read  bool
}

func (t *tableFacts) column(name string) int {
	return slices.IndexFunc(t.data.Columns, func(c engine.DataColumn) bool { return c.Name == name })
}

// uniqueIn reports a unique key all of whose columns are among those given.
func (t *tableFacts) uniqueIn(columns []string) bool {
	return slices.ContainsFunc(t.uniques, func(key []string) bool {
		return !slices.ContainsFunc(key, func(c string) bool { return !slices.Contains(columns, c) })
	})
}

// Read reads a schema's catalog.
func Read(ctx context.Context, db engine.Filler, schema string) (*Facts, error) {
	if schema == "" {
		return nil, planError("test data needs a schema")
	}
	f := &Facts{DB: db, Schema: schema, outside: map[[2]string]*tableFacts{}, seen: &seen{}}
	var snapshot *engine.SchemaSnapshot
	g, gctx := crash.WithContext(ctx)
	g.Go(func() (err error) {
		snapshot, err = engine.ReadSchema(gctx, db, schema)
		return err
	})
	g.Go(func() (err error) {
		f.rules, err = db.FillRules(gctx, schema)
		return err
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	partitions, err := engine.PartitionsOf(ctx, db, schema)
	if err != nil {
		return nil, err
	}
	for _, r := range snapshot.Relations {
		table := r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_TABLE || r.GetKind() == dbselectv1.RelationKind_RELATION_KIND_PARTITIONED_TABLE
		if _, part := partitions[r.GetName()]; table && !part {
			f.tables = append(f.tables, &tableFacts{schema: schema, name: r.GetName(), rel: r})
		}
	}
	g, gctx = crash.WithContext(ctx)
	g.SetLimit(readers)
	for _, t := range f.tables {
		g.Go(func() error { return f.read(gctx, t, snapshot.Sequences) })
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for _, t := range f.tables {
		for _, fk := range t.data.ForeignKeys {
			at := [2]string{fk.RefSchema, fk.RefTable}
			if f.table(at[0], at[1]) != nil {
				continue
			}
			out := &tableFacts{schema: at[0], name: at[1]}
			f.outside[at] = out
			if err := f.read(ctx, out, nil); err != nil {
				out.refusal = "it could not be read: " + err.Error()
			}
		}
	}
	return f, nil
}

func (f *Facts) table(schema, name string) *tableFacts {
	if schema == f.Schema || schema == "" {
		if i := slices.IndexFunc(f.tables, func(t *tableFacts) bool { return t.name == name }); i >= 0 {
			return f.tables[i]
		}
	}
	return f.outside[[2]string{schema, name}]
}

// jsonChecks are the checks that a text is JSON: MariaDB puts the first on every column of its JSON type.
var jsonChecks = []*regexp.Regexp{
	regexp.MustCompile("(?i)^json_valid\\([`\"]?(\\w+)[`\"]?\\)$"),
	regexp.MustCompile(`(?i)^isjson\(\[?(\w+)\]?\) *(?:> *\(?0\)?|= *\(?1\)?)$`),
	regexp.MustCompile(`(?i)^"?(\w+)"? +is +json(?: +strict)?$`),
}

// jsonOf is the column a check says holds JSON, or empty.
func jsonOf(check string) string {
	for strings.HasPrefix(check, "(") && strings.HasSuffix(check, ")") {
		check = strings.TrimSpace(check[1 : len(check)-1])
	}
	for _, is := range jsonChecks {
		if m := is.FindStringSubmatch(check); m != nil {
			return m[1]
		}
	}
	return ""
}

var sequenceCall = regexp.MustCompile(`(?i)nextval|next value for`)

func (f *Facts) read(ctx context.Context, t *tableFacts, sequences []*dbselectv1.SequenceDetails) error {
	var err error
	if t.data, err = f.DB.DataTable(ctx, t.schema, t.name); err != nil {
		return fmt.Errorf("failed to read %s.%s: %w", t.schema, t.name, err)
	}
	if t.rel == nil {
		if t.rel, err = f.DB.Relation(ctx, t.schema, t.name); err != nil {
			return fmt.Errorf("failed to read %s.%s: %w", t.schema, t.name, err)
		}
	}
	t.owned, t.called = map[string]bool{}, map[string]bool{}
	names := make([]string, len(t.data.Columns))
	for i, c := range t.data.Columns {
		names[i] = c.Name
		d := t.rel.GetColumns()[i]
		declared := d.GetDataType()
		if c.Base != "" {
			declared = c.Base
		}
		ct, _, known := f.DB.ColumnType(declared)
		if labels := d.GetEnumLabels(); len(labels) > 0 {
			if !known || ct.Kind != engine.KindText {
				ct = engine.ColumnType{Kind: engine.KindText}
			}
			ct.Labels, known = labels, true
		}
		t.types, t.known = append(t.types, ct), append(t.known, known)
		path := strings.Join([]string{t.schema, t.name, c.Name}, ".")
		owned := slices.ContainsFunc(sequences, func(s *dbselectv1.SequenceDetails) bool { return s.GetOwnedBy() == path })
		switch {
		case owned || c.Identity:
			t.owned[c.Name] = true
		case sequenceCall.MatchString(d.GetDefaultValue()):
			t.called[c.Name] = true
		}
	}
	add := func(columns []string) {
		if len(columns) > 0 && !slices.ContainsFunc(t.uniques, func(have []string) bool { return slices.Equal(have, columns) }) {
			t.uniques = append(t.uniques, columns)
		}
	}
	add(t.rel.GetPrimaryKey())
	e := f.DB.Info().Engine
	for _, c := range t.rel.GetConstraints() {
		switch c.GetKind() {
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_UNIQUE:
			add(c.GetColumns())
		case dbselectv1.ConstraintKind_CONSTRAINT_KIND_CHECK:
			text := engine.CheckCondition(c)
			rules, ok := convert.Rules(e, text, names)
			t.checks = append(t.checks, check{text: text, rules: rules, read: ok})
		}
	}
	for _, i := range t.rel.GetIndexes() {
		if !i.GetUnique() {
			continue
		}
		// An index of an expression, or of some rows alone, is kept by values that are unique whole.
		var columns []string
		for _, part := range i.GetColumns() {
			for _, name := range names {
				if (part == name || slices.Contains(identifiers(part), name)) && !slices.Contains(columns, name) {
					columns = append(columns, name)
				}
			}
		}
		add(columns)
	}
	slices.SortStableFunc(t.uniques, func(a, b []string) int { return len(a) - len(b) })
	switch {
	case strings.Contains(t.data.NoSync, "holds no transaction"):
		t.refusal = strings.TrimSuffix(strings.TrimPrefix(t.data.NoSync, "its storage engine, "), ", holds no transaction, so a sync that stopped would keep part of its changes")
		t.refusal = fmt.Sprintf("%s is a %s table, which can't roll back, so a fill of it could not be all or nothing.", t.name, t.refusal)
	case t.data.NoInsert != "" && !slices.ContainsFunc(t.data.Columns, func(c engine.DataColumn) bool { return c.Identity && c.Fixed != "" }):
		t.refusal = t.data.NoInsert
	}
	return nil
}

func identifiers(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '$' })
}

// reader is a transaction's or a snapshot's.
type reader interface {
	ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func(values [][]byte) error) error
}

// seen are the answers of queries, by their text.
type seen struct {
	mu      sync.Mutex
	answers map[string]any
}

func (s *seen) get(key string) (any, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.answers[key]
	return v, ok
}

func (s *seen) put(key string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.answers == nil {
		s.answers = map[string]any{}
	}
	s.answers[key] = v
}

// look reads what the tables hold: their counts, their highest values, their keys, and what is unique in them.
type look struct {
	// open gives the reader, which a plan opens only once something is not known yet.
	open func(ctx context.Context) (reader, error)
	d    engine.DataDialect
	e    dbselectv1.Engine
	seen *seen
	kept uint64
}

func (l *look) read(ctx context.Context, sql string, columns []engine.DataColumn, row func(values [][]byte) error) error {
	r, err := l.open(ctx)
	if err != nil {
		return err
	}
	return r.ReadData(ctx, engine.DataStatement{SQL: sql}, columns, row)
}

func ask[T any](l *look, key string, read func() (T, error)) (T, error) {
	if v, ok := l.seen.get(key); ok {
		return v.(T), nil
	}
	v, err := read()
	if err == nil {
		l.seen.put(key, v)
	}
	return v, err
}

func (l *look) from(t *tableFacts) string { return l.d.Quote(t.schema, t.name) }

// count is how many rows a table holds, the planner's estimate where that is many.
func (l *look) count(ctx context.Context, t *tableFacts) (rows uint64, estimated bool, err error) {
	if t.data.Rows > countedRows {
		return uint64(t.data.Rows), true, nil
	}
	sql := "SELECT " + l.d.Func("COUNT") + "(*) FROM " + l.from(t)
	rows, err = ask(l, sql, func() (n uint64, err error) {
		err = l.read(ctx, sql, []engine.DataColumn{{}}, func(values [][]byte) (err error) {
			n, err = strconv.ParseUint(string(values[0]), 10, 64)
			return err
		})
		return n, err
	})
	if err != nil {
		return 0, false, fmt.Errorf("failed to count the rows of %s: %w", t.name, err)
	}
	return rows, false, nil
}

// highest is the greatest number a column holds, at places after the point.
func (l *look) highest(ctx context.Context, t *tableFacts, column string, places int) (int64, error) {
	c := t.data.Columns[t.column(column)]
	sql := "SELECT " + render(c.Read, l.d.Func("MAX")+"("+l.d.Quote(column)+")") + " FROM " + l.from(t)
	text, err := ask(l, sql, func() (out string, err error) {
		err = l.read(ctx, sql, []engine.DataColumn{c}, func(values [][]byte) error {
			out = string(values[0])
			return nil
		})
		return out, err
	})
	if err != nil {
		return 0, fmt.Errorf("failed to read the highest %s of %s: %w", column, t.name, err)
	}
	n, err := scaled(text, places)
	if err != nil {
		// No row, or a number too long to count on from.
		return 0, nil
	}
	return max(n, 0), nil
}

func render(with func(string) string, expr string) string {
	if with == nil {
		return expr
	}
	return with(expr)
}

// keys are the values of columns a foreign key may hold, or another column pick, from as many rows as most, spread
// over all of the table's.
func (l *look) keys(ctx context.Context, t *tableFacts, columns []string, most int) ([][][]byte, error) {
	rows, _, err := l.count(ctx, t)
	if err != nil || rows == 0 {
		return nil, err
	}
	picked, selected, order, filled := make([]engine.DataColumn, len(columns)), make([]string, len(columns)), make([]string, len(columns)), make([]string, len(columns))
	for i, name := range columns {
		at := t.column(name)
		if at < 0 {
			return nil, fmt.Errorf("%s has no column %s", t.name, name)
		}
		picked[i] = t.data.Columns[at]
		quoted := l.d.Quote(name)
		selected[i], order[i], filled[i] = render(picked[i].Read, quoted), render(picked[i].Order, quoted), quoted+" IS NOT NULL"
	}
	sql := "SELECT " + strings.Join(selected, ", ") + " FROM " + l.from(t) + " WHERE " + strings.Join(filled, " AND ") + " ORDER BY " + strings.Join(order, ", ")
	if step := rows/uint64(most) + 1; step > 1 {
		numbered := make([]string, len(columns))
		for i := range columns {
			numbered[i] = l.d.Quote(columns[i])
		}
		every := "n " + l.d.Op("", "%") + " " + strconv.FormatUint(step, 10) + " " + l.d.Op("", "=") + " 0"
		if l.e == dbselectv1.Engine_ENGINE_ORACLE {
			every = "MOD(n, " + strconv.FormatUint(step, 10) + ") = 0"
		}
		sql = "SELECT " + strings.Join(selected, ", ") + " FROM (SELECT " + strings.Join(numbered, ", ") + ", " + l.d.Func("ROW_NUMBER") + "() OVER (ORDER BY " +
			strings.Join(order, ", ") + ") AS n FROM " + l.from(t) + " WHERE " + strings.Join(filled, " AND ") + ") q WHERE " + every + " ORDER BY n"
	}
	out, err := ask(l, sql+"\x00"+strconv.Itoa(most), func() ([][][]byte, error) {
		var out [][][]byte
		err := l.read(ctx, sql, picked, func(values [][]byte) error {
			// Read to its end: a read that is stopped would end the fill's transaction.
			if len(out) >= most {
				return nil
			}
			row := make([][]byte, len(values))
			for i, v := range values {
				row[i] = bytes.Clone(v)
			}
			out = append(out, row)
			return nil
		})
		return out, err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to read %s of %s: %w", strings.Join(columns, ", "), t.name, err)
	}
	return out, nil
}

// folder hashes a unique key's values, those a database may take for one alike.
type folder struct {
	values []*datacompare.Values
	types  []engine.DataType
	buf    []byte
}

func folderOf(t *tableFacts, columns []string) *folder {
	f := &folder{}
	for _, name := range columns {
		dt := t.data.Columns[t.column(name)].Type
		f.values, f.types = append(f.values, datacompare.ValuesOf(dt, dt)), append(f.types, dt)
	}
	return f
}

func (f *folder) add(h uint64, i int, value []byte) uint64 {
	kept := value
	if k := f.types[i].Kind; k != engine.KindOwn && k != engine.KindNone {
		if out, _, ok := f.values[i].Kept(f.buf[:0], value); ok {
			f.buf, kept = out, out
		}
	}
	if k := f.types[i].Kind; k == engine.KindText || k == engine.KindOwn {
		kept = bytes.TrimRight(bytes.ToLower(kept), " ")
	}
	for _, c := range kept {
		h = (h ^ uint64(c)) * 0x100000001b3
	}
	return (h ^ 0xff) * 0x100000001b3
}

const emptyHash = 0xcbf29ce484222325

// hashes are those of every value a unique key's columns hold, in order. ok is false where they are too many to read.
func (l *look) hashes(ctx context.Context, t *tableFacts, columns []string) (out []uint64, ok bool, err error) {
	rows, _, err := l.count(ctx, t)
	if err != nil || rows == 0 {
		return nil, true, err
	}
	if rows > l.kept {
		return nil, false, nil
	}
	read, selected, filled := make([]engine.DataColumn, len(columns)), make([]string, len(columns)), make([]string, len(columns))
	for i, name := range columns {
		read[i] = t.data.Columns[t.column(name)]
		selected[i], filled[i] = render(read[i].Read, l.d.Quote(name)), l.d.Quote(name)+" IS NOT NULL"
	}
	sql := "SELECT " + strings.Join(selected, ", ") + " FROM " + l.from(t) + " WHERE " + strings.Join(filled, " AND ")
	out, err = ask(l, "hashes\x00"+sql, func() ([]uint64, error) {
		f := folderOf(t, columns)
		out := make([]uint64, 0, rows)
		err := l.read(ctx, sql, read, func(values [][]byte) error {
			h := uint64(emptyHash)
			for i, v := range values {
				h = f.add(h, i, v)
			}
			out = append(out, h)
			return nil
		})
		slices.Sort(out)
		return out, err
	})
	if err != nil {
		return nil, false, fmt.Errorf("failed to read %s of %s: %w", strings.Join(columns, ", "), t.name, err)
	}
	return out, true, nil
}

func holds(hashes []uint64, h uint64) bool {
	_, found := slices.BinarySearch(hashes, h)
	return found
}
