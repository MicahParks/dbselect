package across

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	zombiezen "zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
	"github.com/MicahParks/dbselect/internal/sortkey"
)

// module is what the virtual tables' module is called.
const module = "dbselect"

var errWrites = errors.New("a query across connections only reads: it can neither write nor open another database")

// maxConnections is how many connections one statement reads.
const maxConnections = 10

// statement is one statement and everything it reads, on a connection to SQLite of its own.
type statement struct {
	*resolved
	ctx    context.Context
	cancel context.CancelFunc
	// swollen is that it was stopped for the memory it took.
	swollen atomic.Bool
	sources []*source
	// release lets the files go that are held open.
	release []func()
	reading *reading
	// compared are the parameters that a number's digits are compared with.
	compared map[string]int
	raw      *zombiezen.Conn
	db       *sqlite.DB
	console  engine.Console
}

// prepare finds a statement's tables and readies a connection that has them.
func (d *DB) prepare(ctx context.Context, sql string) (_ *statement, err error) {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(sql)), "PRAGMA") && engine.MayWrite(explained(sql), sqlsplit.SQLite) {
		return nil, errWrites
	}
	s := &statement{}
	s.ctx, s.cancel = context.WithCancel(ctx)
	defer func() {
		if err != nil {
			s.close()
		}
	}()
	tables := &lookingUp{db: d, statement: s, found: map[string]*relation{}}
	if err := tables.prepare(s.ctx, sql); err != nil {
		return nil, err
	}
	if s.resolved, err = resolve(s.ctx, sql, tables); err != nil {
		return nil, err
	}
	for _, r := range s.relations {
		if !slices.Contains(s.sources, r.source) {
			s.sources = append(s.sources, r.source)
		}
	}
	if len(s.sources) > maxConnections {
		return nil, fmt.Errorf("a query reads tables of %d connections at most, and this one names %d", maxConnections, len(s.sources))
	}
	if err := together(s.relations, func(r *relation) error { return r.source.failed(s.ctx, r.label, r.describe(s.ctx)) }); err != nil {
		return nil, err
	}
	if s.compared, err = s.checkDigits(sql); err != nil {
		return nil, err
	}
	s.rewritten = rewrite(sql, append(s.edits, s.collated(sql)...))
	s.reading = newReading(s.relations)
	s.reading.listed = s.lists
	s.reading.ctx = s.ctx
	if s.db, err = sqlite.OpenHosted(s.ctx, s.host, engine.Info{Engine: dbselectv1.Engine_ENGINE_ACROSS, ReadOnly: true}); err != nil {
		return nil, err
	}
	s.console, err = s.db.Console(s.ctx)
	return s, err
}

// together runs fn on each at once, and returns the first's error that has one.
func together[T any](each []T, fn func(T) error) error {
	errs := make([]error, len(each))
	var wg crash.WaitGroup
	for i, one := range each {
		wg.Go(func() {
			defer crash.Caught(&errs[i])
			errs[i] = fn(one)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return crash.Rethrown(err)
		}
	}
	return nil
}

// describe fills in what the source says of a table now.
func (r *relation) describe(ctx context.Context) error {
	var whole *relation
	var err error
	if r.file != nil {
		whole, err = fileRelation(ctx, r.source, r.file, r.schema, r.label)
	} else {
		whole, err = serverRelation(ctx, r.source, r.source.DB.(engine.DataComparer), r.schema, r.name, r.label)
	}
	if err != nil {
		return err
	}
	whole.table = r.table
	*r = *whole
	return nil
}

// host makes the statement's tables on a new connection, then lets it do nothing but read them.
func (s *statement) host(_ context.Context, raw *zombiezen.Conn) (sqlite.Hosted, error) {
	err := errors.Join(
		raw.SetModule(module, &zombiezen.Module{Connect: s.reading.connect, UseConnectAsCreate: true}),
		raw.SetCollation(byNumber, sortkey.CompareNumbers),
		raw.SetCollation(hiddenByNumber, sortkey.CompareNumbers),
		raw.SetCollation(byMoment, compareMoments),
		raw.SetCollation(byUUID, compareUUIDs),
		functions(raw),
	)
	if err != nil {
		return nil, err
	}
	for i, r := range s.relations {
		stmt, _, err := raw.PrepareTransient("CREATE VIRTUAL TABLE " + quote(r.table) + " USING " + module + "(" + strconv.Itoa(i) + ")")
		if err == nil {
			_, err = stmt.Step()
			err = errors.Join(err, stmt.Finalize())
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.label, err)
		}
	}
	s.raw = raw
	return s.reading, raw.SetAuthorizer(zombiezen.AuthorizeFunc(func(a zombiezen.Action) zombiezen.AuthResult {
		refusal := errWrites
		if allowed(a) {
			if refusal = s.rowNumber(a); refusal == nil {
				return zombiezen.AuthResultOK
			}
		}
		_ = s.reading.fail(refusal)
		return zombiezen.AuthResultDeny
	}))
}

