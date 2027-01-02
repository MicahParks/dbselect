// Package across runs one SQL statement over the tables of several connections. SQLite joins them: each table is a
// virtual one, whose rows are read from its own database as the statement comes to them, and no row is written anywhere.
package across

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"
	zombiezen "zombiezen.com/go/sqlite"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/sqlite"
	"github.com/MicahParks/dbselect/internal/engine/sqlite/filedb"
	"github.com/MicahParks/dbselect/internal/engine/sqlsplit"
)

// NotOpen refuses a statement that names saved connections that are not open.
type NotOpen struct {
	Names []string
}

func (e *NotOpen) Error() string {
	if len(e.Names) == 1 {
		return "the connection " + e.Names[0] + " is not open: open it first"
	}
	return "the connections " + strings.Join(e.Names, ", ") + " are not open: open them first"
}

// Connections are what a session has.
type Connections interface {
	// Open are the open ones, in the order they were opened. One that no one named has no name.
	Open() []Source
	// Saved are the names of every saved one.
	Saved() []string
}

// DB is a session's open connections as one database: a connection is a schema.
type DB struct {
	connections Connections
	runs        engine.Runs[*engine.Running]

	mu sync.Mutex
	// listed are the tables of each connection, by its ID, as they were when they were last listed.
	listed map[string][]tableName
}

var (
	_ engine.DB              = (*DB)(nil)
	_ engine.Explainer       = (*DB)(nil)
	_ engine.ParameterBinder = (*DB)(nil)
)

func Open(connections Connections) *DB {
	return &DB{connections: connections, listed: map[string][]tableName{}}
}

func (*DB) Close()                           {}
func (*DB) Explains()                        {}
func (*DB) ParameterSyntax() sqlsplit.Syntax { return sqlsplit.SQLite }

func (*DB) Info() engine.Info {
	return engine.Info{Engine: dbselectv1.Engine_ENGINE_ACROSS, ReadOnly: true, ServerVersion: zombiezen.Version}
}

func (*DB) Describe(err error) *dbselectv1.QueryError {
	var name *NameError
	if errors.As(err, &name) {
		return dbselectv1.QueryError_builder{Message: &name.Message, Position: proto.Uint32(uint32(name.At) + 1)}.Build()
	}
	var source *Error
	if errors.As(err, &source) {
		said := proto.CloneOf(source.Said)
		said.SetMessage(source.Error())
		said.ClearPosition()
		return said
	}
	var refused *Refused
	if errors.As(err, &refused) {
		return refused.Said
	}
	return (sqlite.Driver{}).Describe(err)
}

// Unreadable says why a query cannot read a connection's tables, and is empty where it can.
func Unreadable(s Source) string {
	_, files := s.DB.(filedb.Holder)
	if _, rows := s.DB.(engine.DataComparer); !files && !rows {
		return readsOthers
	}
	return UnreadableEngine(s.Engine)
}

const readsOthers = "a query across connections reads PostgreSQL, MySQL, MariaDB, SQL Server, Oracle, SQLite, data files, and Access databases, and not this one"

// UnreadableEngine is Unreadable for a connection that is not open.
func UnreadableEngine(of dbselectv1.Engine) string {
	if slices.Contains(readable, of) {
		return ""
	}
	return readsOthers
}

// readable are the files' engines, and those whose reader gives each value whole, in one form, and whose comparisons
// are known.
var readable = []dbselectv1.Engine{
	dbselectv1.Engine_ENGINE_POSTGRESQL, dbselectv1.Engine_ENGINE_MYSQL, dbselectv1.Engine_ENGINE_MARIADB,
	dbselectv1.Engine_ENGINE_SQLITE, dbselectv1.Engine_ENGINE_SQLSERVER, dbselectv1.Engine_ENGINE_ORACLE,
	dbselectv1.Engine_ENGINE_FILES, dbselectv1.Engine_ENGINE_ACCESS,
}

