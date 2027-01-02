package files

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bakfile"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/homedir"
	"github.com/MicahParks/dbselect/internal/infile"
)

// openBackup opens a SQL Server backup where the files asked for are one, and is false where they are something else.
// password is its certificate's, where the files hold none.
func openBackup(ctx context.Context, files []*dbselectv1.DataFile, password string) (engine.DB, bool, error) {
	if len(files) == 0 {
		return nil, false, nil
	}
	if _, given := layoutKind(files[0]); given || !bakfile.Is(absolute(files[0].GetPath())) {
		return nil, false, nil
	}
	if layout := files[0].GetBackup(); layout.GetCertificate() != "" && layout.GetPassword() == "" && password != "" {
		files = slices.Clone(files)
		files[0] = proto.CloneOf(files[0])
		files[0].GetBackup().SetPassword(password)
	}
	h, err := holdBackup(ctx, files)
	if err != nil {
		return nil, true, err
	}
	db := &DB{current: h, live: []*held{h}, consoles: map[*console]struct{}{}}
	return &backupDB{DB: db, inner: db}, true, nil
}

func holdBackup(ctx context.Context, files []*dbselectv1.DataFile) (*held, error) {
	refused := func(err error) error {
		path := files[0].GetPath()
		return &openError{files: []*dbselectv1.UnopenedFile{dbselectv1.UnopenedFile_builder{Path: &path, Reason: proto.String(reason(err))}.Build()}, why: err}
	}
	var paths []string
	for _, f := range files {
		if at := absolute(f.GetPath()); !slices.Contains(paths, at) {
			paths = append(paths, at)
		}
	}
	layout := files[0].GetBackup()
	options := bakfile.Options{Set: int(layout.GetSet()), Beside: true}
	if layout.GetCertificate() != "" {
		certificate, err := readCertificate(layout)
		if err != nil {
			return nil, refused(err)
		}
		options.Certificates = []*bakfile.Certificate{certificate}
	}
	backup, err := bakfile.Open(ctx, paths, options)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, refused(err)
	}
	s := newBackupSource(backup, files[0])
	db, err := filedb.Open(ctx, s)
	if err != nil {
		backup.Close()
		return nil, refused(err)
	}
	return &held{db: db, source: &source{}, backup: s}, nil
}

// backupKeyCode is the error of an encrypted backup that the certificate given, or none, does not open.
const backupKeyCode = "backup-certificate"

// certificateMost is more than any certificate's file, or its key's, takes.
const certificateMost = 1 << 20

func readCertificate(layout *dbselectv1.BackupLayout) (*bakfile.Certificate, error) {
	read := func(path, what string) ([]byte, error) {
		if path == "" {
			return nil, fmt.Errorf("the %s is not named", what)
		}
		f, info, err := infile.Open(homedir.Expand(path))
		if err != nil {
			return nil, fmt.Errorf("the %s %s can't be read: %s", what, path, reason(err))
		}
		defer func() { _ = f.Close() }()
		if info.Size() > certificateMost {
			return nil, fmt.Errorf("the %s %s is too large to be one", what, path)
		}
		return io.ReadAll(io.LimitReader(f, certificateMost))
	}
	certificate, err := read(layout.GetCertificate(), "certificate's file")
	if err != nil {
		return nil, err
	}
	key, err := read(layout.GetPrivateKey(), "private key's file")
	if err != nil {
		return nil, err
	}
	if layout.GetPassword() == "" {
		return nil, errors.New("the private key's password is missing")
	}
	return bakfile.ReadCertificate(certificate, key, layout.GetPassword())
}

// backupSource is a backup's tables.
type backupSource struct {
	backup *bakfile.Database
	// file is the first asked for, and opening tells this opening of the backup from the one after it.
	file    *dbselectv1.DataFile
	opening *struct{ _ int }
	schema  string
	tables  []filedb.Table
	// schemas are what each of the database's own is called here.
	schemas map[string]string
	size    int64

	stop func()
	// settled is closed once each table's doubt is known.
	settled chan struct{}
	mu      sync.Mutex
	judged  bool
	doubts  map[*backupTable]string
	// reached is how many rows there are of each table that a backup cut short holds a part of.
	reached map[*backupTable]int64
	failed  error
}