// rowNumber refuses rowid, and its other names, where no column has the name: a virtual table's is a number of this
// statement's own, and never the one that the row has where it is from.
func (s *statement) rowNumber(a zombiezen.Action) error {
	if a.Type() != zombiezen.OpRead || a.Column() != "ROWID" {
		return nil
	}
	i := slices.IndexFunc(s.relations, func(r *relation) bool { return r.table == a.Table() })
	if i < 0 || slices.ContainsFunc(s.relations[i].columns, func(c column) bool { return c.name == a.Column() }) {
		return nil
	}
	return fmt.Errorf("%s has no column rowid, oid, or _rowid_: a query across connections can't read a row's own number", s.relations[i].label)
}

// pragmas are the ones that only tell.
var pragmas = []string{"function_list", "collation_list", "compile_options"}

// refusedFunctions are the ones that do more than answer, where a build has them.
var refusedFunctions = []string{"load_extension", "fts3_tokenizer", "readfile", "writefile", "edit"}

// allowed is everything a statement may do. ATTACH and VACUUM INTO, which open and write any file, are among all that
// it leaves out.
func allowed(a zombiezen.Action) bool {
	switch a.Type() {
	case zombiezen.OpSelect, zombiezen.OpRead, zombiezen.OpRecursive, zombiezen.OpTransaction, zombiezen.OpSavepoint:
		return true
	case zombiezen.OpFunction:
		return !slices.Contains(refusedFunctions, strings.ToLower(a.Operation()))
	case zombiezen.OpPragma:
		return slices.Contains(pragmas, strings.ToLower(a.Pragma()))
	}
	return false
}

// close stops what still reads, and lets go of every connection once its server has stopped.
func (s *statement) close() {
	s.cancel()
	if s.console != nil {
		s.console.Close()
	}
	if s.db != nil {
		s.db.Close()
	}
	crash.Go(func() {
		if s.reading != nil {
			s.reading.running.Wait()
		}
		for _, of := range s.sources {
			of.rest(true)
		}
		for _, release := range s.release {
			release()
		}
	})
}

// explained is a statement without the EXPLAIN it begins with.
func explained(sql string) string {
	tokens := sqlsplit.Tokens(sql, sqlsplit.SQLite)
	word := func(i int, is string) bool {
		return i < len(tokens) && tokens[i].Kind == sqlsplit.Word && strings.EqualFold(tokens[i].Text, is)
	}
	if !word(0, "EXPLAIN") {
		return sql
	}
	from := tokens[0].End
	if word(1, "QUERY") && word(2, "PLAN") {
		from = tokens[2].End
	}
	return string([]rune(sql)[from:])
}

// lookingUp finds what the names of a statement mean.
type lookingUp struct {
	db        *DB
	statement *statement
	sources   []*source
	found     map[string]*relation
}

var _ resolver = (*lookingUp)(nil)