// sources are the open connections, each by a name of its own.
func (d *DB) sources() []Source {
	var out []Source
	taken := map[string]bool{}
	open := d.connections.Open()
	for _, s := range open {
		// One opened twice is one.
		if s.Name != "" && !taken[strings.ToLower(s.Name)] {
			taken[strings.ToLower(s.Name)] = true
			out = append(out, s)
		}
	}
	for _, s := range open {
		if s.Name != "" {
			continue
		}
		info := s.DB.Info()
		base := info.Database
		if info.File != "" {
			base = strings.TrimSuffix(filepath.Base(info.File), filepath.Ext(info.File))
		}
		base = cmp.Or(base, info.Host, "connection")
		s.Name = base
		for n := 2; taken[strings.ToLower(s.Name)]; n++ {
			s.Name = base + "_" + strconv.Itoa(n)
		}
		taken[strings.ToLower(s.Name)] = true
		out = append(out, s)
	}
	return out
}

// Sources are the connections a statement may name, each by the name it is known by there.
func (d *DB) Sources() []Source { return d.sources() }

// closed is the saved connection a name means, empty where there is none.
func (d *DB) closed(name string) string {
	saved := d.connections.Saved()
	if i, _ := meant(name, saved); i >= 0 {
		return saved[i]
	}
	return ""
}

// tableName is a table or a view of a connection.
type tableName struct {
	schema, name string
	file         filedb.Table
}

// shown is a table's name after its connection's, its schema left out where it is the connection's own.
func (t *tableName) shown(s *source) string {
	if t.schema == s.defaultSchema() {
		return t.name
	}
	return t.schema + "." + t.name
}

func (s *source) defaultSchema() string {
	if info := s.DB.Info(); info.DefaultSchema != "" {
		return info.DefaultSchema
	}
	if _, ok := s.DB.(filedb.Holder); ok {
		return sqlite.Schema
	}
	return ""
}

// SQLName is the connection's name at a place among those of all, as SQL takes it: in lower case and with underscores
// where that is the name of no other, and else in double quotes.
func SQLName(among []string, at int) string {
	plain := Slug(among[at])
	if i, err := meant(plain, among); err == nil && i == at && plainName(plain) {
		return plain
	}
	return quote(among[at])
}

// written is a table's name in a statement, quoted where SQL needs it.
func (l *lookingUp) written(s *source, t tableName) string {
	names := make([]string, len(l.sources))
	for i, of := range l.sources {
		names[i] = of.Name
	}
	out := SQLName(names, slices.Index(l.sources, s))
	parts := []string{t.schema, t.name}
	if t.schema == s.defaultSchema() {
		parts = parts[1:]
	}
	for _, p := range parts {
		if !plainName(p) {
			p = quote(p)
		}
		out += "." + p
	}
	return out
}