func newBackupSource(backup *bakfile.Database, file *dbselectv1.DataFile) *backupSource {
	ctx, stop := context.WithCancel(context.Background())
	s := &backupSource{
		backup: backup, file: file, opening: new(struct{ _ int }), schemas: map[string]string{}, stop: stop, settled: make(chan struct{}),
		doubts: map[*backupTable]string{}, reached: map[*backupTable]int64{},
	}
	taken, names := map[string]bool{"temp": true, "main": true}, map[string]bool{}
	schemaOf := func(name string) string {
		if out, ok := s.schemas[name]; ok {
			return out
		}
		out := unique(name, func(name string) bool { return taken[strings.ToLower(name)] })
		taken[strings.ToLower(out)] = true
		s.schemas[name] = out
		return out
	}
	schemaOf("dbo")
	for _, t := range backup.Tables {
		out := &backupTable{Table: t, source: s, schema: schemaOf(t.Schema)}
		out.name = unique(tableWord(t.Name), func(name string) bool { return names[out.schema+"\x00"+strings.ToLower(name)] })
		names[out.schema+"\x00"+strings.ToLower(out.name)] = true
		used := map[string]bool{}
		out.more = max(len(t.Columns)-sqliteColumns, 0)
		for _, c := range t.Columns[:len(t.Columns)-out.more] {
			name := unique(cmp.Or(c.Name, "column"), func(name string) bool { return used[strings.ToLower(name)] })
			used[strings.ToLower(name)] = true
			kind := backupTypes[c.Kind]
			if bakfile.Own(c.Base) {
				kind = filedb.Text
			}
			out.columns = append(out.columns, filedb.Column{
				Name: name, Type: kind, Declared: cmp.Or(c.Type, "text"), Category: backupCategory(c),
				AnyCase: strings.Contains(c.Collation, "_CI_"), Single: c.Base == "real",
			})
		}
		s.tables = append(s.tables, out)
	}
	for _, m := range backup.Modules {
		schemaOf(m.Schema)
	}
	s.schema = s.schemas["dbo"]
	seen := map[string]bool{}
	for _, path := range s.paths() {
		if info, err := os.Stat(path); err == nil && !seen[path] {
			s.size += info.Size()
		}
		seen[path] = true
	}
	crash.Go(func() { s.judge(ctx) })
	return s
}

// judge finds which tables were written to while the backup was taken, and which it is cut short before.
func (s *backupSource) judge(ctx context.Context) {
	defer close(s.settled)
	err := s.judging(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed, s.judged = err, true
}

func (s *backupSource) judging(ctx context.Context) (err error) {
	defer crash.Reported(&err)
	for _, t := range s.tables {
		t := t.(*backupTable)
		if lost, err := t.Lost(ctx); err != nil || lost == 0 {
			continue
		}
		n, err := t.reach(ctx)
		if err != nil && !errors.As(err, new(*bakfile.CutError)) {
			continue
		}
		s.mu.Lock()
		s.reached[t] = n
		s.mu.Unlock()
	}
	for _, t := range s.tables {
		t := t.(*backupTable)
		doubt, err := t.Doubt(ctx)
		if err != nil {
			return err
		}
		if doubt != "" {
			s.mu.Lock()
			s.doubts[t] = doubt
			s.mu.Unlock()
		}
	}
	return nil
}

// cut is how many rows of a table are in a backup cut short, and false where all of them are, or it is not known yet.
func (s *backupSource) cut(t *backupTable) (int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, cut := s.reached[t]
	return n, cut
}

// said is an error of reading a table. Where its rows are in doubt its pages may not fit together, and that is no damage
// to the backup: RESTORE makes them fit by its log.
func (t *backupTable) said(err error) error {
	broken, ok := errors.AsType[*bakfile.DamageError](err)
	if !ok {
		return err
	}
	s := t.source
	<-s.settled
	s.mu.Lock()
	defer s.mu.Unlock()
	doubt := s.doubts[t]
	if doubt == "" {
		return err
	}
	return fmt.Errorf("%s.%s can't be read whole, as %s. %s Restore the backup to read it", t.schema, t.name, broken.What, doubt)
}

func (s *backupSource) paths() []string { return s.backup.Paths() }

func (s *backupSource) Close() {
	s.stop()
	s.backup.Close()
}

func (s *backupSource) Info() engine.Info {
	path := absolute(s.file.GetPath())
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_FILES, File: path, Database: filepath.Base(path), DefaultSchema: s.schema}
}

