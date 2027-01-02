package filedb

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/sortkey"
)

// module is what the virtual tables' module is called.
const module = "dbselect"

// errWrites is any statement but one that reads the tables.
var errWrites = errors.New("the files are open read-only: a statement can only read these tables, and can neither write nor open another file")

// byNumber is the collation of a Decimal's text.
const byNumber = "dbselect_number"

// anyCase is the collation of an AnyCase column's text.
const anyCase = "dbselect_any_case"

// maxSchemas is how many databases SQLite attaches at most.
const maxSchemas = 10

// session is one connection to the tables.
type session struct {
	db     *DB
	raw    *zombiezen.Conn
	ctx    context.Context
	failed error
	// read are the tables the statement reads.
	read map[*table]bool
	// handed is what SQLite was given since the last look at its memory.
	handed int
	// made is how many of the source's tables the connection has, and schemas those attached for them.
	made    int
	schemas map[string]bool
}

var _ sqlite.Hosted = (*session)(nil)

func (s *session) Begin(ctx context.Context) {
	s.ctx, s.failed = ctx, nil
	clear(s.read)
	if _, ok := s.db.source.(Growing); ok && s.made < len(s.db.source.Tables()) {
		if err := s.make(); err != nil {
			s.failed = err
		}
	}
}

func (s *session) Failed() error { return s.failed }

// Ended looks at the files the rows are from once more: a scan that is stopped, or answered from what is in memory,
// never comes to the end where it would.
func (s *session) Ended() error {
	for t := range s.read {
		if of, ok := t.Table.(Changing); ok {
			if err := of.Changed(); err != nil {
				return s.fail(failed(s.ctx, err))
			}
		}
	}
	return nil
}

// Again waits for a table that a statement names and the source has not come to yet.
func (s *session) Again(refused error) bool {
	if s.failed != nil {
		return false
	}
	_, table, missing := strings.Cut(refused.Error(), "no such table: ")
	source, ok := s.db.source.(Growing)
	if !ok || !missing {
		_, function, called := strings.Cut(refused.Error(), "no such function: ")
		if missing || called {
			s.explain(table + function)
		}
		return false
	}
	more, err := source.Grown(s.ctx, s.made)
	if err == nil && more {
		err = s.make()
	}
	if err != nil {
		_ = s.fail(failed(s.ctx, err))
	} else if !more {
		s.explain(table)
	}
	return more && err == nil
}

// explain says why a name is no table's, where the source knows more of it than SQLite.
func (s *session) explain(name string) {
	if source, ok := s.db.source.(Explaining); ok {
		if why := source.Missing(name); why != nil {
			_ = s.fail(why)
		}
	}
}

// fail keeps the first reason a statement could not go on, which SQLite would tell in its own words.
func (s *session) fail(err error) error {
	if s.failed == nil {
		s.failed = err
	}
	return err
}

