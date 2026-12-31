package filedb

import (
	"context"
	"errors"
	"slices"
	"strings"

	zombiezen "zombiezen.com/go/sqlite"

	"github.com/MicahParks/dbselect/internal/engine/sqlite"
)

// module is what the virtual tables' module is called.
const module = "dbselect"

// errWrites is any statement but one that reads the tables.
var errWrites = errors.New("the files are open read-only: a statement can only read these tables, and can neither write nor open another file")

// session is one connection to the tables.
type session struct {
	ctx    context.Context
	failed error
}

var _ sqlite.Hosted = (*session)(nil)

func (s *session) Begin(ctx context.Context) { s.ctx, s.failed = ctx, nil }
func (s *session) Failed() error             { return s.failed }

// fail keeps the first reason a statement could not go on, which SQLite would tell in its own words.
func (s *session) fail(err error) error {
	if s.failed == nil {
		s.failed = err
	}
	return err
}

// host makes the tables on a new connection, then lets it do nothing but read them.
func (d *DB) host(ctx context.Context, raw *zombiezen.Conn) (sqlite.Hosted, error) {
	s := &session{ctx: ctx}
	err := raw.SetModule(module, &zombiezen.Module{Connect: d.connect(s), UseConnectAsCreate: true})
	if err != nil {
		return nil, err
	}
	for i, t := range d.tables {
		// A table that cannot be read to its end is there all the same, and says why when it is read.
		if err := t.Ready(ctx); err != nil && ctx.Err() != nil {
			return nil, err
		}
		stmt, _, err := raw.PrepareTransient("CREATE VIRTUAL TABLE " + quote(t.Name()) + " USING " + module + "(" + itoa(i) + ")")
		if err == nil {
			_, err = stmt.Step()
			err = errors.Join(err, stmt.Finalize())
		}
		if err != nil {
			return nil, err
		}
	}
	return s, raw.SetAuthorizer(zombiezen.AuthorizeFunc(func(a zombiezen.Action) zombiezen.AuthResult {
		if allowed(a) {
			return zombiezen.AuthResultOK
		}
		_ = s.fail(errWrites)
		return zombiezen.AuthResultDeny
	}))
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