func (s *backupSource) Tables() []filedb.Table { return s.tables }

func (s *backupSource) table(schema, name string) *backupTable {
	for _, t := range s.tables {
		if t := t.(*backupTable); t.name == name && t.schema == schema {
			return t
		}
	}
	return nil
}

func (s *backupSource) module(schema, name string, kinds ...string) (*bakfile.Module, error) {
	for _, m := range s.backup.Modules {
		if m.Name == name && s.schemas[m.Schema] == schema && slices.Contains(kinds, m.Kind) {
			return m, nil
		}
	}
	return nil, fmt.Errorf("%w: %s.%s", engine.ErrRelationNotFound, schema, name)
}

var backupTypes = map[bakfile.ColumnKind]filedb.Type{
	bakfile.KindText: filedb.Text, bakfile.KindInteger: filedb.Integer, bakfile.KindReal: filedb.Real, bakfile.KindBoolean: filedb.Boolean,
	bakfile.KindDate: filedb.Date, bakfile.KindTimestamp: filedb.Timestamp, bakfile.KindDecimal: filedb.Decimal, bakfile.KindBytes: filedb.Blob,
	bakfile.KindJSON: filedb.JSON, bakfile.KindXML: filedb.Text,
}

// backupCategory is what a column's values are shown as, UNSPECIFIED where that is its Type's own.
func backupCategory(c bakfile.Column) dbselectv1.TypeCategory {
	switch c.Base {
	case "uniqueidentifier":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_UUID
	case "time", "datetimeoffset":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_DATETIME
	case "vector":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_ARRAY
	case "sql_variant", "xml", "hierarchyid", "geometry", "geography":
		return dbselectv1.TypeCategory_TYPE_CATEGORY_OTHER
	}
	return dbselectv1.TypeCategory_TYPE_CATEGORY_UNSPECIFIED
}

// backupTable is a table of a backup. Its name and its columns' are its own but where SQLite takes two of them for one.
type backupTable struct {
	*bakfile.Table
	source       *backupSource
	schema, name string
	columns      []filedb.Column
	// more is how many columns it has past the most that SQLite takes.
	more int
}

var (
	_ filedb.Placed = (*backupTable)(nil)
	_ filedb.Lazy   = (*backupRows)(nil)

	_ filedb.Explaining = (*backupSource)(nil)
)

func (t *backupTable) Name() string             { return t.name }
func (t *backupTable) Schema() string           { return t.schema }
func (t *backupTable) Comment() string          { return "" }
func (t *backupTable) Columns() []filedb.Column { return t.columns }

func (t *backupTable) Count() int64 {
	if n, ok := t.Known(); ok {
		return n
	}
	return t.Rows
}

func (t *backupTable) Ready(context.Context) error {
	if t.Unread != "" {
		return fmt.Errorf("%s.%s can't be read: %s", t.schema, t.name, t.Unread)
	}
	return t.source.backup.Changed()
}

func (t *backupTable) Scan(ctx context.Context, from int64) (filedb.Rows, error) {
	rows, err := t.Table.Scan(ctx, from)
	if err != nil {
		return nil, t.said(err)
	}
	return &backupRows{Rows: rows, table: t}, nil
}

// backupRows are a scan's, whose values are read as they are asked for.
type backupRows struct {
	*bakfile.Rows
	table *backupTable
}

// real is a REAL as the shortest number that is read as the same: SQL has every number of twice its length.
func (t *backupTable) real(i int, v float64) float64 {
	if t.bits(i) == 32 {
		if short, err := strconv.ParseFloat(strconv.FormatFloat(v, 'g', -1, 32), 64); err == nil {
			return short
		}
	}
	return v
}