// host makes the tables on a new connection, then lets it do nothing but read them.
func (d *DB) host(ctx context.Context, raw *zombiezen.Conn) (sqlite.Hosted, error) {
	s := &session{db: d, raw: raw, ctx: ctx, schemas: map[string]bool{}, read: map[*table]bool{}}
	err := raw.SetModule(module, &zombiezen.Module{Connect: d.connect(s), UseConnectAsCreate: true})
	if err == nil {
		err = raw.SetCollation(byNumber, sortkey.CompareNumbers)
	}
	if err == nil {
		err = raw.SetCollation(anyCase, compareAnyCase)
	}
	if err != nil {
		return nil, err
	}
	if err := s.make(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *session) run(statement string) error {
	stmt, _, err := s.raw.PrepareTransient(statement)
	if err != nil {
		return err
	}
	_, err = stmt.Step()
	return errors.Join(err, stmt.Finalize())
}

// make makes the tables the source has and the connection does not, with no authorizer meanwhile.
func (s *session) make() error {
	if err := s.raw.SetAuthorizer(nil); err != nil {
		return err
	}
	made := s.tables()
	return errors.Join(made, s.raw.SetAuthorizer(zombiezen.AuthorizeFunc(func(a zombiezen.Action) zombiezen.AuthResult {
		if allowed(a) {
			return zombiezen.AuthResultOK
		}
		_ = s.fail(errWrites)
		return zombiezen.AuthResultDeny
	})))
}

func (s *session) tables() error {
	_, growing := s.db.source.(Growing)
	if schema := s.db.info.DefaultSchema; schema != sqlite.Schema {
		// The first attached is where a name alone is looked for first.
		if err := s.attach(schema); err != nil {
			return err
		}
	}
	for i, t := range s.db.source.Tables() {
		if i < s.made {
			continue
		}
		if !growing {
			// A table that cannot be read to its end is there all the same, and says why when it is read.
			if err := t.Ready(s.ctx); err != nil && s.ctx.Err() != nil {
				return err
			}
		}
		if len(t.Columns()) > 0 {
			if err := s.attach(schemaOf(t)); err != nil {
				return err
			}
			if err := s.run("CREATE VIRTUAL TABLE " + s.name(t) + " USING " + module + "(" + itoa(i) + ")"); err != nil {
				return fmt.Errorf("%s: %w", t.Name(), err)
			}
		}
		s.made = i + 1
	}
	return nil
}

// attach makes a schema the connection does not have, where it can hold one more.
func (s *session) attach(schema string) error {
	if schema == sqlite.Schema || s.schemas[schema] || len(s.schemas) >= maxSchemas {
		return nil
	}
	s.raw.Limit(zombiezen.LimitAttached, maxSchemas)
	defer s.raw.Limit(zombiezen.LimitAttached, 0)
	if err := s.run("ATTACH ':memory:' AS " + quote(schema)); err != nil {
		return err
	}
	s.schemas[schema] = true
	return nil
}

// name is a table's in SQL on this connection. Every connection attaches the same schemas, in the source's order.
func (s *session) name(t Table) string {
	schema := schemaOf(t)
	if schema != sqlite.Schema && !s.schemas[schema] {
		return quote(schema + "." + t.Name())
	}
	return quote(schema) + "." + quote(t.Name())
}

// qualified is a table's name in SQL, on any connection that has it.
func (d *DB) qualified(t Table) string {
	schema := schemaOf(t)
	if schema == sqlite.Schema {
		return quote(schema) + "." + quote(t.Name())
	}
	s := session{schemas: map[string]bool{}}
	if d.info.DefaultSchema != sqlite.Schema {
		s.schemas[d.info.DefaultSchema] = true
	}
	for _, other := range d.source.Tables() {
		if s.schemas[schema] || len(s.schemas) >= maxSchemas {
			break
		}
		if name := schemaOf(other); name != sqlite.Schema && len(other.Columns()) > 0 {
			s.schemas[name] = true
		}
	}
	return s.name(t)
}

// pragmas are the ones that only tell, and take a table's name at most.
var pragmas = []string{
	"table_info", "table_xinfo", "table_list", "index_list", "index_info", "index_xinfo", "foreign_key_list",
	"function_list", "module_list", "pragma_list", "collation_list", "compile_options",
}

// functions are the ones that do more than answer, where a build has them.
var functions = []string{"load_extension", "fts3_tokenizer", "readfile", "writefile", "edit"}

// allowed is everything a statement may do. ATTACH and VACUUM INTO, which open and write any file, are among all that
// it leaves out.
func allowed(a zombiezen.Action) bool {
	switch a.Type() {
	case zombiezen.OpSelect, zombiezen.OpRead, zombiezen.OpRecursive, zombiezen.OpTransaction, zombiezen.OpSavepoint:
		return true
	case zombiezen.OpFunction:
		return !slices.Contains(functions, strings.ToLower(a.Operation()))
	case zombiezen.OpPragma:
		return slices.Contains(pragmas, strings.ToLower(a.Pragma()))
	}
	return false
}