// prepare finds the connections a statement names, and lists their tables at once.
func (l *lookingUp) prepare(ctx context.Context, sql string) error {
	for _, s := range l.db.sources() {
		l.sources = append(l.sources, &source{Source: s})
	}
	var named []*source
	var closed []string
	for _, c := range namesOf(sql).chains {
		if !c.table || len(c.parts) < 2 {
			continue
		}
		s, err := l.source(c.parts[0])
		if err != nil {
			return &NameError{At: c.at, Message: err.Error()}
		}
		if s == nil {
			if name := l.db.closed(c.parts[0]); name != "" && !slices.Contains(closed, name) {
				closed = append(closed, name)
			}
			continue
		}
		if why := Unreadable(s.Source); why != "" {
			return &NameError{At: c.at, Message: s.Name + ": " + why}
		}
		if !slices.Contains(named, s) {
			named = append(named, s)
		}
	}
	if len(closed) > 0 {
		return &NotOpen{Names: closed}
	}
	for _, s := range named {
		if of, ok := s.DB.(filedb.Holder); ok {
			files, release := of.Hold()
			s.files = files
			l.statement.release = append(l.statement.release, release)
		}
	}
	return together(named, func(s *source) error {
		_, err := l.db.tables(ctx, s, false)
		return s.failed(ctx, s.Name, err)
	})
}

// source is the connection a name means, nil for none.
func (l *lookingUp) source(name string) (*source, error) {
	names := make([]string, len(l.sources))
	for i, s := range l.sources {
		names[i] = s.Name
	}
	i, err := meant(name, names)
	if i < 0 {
		return nil, err
	}
	return l.sources[i], nil
}

func (l *lookingUp) connection(name string) *source {
	s, _ := l.source(name)
	return s
}

// meant is the place of the connection that a statement names: the one of that name, or else the one of it in another
// case, or else the one of it with its spaces and signs written as underscores.
func meant(name string, among []string) (int, error) {
	for _, same := range []func(of string) bool{
		func(of string) bool { return of == name },
		func(of string) bool { return strings.EqualFold(of, name) },
		func(of string) bool { return Slug(of) != "" && Slug(of) == strings.ToLower(name) },
	} {
		found := -1
		for i, of := range among {
			if !same(of) {
				continue
			}
			if found >= 0 {
				return -1, fmt.Errorf("%s may be the connection %s or %s: write its whole name in double quotes", name, quote(among[found]), quote(of))
			}
			found = i
		}
		if found >= 0 {
			return found, nil
		}
	}
	return -1, nil
}

func (l *lookingUp) relation(ctx context.Context, parts []string) (*relation, error) {
	said := strings.Join(parts, ".")
	if len(parts) == 1 {
		return nil, l.bare(parts[0])
	}
	if len(parts) > 3 {
		return nil, &NameError{Message: said + " has too many parts: a table is connection.table or connection.schema.table"}
	}
	s, err := l.source(parts[0])
	if err != nil {
		return nil, &NameError{Message: err.Error()}
	}
	if s == nil {
		return nil, &NameError{Message: fmt.Sprintf("there is no open or saved connection %s: a table is named connection.table or connection.schema.table", parts[0])}
	}
	var t *tableName
	for _, again := range []bool{false, true} {
		tables, err := l.db.tables(ctx, s, again)
		if err != nil {
			return nil, s.failed(ctx, s.Name, err)
		}
		if t, err = s.table(tables, parts[1:]); err != nil {
			return nil, err
		}
		if t != nil {
			break
		}
	}
	if t == nil {
		return nil, l.missing(s, parts[1:])
	}
	id := s.ID + "\x00" + t.schema + "\x00" + t.name
	r := l.found[id]
	if r == nil {
		r = &relation{source: s, schema: t.schema, name: t.name, label: s.Name + "." + t.shown(s), file: t.file}
		l.found[id] = r
	}
	return r, nil
}

// bare refuses a table named with no connection, and says what to write.
func (l *lookingUp) bare(name string) error {
	var has []string
	for _, s := range l.sources {
		for _, t := range l.db.known(s.ID) {
			if strings.EqualFold(t.name, name) {
				has = append(has, l.written(s, t))
			}
		}
	}
	switch {
	case len(has) == 1:
		return &NameError{Message: fmt.Sprintf("%s has no connection: write %s", name, has[0])}
	case len(has) > 1:
		return &NameError{Message: fmt.Sprintf("%s has no connection: write one of %s", name, strings.Join(has[:min(len(has), 4)], ", "))}
	}
	return &NameError{Message: fmt.Sprintf("%s has no connection: a table is named connection.table or connection.schema.table", name)}
}