func (r *backupRows) Err() error    { return r.table.said(r.Rows.Err()) }
func (r *backupRows) Failed() error { return r.Err() }

func (r *backupRows) Value(i int) filedb.Value {
	v, err := r.Rows.Value(i)
	if err != nil || v.Null {
		return filedb.Value{}
	}
	switch r.table.columns[i].Type {
	case filedb.Integer, filedb.Boolean:
		return filedb.IntegerValue(v.Integer)
	case filedb.Real:
		return filedb.RealValue(r.table.real(i, v.Real))
	case filedb.Blob:
		return filedb.BlobValue(v.Bytes)
	}
	if bakfile.Own(r.table.Table.Columns[i].Base) {
		return filedb.TextValue(r.table.appendOwnShown(nil, i, v.Bytes))
	}
	return filedb.TextValue(v.Bytes)
}

// backupDB is a backup open as a connection.
type backupDB struct {
	engine.DB
	inner *DB

	mu sync.Mutex
	// exports stop the exports that run, by query ID.
	exports map[string]context.CancelFunc
}

var (
	_ engine.DumpFile         = (*backupDB)(nil)
	_ engine.DataFiles        = (*backupDB)(nil)
	_ engine.RowExporter      = (*backupDB)(nil)
	_ engine.ReadOnlyQuerier  = (*backupDB)(nil)
	_ engine.ReadOnlySessions = (*backupDB)(nil)
	_ filedb.Holder           = (*backupDB)(nil)
)

// open is the backup as it is open now, until release.
func (d *backupDB) open() (*backupSource, func()) {
	h, release := d.inner.hold()
	return h.backup, release
}

// Hold is its tables, for a query that reads them beside another connection's.
func (d *backupDB) Hold() (filedb.Source, func()) { return d.inner.Hold() }

func (*backupDB) QueriesReadOnly() {}
func (*backupDB) OpensReadOnly()   {}

func (d *backupDB) Describe(err error) *dbselectv1.QueryError {
	if errors.As(err, new(*backupViewError)) || errors.As(err, new(*backupError)) {
		return dbselectv1.QueryError_builder{Message: proto.String(err.Error())}.Build()
	}
	return describe(err)
}

var errBackupAlone = errors.New("a backup is a connection of its own, which takes no other file")

func (d *backupDB) OpenFiles() ([]*dbselectv1.DataFile, []*dbselectv1.UnopenedFile) {
	s, release := d.open()
	defer release()
	layout := dbselectv1.BackupLayout_builder{Set: proto.Uint32(s.file.GetBackup().GetSet())}
	if given := s.file.GetBackup(); given.GetCertificate() != "" {
		layout.Certificate, layout.PrivateKey = proto.String(given.GetCertificate()), proto.String(given.GetPrivateKey())
	}
	var out []*dbselectv1.DataFile
	for _, path := range s.paths() {
		out = append(out, dbselectv1.DataFile_builder{Path: &path, Dump: proto.Bool(true), Backup: layout.Build()}.Build())
	}
	// The file asked for comes first: the connection goes by it.
	asked := absolute(s.file.GetPath())
	slices.SortStableFunc(out, func(a, b *dbselectv1.DataFile) int {
		first := func(f *dbselectv1.DataFile) int {
			if f.GetPath() == asked {
				return 0
			}
			return 1
		}
		return first(a) - first(b)
	})
	return out, nil
}

func (d *backupDB) OpenFile(string) (*dbselectv1.OpenFile, error) { return nil, errBackupAlone }

func (d *backupDB) FileProblems(context.Context, string) ([]*dbselectv1.FileProblem, error) {
	return nil, nil
}

func (d *backupDB) SummarizeColumn(context.Context, string, string) (*dbselectv1.ColumnSummary, error) {
	return nil, errBackupAlone
}

func (*backupDB) FindRow(context.Context, string, uint64) (uint64, bool, error) {
	return 0, false, errBackupAlone
}