// plainName reports a name SQL takes without quotes, in the case it is written in.
func plainName(name string) bool {
	for i, c := range name {
		if c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return name != "" && !slices.Contains(reserved, strings.ToUpper(name))
}

// reserved are the words SQLite takes for no name.
var reserved = []string{
	"ADD", "ALL", "ALTER", "AND", "AS", "AUTOINCREMENT", "BETWEEN", "CASE", "CHECK", "COLLATE", "COMMIT", "CONSTRAINT", "CREATE",
	"CROSS", "CURRENT_DATE", "CURRENT_TIME", "CURRENT_TIMESTAMP", "DEFAULT", "DEFERRABLE", "DELETE", "DISTINCT", "DROP", "ELSE", "ESCAPE",
	"EXCEPT", "EXISTS", "FOREIGN", "FROM", "FULL", "GROUP", "HAVING", "IN", "INDEX", "INNER", "INSERT", "INTERSECT", "INTO", "IS",
	"ISNULL", "JOIN", "LEFT", "LIMIT", "NATURAL", "NOT", "NOTHING", "NOTNULL", "NULL", "ON", "OR", "ORDER", "OUTER", "PRIMARY",
	"REFERENCES", "RETURNING", "RIGHT", "SELECT", "SET", "TABLE", "THEN", "TO", "TRANSACTION", "UNION", "UNIQUE", "UPDATE", "USING",
	"VALUES", "WHEN", "WHERE",
}

// known are a connection's tables as they were last listed.
func (d *DB) known(id string) []tableName {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.listed[id]
}

// tables lists a connection's tables, anew where it has not before.
func (d *DB) tables(ctx context.Context, s *source, anew bool) ([]tableName, error) {
	if s.files != nil {
		return s.fileTables(ctx, anew)
	}
	if known := d.known(s.ID); known != nil && !anew {
		return known, nil
	}
	schemas, err := s.DB.Catalog(ctx, false)
	if err != nil {
		return nil, err
	}
	d.keep(s.ID, schemas)
	return d.known(s.ID), nil
}

func (d *DB) keep(id string, schemas []*dbselectv1.Schema) {
	listed := []tableName{}
	for _, schema := range schemas {
		for _, r := range schema.GetRelations() {
			listed = append(listed, tableName{schema: schema.GetName(), name: r.GetName()})
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.listed[id] = listed
}

// fileTables are the tables of files, and anew, all there will be once a file still being read is read.
func (s *source) fileTables(ctx context.Context, anew bool) ([]tableName, error) {
	if of, ok := s.files.(filedb.Growing); ok && anew {
		for more := true; more; {
			var err error
			if more, err = of.Grown(ctx, len(s.files.Tables())); err != nil {
				return nil, err
			}
		}
	}
	var out []tableName
	for _, t := range s.files.Tables() {
		schema := sqlite.Schema
		if p, ok := t.(filedb.Placed); ok {
			schema = p.Schema()
		}
		if anew && len(t.Columns()) == 0 {
			// A file's columns are not known before its first rows are read.
			if t.Ready(ctx) != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		if len(t.Columns()) > 0 {
			out = append(out, tableName{schema: schema, name: t.Name(), file: t})
		}
	}
	return out, nil
}

// table is the one that the parts of a name after its connection's mean, nil for none.
func (s *source) table(tables []tableName, parts []string) (*tableName, error) {
	schema, name := s.defaultSchema(), parts[len(parts)-1]
	if len(parts) == 2 {
		schema = parts[0]
	}
	for _, same := range []func(a, b string) bool{func(a, b string) bool { return a == b }, strings.EqualFold} {
		var found *tableName
		for i := range tables {
			t := &tables[i]
			if !same(t.schema, schema) || !same(t.name, name) {
				// A table of another schema goes by both names in one where a connection is a schema itself.
				if len(parts) != 1 || !same(t.schema+"."+t.name, name) {
					continue
				}
			}
			if found != nil {
				return nil, &NameError{Message: fmt.Sprintf("%s has %s and %s: write the name in double quotes, in its own case", s.Name, quote(found.name), quote(t.name))}
			}
			found = t
		}
		if found != nil {
			return found, nil
		}
	}
	return nil, nil
}

// missing says that a connection has no such table, and where there is one of its name.
func (l *lookingUp) missing(s *source, parts []string) error {
	name := parts[len(parts)-1]
	var has []string
	tables := l.db.known(s.ID)
	if s.files != nil {
		tables, _ = s.fileTables(context.Background(), false)
	}
	for _, t := range tables {
		if strings.EqualFold(t.name, name) {
			has = append(has, l.written(s, t))
		}
	}
	if of, ok := s.files.(filedb.Explaining); ok && len(has) == 0 {
		if why := of.Missing(strings.Join(parts, ".")); why != nil {
			return &NameError{Message: s.Name + ": " + why.Error()}
		}
	}
	message := fmt.Sprintf("%s has no table or view %s", s.Name, strings.Join(parts, "."))
	if len(parts) == 1 && s.defaultSchema() != "" && s.files == nil {
		message += " in " + s.defaultSchema()
	}
	if len(has) > 0 {
		message += ": write " + strings.Join(has[:min(len(has), 4)], " or ")
	}
	return &NameError{Message: message}
}