// SetFiles reads the same backup again, or another set of it.
func (d *backupDB) SetFiles(ctx context.Context, files []*dbselectv1.DataFile, _ map[string]string) error {
	before, release := d.inner.hold()
	defer release()
	own := before.backup.paths()
	for _, f := range files {
		if at := absolute(f.GetPath()); !slices.Contains(own, at) {
			return &openError{files: []*dbselectv1.UnopenedFile{dbselectv1.UnopenedFile_builder{Path: &at, Reason: proto.String(errBackupAlone.Error())}.Build()}}
		}
	}
	if len(files) == 0 {
		return engine.ErrNoTarget
	}
	files = slices.Clone(files)
	first := proto.CloneOf(files[0])
	if given := before.backup.file.GetBackup(); first.GetBackup().GetPassword() == "" && given.GetPassword() != "" {
		// The password is never sent back, so what asks again has none.
		layout := proto.CloneOf(first.GetBackup())
		if layout == nil {
			layout = &dbselectv1.BackupLayout{}
		}
		if layout.GetCertificate() == "" || layout.GetCertificate() == given.GetCertificate() {
			layout.SetCertificate(given.GetCertificate())
			layout.SetPrivateKey(given.GetPrivateKey())
			layout.SetPassword(given.GetPassword())
		}
		first.SetBackup(layout)
	}
	files[0] = first
	next, err := holdBackup(ctx, files)
	if err != nil {
		return err
	}
	return d.inner.replace(before, next, nil)
}

func (*backupDB) SetReading(bool) {}

// backupViewError is a view or a function, whose rows only a server works out.
type backupViewError struct{ *bakfile.Module }

func (e *backupViewError) Error() string {
	kind := strings.ToLower(e.Kind)
	if e.Unread != "" {
		return e.Name + " is a " + kind + " that can't be run here: " + e.Unread + ". Restore the backup to a SQL Server to read it"
	}
	if e.Kind == bakfile.Function {
		return e.Name + " is a function: a backup holds its definition, and only a server runs it"
	}
	return e.Name + " is a view: a backup holds its definition and none of its rows, which a server works out"
}

// Missing says that a name is a view's or a function's.
func (s *backupSource) Missing(name string) error {
	for _, m := range s.backup.Modules {
		if (m.Kind == bakfile.View || m.Kind == bakfile.Function) && (strings.EqualFold(name, m.Name) || strings.EqualFold(name, s.schemas[m.Schema]+"."+m.Name)) {
			return &backupViewError{m}
		}
	}
	return nil
}

func (d *backupDB) Catalog(context.Context, bool) ([]*dbselectv1.Schema, error) {
	s, release := d.open()
	defer release()
	var out []*dbselectv1.Schema
	named := map[string]*dbselectv1.Schema{}
	schema := func(name string) *dbselectv1.Schema {
		if named[name] == nil {
			named[name] = dbselectv1.Schema_builder{Name: proto.String(name)}.Build()
			out = append(out, named[name])
		}
		return named[name]
	}
	schema(s.schema)
	for _, t := range s.tables {
		t := t.(*backupTable)
		relation := dbselectv1.Relation_builder{Name: &t.name, Kind: dbselectv1.RelationKind_RELATION_KIND_TABLE.Enum(), EstimatedRows: proto.Float64(float64(t.Count()))}
		for _, c := range t.columns {
			relation.Columns = append(relation.Columns, c.Name)
		}
		in := schema(t.schema)
		in.SetRelations(append(in.GetRelations(), relation.Build()))
	}
	for _, m := range s.backup.Modules {
		in := schema(s.schemas[m.Schema])
		switch m.Kind {
		case bakfile.View:
			in.SetRelations(append(in.GetRelations(), dbselectv1.Relation_builder{Name: &m.Name, Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), EstimatedRows: proto.Float64(-1)}.Build()))
		default:
			in.SetRoutines(append(in.GetRoutines(), dbselectv1.Routine_builder{Name: &m.Name, Id: &m.Name, Kind: moduleKinds[m.Kind].Enum(), Language: proto.String("SQL")}.Build()))
		}
	}
	slices.SortStableFunc(out, func(a, b *dbselectv1.Schema) int { return strings.Compare(a.GetName(), b.GetName()) })
	return out, nil
}

var moduleKinds = map[string]dbselectv1.RoutineKind{
	bakfile.Procedure: dbselectv1.RoutineKind_ROUTINE_KIND_PROCEDURE, bakfile.Function: dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION,
	bakfile.Trigger: dbselectv1.RoutineKind_ROUTINE_KIND_FUNCTION,
}

func (d *backupDB) Relation(_ context.Context, schema, name string) (*dbselectv1.RelationDetails, error) {
	s, release := d.open()
	defer release()
	t := s.table(schema, name)
	if t == nil {
		view, err := s.module(schema, name, bakfile.View)
		if err != nil {
			return nil, err
		}
		return dbselectv1.RelationDetails_builder{
			Schema: &schema, Name: &name, Kind: dbselectv1.RelationKind_RELATION_KIND_VIEW.Enum(), EstimatedRows: proto.Float64(-1), Definition: proto.String(view.Shown()),
			RowEdits: dbselectv1.RowEdits_ROW_EDITS_NONE.Enum(),
		}.Build(), nil
	}
	out := d.typesOf(schema).relation(s, t)
	out.SetName(name)
	out.SetDefinition(t.Definition())
	out.SetRowEdits(dbselectv1.RowEdits_ROW_EDITS_NONE)
	out.SetRowKey(nil)
	// The columns are those whose values are read, by their names here.
	declared := out.GetColumns()
	columns := make([]*dbselectv1.ColumnDetails, len(t.columns))
	named := map[string]string{}
	for i, c := range t.columns {
		at := slices.IndexFunc(t.Shape.Columns, func(own bakfile.Declaration) bool { return own.Name == t.Table.Columns[i].Name })
		own := t.Shape.Columns[at]
		named[own.Name] = c.Name
		column := declared[at]
		column.SetName(c.Name)
		column.SetOrdinal(uint32(i + 1))
		column.SetDataType(c.Declared)
		column.SetCategory(t.category(i))
		if own.Seed != "" {
			column.SetIdentity(own.Seed + ", " + own.Step)
			column.SetBeyond(own.Clauses(false))
		}
		columns[i] = column
	}
	out.SetColumns(columns)
	key := out.GetPrimaryKey()
	out.SetPrimaryKey(nil)
	for _, name := range key {
		if name, ok := named[name]; ok {
			out.SetPrimaryKey(append(out.GetPrimaryKey(), name))
		}
	}
	return out, nil
}

func (t *backupTable) category(i int) dbselectv1.TypeCategory {
	return filedb.ResultColumns(t.columns[i : i+1])[0].GetCategory()
}

func (d *backupDB) DumpDefinition(schema string, kind engine.DumpObject, name string) (string, uint64, error) {
	s, release := d.open()
	defer release()
	kinds := []string{bakfile.View}
	if kind == engine.DumpRoutine {
		kinds = []string{bakfile.Procedure, bakfile.Function, bakfile.Trigger}
	} else if t := s.table(schema, name); t != nil && kind == engine.DumpRelation {
		return t.Definition(), 0, nil
	}
	m, err := s.module(schema, name, kinds...)
	if err != nil {
		return "", 0, err
	}
	return m.Shown(), 0, nil
}

func (*backupDB) DumpItems(dbselectv1.DumpItemKind) []*dbselectv1.DumpItem { return nil }

func (d *backupDB) Dump() *dbselectv1.Dump {
	s, release := d.open()
	defer release()
	b, set := s.backup, s.backup.Set
	path := absolute(s.file.GetPath())
	stated := func(t time.Time) *string {
		if t.IsZero() {
			return proto.String("")
		}
		return proto.String(t.Format("2006-01-02 15:04:05"))
	}
	out := dbselectv1.Dump_builder{
		Path: &path, MadeBy: proto.String(set.Product()), Server: &set.Server, Database: &b.Name, MadeAt: stated(set.Finished), Format: proto.String("SQL Server backup"),
		Compression: proto.String(cmp.Or(set.Compression, "none")), Encoding: proto.String(b.Collation()), Dialect: proto.String("MSSQL"),
		Size: proto.Uint64(uint64(s.size)), ReadBytes: proto.Uint64(uint64(s.size)), State: dbselectv1.DumpState_DUMP_STATE_WHOLE.Enum(), ListsTables: proto.Bool(true),
	}
	backup := dbselectv1.Backup_builder{Paths: s.paths(), Set: proto.Uint32(uint32(b.Chosen)), Compatibility: proto.Uint32(uint32(b.Compatibility))}
	for _, set := range b.Sets {
		backup.Sets = append(backup.Sets, dbselectv1.BackupSet_builder{
			Kind: backupKinds[set.Kind].Enum(), Name: &set.Name, Description: &set.Description, Database: &set.Database, Finished: stated(set.Finished),
			CopyOnly: &set.CopyOnly, Encrypted: &set.Encrypted, Path: &set.Path, Files: proto.Uint32(uint32(set.Families)), Refused: proto.String(set.Refused()), Cut: &set.Cut, Damaged: &set.Damaged,
		}.Build())
	}
	if b.Cut() {
		out.State = dbselectv1.DumpState_DUMP_STATE_CUT.Enum()
	}
	if err := b.Changed(); err != nil {
		out.Changed = proto.String(err.Error())
		if changed, ok := errors.AsType[*bakfile.ChangedError](err); ok {
			out.Changed, out.Gone = &changed.How, proto.Bool(changed.How == "was deleted")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	backup.Judging = proto.Bool(!s.judged)
	var rows int64
	for _, t := range s.tables {
		t := t.(*backupTable)
		known, exact := t.Known()
		reached, cut := s.reached[t]
		if cut {
			known = reached
		} else if !exact {
			known = t.Rows
		}
		table := dbselectv1.DumpTable_builder{Schema: &t.schema, Name: &t.name, State: dbselectv1.DumpTableState_DUMP_TABLE_STATE_WHOLE.Enum(), Rows: proto.Uint64(uint64(max(known, 0)))}
		switch {
		case t.Unread != "":
			table.State, table.Error = dbselectv1.DumpTableState_DUMP_TABLE_STATE_REFUSED.Enum(), &t.Unread
		case cut && reached == 0:
			table.State = dbselectv1.DumpTableState_DUMP_TABLE_STATE_MISSING.Enum()
		case cut:
			table.State = dbselectv1.DumpTableState_DUMP_TABLE_STATE_CUT.Enum()
		}
		if doubt := s.doubts[t]; doubt != "" && t.Unread == "" {
			table.Doubt = &doubt
		}
		if t.name != t.Table.Name {
			table.WrittenName = &t.Table.Name
		}
		for _, left := range t.Left {
			for _, c := range t.Shape.Columns {
				if c.Name == left.Name && c.Computed != "" && !c.Persisted {
					left.Why = "it is computed as " + c.Computed + ", and not stored"
				}
			}
			table.LeftColumns = append(table.LeftColumns, dbselectv1.LeftColumn_builder{Name: &left.Name, Why: &left.Why}.Build())
		}
		if t.more > 0 {
			table.LeftColumns = append(table.LeftColumns, dbselectv1.LeftColumn_builder{
				Name: proto.String(fmt.Sprintf("The last %d columns", t.more)), Why: proto.String(fmt.Sprintf("a table is shown to its column %d", sqliteColumns)),
			}.Build())
		}
		rows += max(known, 0)
		out.Tables = append(out.Tables, table.Build())
	}
	var views, routines uint32
	for _, m := range b.Modules {
		if m.Kind == bakfile.View {
			views++
		} else {
			routines++
		}
	}
	out.Rows, out.Views, out.Routines, out.Backup = proto.Uint64(uint64(rows)), &views, &routines, backup.Build()
	return out.Build()
}

var backupKinds = map[bakfile.Kind]dbselectv1.BackupKind{
	bakfile.Full: dbselectv1.BackupKind_BACKUP_KIND_FULL, bakfile.Differential: dbselectv1.BackupKind_BACKUP_KIND_DIFFERENTIAL, bakfile.Log: dbselectv1.BackupKind_BACKUP_KIND_LOG,
}
