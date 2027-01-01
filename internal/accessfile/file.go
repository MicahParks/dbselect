package accessfile

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/text/encoding"

	"github.com/MicahParks/dbselect/internal/codepage"
	"github.com/MicahParks/dbselect/internal/infile"
)

// File is an open database.
type File struct {
	Version Version
	// Encryption names how it is encrypted, empty where it is not.
	Encryption string
	// Tables are the customer's own, by name, each followed by those of its columns that keep values apart.
	Tables        []*Table
	Linked        []Linked
	Relationships []Relationship
	Queries       []Query
	Objects       Objects
	// Problems are what could not be read of what is not a table.
	Problems []string

	layout   *layout
	encoding encoding.Encoding
	pages    *pages
	defined  uint32
	// kept is how much of the system tables' values is held.
	kept int64
}

// Linked is a table that is in another file or database, which is never opened.
type Linked struct {
	Name string
	// Table is its name there, and File or Connect where that is. No password is in them.
	Table, File, Connect string
	// ODBC is one in a database, not a file.
	ODBC bool
}

// Where says where a linked table is.
func (l *Linked) Where() string {
	switch {
	case l.File != "" && l.Connect != "":
		return l.File + " (" + strings.TrimSuffix(l.Connect, ";") + ")"
	case l.File != "":
		return l.File
	}
	return l.Connect
}

// Relationship is one between two tables, a row of From having many of To, or one.
type Relationship struct {
	Name                   string
	From, To               string
	FromColumns, ToColumns []string
	OneToOne               bool
	// Enforced is where Access lets no row of To point at none of From.
	Enforced                               bool
	CascadeUpdate, CascadeDelete, SetsNull bool
}

// Objects are how many there are of what is only in Access, and Hidden the queries behind its forms and reports.
type Objects struct {
	Forms, Reports, Macros, Modules, Pages, Hidden int
}

// Open opens a file for reading alone, by its path. password is ignored where there is none on it.
func Open(ctx context.Context, path, password string) (*File, error) {
	file, _, err := infile.Open(path)
	if err != nil {
		return nil, err
	}
	f, err := open(ctx, path, file, password)
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	return f, nil
}

func open(ctx context.Context, path string, file *os.File, password string) (*File, error) {
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	head := make([]byte, headSize)
	if _, err := io.ReadFull(file, head); err != nil {
		return nil, errors.New("it is not an Access database: it is too short")
	}
	l, err := layoutOf(head)
	if err != nil {
		return nil, err
	}
	f := &File{Version: l.version, layout: l, pages: newPages(path, file, info, l.pageSize)}
	first, err := f.pages.page(0)
	if err != nil {
		return nil, damaged("it is cut short: not even its first page is whole")
	}
	if f.Encryption, err = f.unlock(first, password); err != nil {
		return nil, err
	}
	if f.pages.decrypt != nil {
		// The first pages were read as they are.
		f.pages.forget()
	}
	if l.version == Access97 {
		if f.encoding, err = codepage.Encoding(u16(first, codePageAt)); err != nil {
			return nil, err
		}
	}
	if err := f.catalog(ctx); err != nil {
		return nil, err
	}
	return f, f.pages.changed()
}

// Close closes the file.
func (f *File) Close() error { return f.pages.file.Close() }

// Changed is a ChangedError where the file is no longer what was opened.
func (f *File) Changed() error { return f.pages.changed() }

// Size is how large the file is.
func (f *File) Size() int64 { return f.pages.info.Size() }

// Users is the file Access keeps beside a database while someone has it open, empty where there is none.
func Users(path string) string {
	dot := strings.LastIndexByte(path, '.')
	if dot < 0 {
		return ""
	}
	lock := ".ldb"
	if strings.HasPrefix(strings.ToLower(path[dot:]), ".acc") {
		lock = ".laccdb"
	}
	if _, err := os.Stat(path[:dot] + lock); err != nil {
		return ""
	}
	return path[:dot] + lock
}

const (
	catalogPage = 2
	pageOfID    = 0xffffff
	// maxObjects is how many objects Access lets a file have, and more than it does.
	maxObjects = 1 << 16
	// maxKept is what the texts and properties of the file's objects may take in all.
	maxKept = 256 << 20
)

// keeps counts what an open holds of the system tables. Any number of rows may name one long value, so more than the
// file has room for is not Access's: a character takes three bytes at most for its one or two in the file.
func (f *File) keeps(values ...[]byte) error {
	for _, v := range values {
		f.kept += int64(len(v))
	}
	if f.kept > min(maxKept, 3*f.Size()) {
		return damaged("the texts of its tables, queries, and relationships are longer than the file")
	}
	return nil
}

// The kinds of object, by the catalog's Type.
const (
	objectTable      = 1
	objectContainer  = 3
	objectLinkedODBC = 4
	objectQuery      = 5
	objectLinked     = 6
	objectForm       = -32768
	objectReport     = -32764
	objectMacro      = -32766
	objectModule     = -32761
	objectPage       = -32756

	flagSystem   = 0x80000002
	flagHidden   = 0x08
	rootID       = 0x0f000000
	tablesFolder = "Tables"
)

// object is a row of the catalog.
type object struct {
	id, parent              int64
	name                    string
	kind, flags             int64
	props, owner            []byte
	database, foreign, link string
}

func (o *object) page() uint32 { return uint32(o.id & pageOfID) }

// rowsOf reads a system table whole, by its columns' names in lower case.
func (f *File) rowsOf(ctx context.Context, t *Table, each func(get func(string) Value) error) error {
	at := map[string]int{}
	for i, c := range t.Columns {
		at[strings.ToLower(c.Name)] = i
	}
	rows, err := t.Rows(ctx, 0)
	if err != nil {
		return err
	}
	for rows.Next(ctx) {
		get := func(name string) Value {
			if i, ok := at[name]; ok {
				return rows.Value(i)
			}
			return Value{}
		}
		if err := each(get); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (f *File) objects(ctx context.Context) ([]object, error) {
	catalog, err := f.table("MSysObjects", catalogPage, nil)
	if err != nil {
		return nil, err
	}
	var out []object
	err = f.rowsOf(ctx, catalog, func(get func(string) Value) error {
		if err := f.keeps(get("name").Bytes, get("database").Bytes, get("foreignname").Bytes, get("connect").Bytes); err != nil {
			return err
		}
		o := object{
			id: get("id").Whole, parent: get("parentid").Whole, kind: get("type").Whole, flags: get("flags").Whole,
			name: string(get("name").Bytes), database: string(get("database").Bytes), foreign: string(get("foreignname").Bytes), link: string(get("connect").Bytes),
		}
		if o.kind == objectTable && o.flags&flagSystem == 0 {
			o.owner = slices.Clone(get("owner").Bytes)
			o.props = slices.Clone(get("lvprop").Bytes)
			if err := f.keeps(o.owner, o.props); err != nil {
				return err
			}
		}
		if out = append(out, o); len(out) > maxObjects {
			return damaged("it has more objects than Access lets a file have")
		}
		return nil
	})
	return out, err
}

func (f *File) catalog(ctx context.Context) error {
	objects, err := f.objects(ctx)
	if err != nil {
		return err
	}
	tables := int64(0)
	for _, o := range objects {
		if o.parent == rootID && o.kind == objectContainer && strings.EqualFold(o.name, tablesFolder) {
			tables = o.id
		}
	}
	if tables == 0 {
		return damaged("its list of tables is not in its catalog")
	}
	system := map[string]*object{}
	byPage := map[uint32]*object{}
	var own, queries []*object
	for i := range objects {
		if err := ctx.Err(); err != nil {
			return err
		}
		o := &objects[i]
		switch o.kind {
		case objectTable:
			if o.parent != tables {
				continue
			}
			if byPage[o.page()] != nil {
				return damaged("two of its tables are one")
			}
			byPage[o.page()] = o
			if o.flags&flagSystem != 0 {
				system[strings.ToLower(o.name)] = o
			} else {
				own = append(own, o)
			}
		case objectLinked, objectLinkedODBC:
			f.Linked = append(f.Linked, Linked{Name: o.name, Table: o.foreign, File: Redact(o.database), Connect: Redact(o.link), ODBC: o.kind == objectLinkedODBC})
		case objectQuery:
			queries = append(queries, o)
		case objectForm:
			f.Objects.Forms++
		case objectReport:
			f.Objects.Reports++
		case objectMacro:
			f.Objects.Macros++
		case objectModule:
			f.Objects.Modules++
		case objectPage:
			f.Objects.Pages++
		}
	}
	if err := f.barred(ctx, own, system["msysaces"]); err != nil {
		return err
	}
	names := map[string]bool{}
	for _, o := range own {
		names[strings.ToLower(o.name)] = true
	}
	slices.SortStableFunc(own, func(a, b *object) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
	slices.SortStableFunc(f.Linked, func(a, b Linked) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	apart, apartErr := f.apart(ctx, system["msyscomplexcolumns"])
	for _, o := range own {
		if err := ctx.Err(); err != nil {
			return err
		}
		t := f.ownTable(o)
		f.Tables = append(f.Tables, t)
		for i, c := range t.Columns {
			if c.Type != Complex {
				continue
			}
			child, err := f.child(t, i, apart, byPage)
			if err = cmpErr(apartErr, err); err != nil {
				child = &Table{Role: Unknown, file: f, turn: make(chan struct{}, 1), measured: true, err: err}
			}
			child.Of, child.OfColumn = t, i
			child.Name = unused(names, t.Name+"_"+c.Name)
			f.Tables = append(f.Tables, child)
		}
	}
	if o := system["msysrelationships"]; o != nil {
		if err := f.relationships(ctx, o); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			f.Problems = append(f.Problems, fmt.Sprintf("Its relationships can't be read: %v", err))
		}
	}
	if o := system["msysqueries"]; o != nil && len(queries) > 0 {
		if err := f.queries(ctx, o, queries); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			f.Problems = append(f.Problems, fmt.Sprintf("Its saved queries can't be read: %v", err))
		}
	}
	return nil
}

func cmpErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// ownTable is a table of the customer's. One whose definition cannot be read is listed, and says why it has no rows.
func (f *File) ownTable(o *object) *Table {
	props, err := f.properties(o.props)
	if err != nil {
		f.Problems = append(f.Problems, fmt.Sprintf("What the table %s says of its columns can't be read: %v", o.name, err))
	}
	t, err := f.table(o.name, o.page(), props)
	if err != nil {
		t = &Table{Name: o.name, file: f, turn: make(chan struct{}, 1), measured: true, err: err}
	}
	t.Hidden = o.flags&flagHidden != 0
	return t
}

// unused is a name no table has, which it then has.
func unused(names map[string]bool, name string) string {
	out := name
	for n := 2; names[strings.ToLower(out)]; n++ {
		out = name + "_" + strconv.Itoa(n)
	}
	names[strings.ToLower(out)] = true
	return out
}

// apartColumn is a column whose values are in a table of their own, by the number the column names.
type apartColumn struct{ table, flat, kind uint32 }

func (f *File) apart(ctx context.Context, o *object) (map[uint32]apartColumn, error) {
	out := map[uint32]apartColumn{}
	if o == nil {
		return out, nil
	}
	t, err := f.table(o.name, o.page(), nil)
	if err != nil {
		return nil, err
	}
	return out, f.rowsOf(ctx, t, func(get func(string) Value) error {
		number := func(name string) uint32 { return uint32(get(name).Whole & pageOfID) }
		out[uint32(get("complexid").Whole)] = apartColumn{table: number("conceptualtableid"), flat: number("flattableid"), kind: number("complextypeobjectid")}
		return nil
	})
}

const (
	kindAttachment = "msyscomplextype_attachment"
	kindHistory    = "msyscomplextypevh_"
	kindPrefix     = "msyscomplextype_"
)

// child is the table that has the values of a column of another.
func (f *File) child(t *Table, column int, apart map[uint32]apartColumn, byPage map[uint32]*object) (*Table, error) {
	c := &t.Columns[column]
	at, ok := apart[c.complex]
	if !ok || at.table != t.page {
		return nil, damaged("the values of the column %s are not where it says", c.Name)
	}
	kind, flat := byPage[at.kind], byPage[at.flat]
	if kind == nil || flat == nil {
		return nil, damaged("the values of the column %s are not where it says", c.Name)
	}
	of, err := f.table(kind.name, at.kind, nil)
	if err != nil {
		return nil, err
	}
	child, err := f.table(flat.name, at.flat, nil)
	if err != nil {
		return nil, err
	}
	name := strings.ToLower(kind.name)
	switch {
	case name == kindAttachment:
		child.Role = Attachments
	case strings.HasPrefix(name, kindHistory):
		child.Role = History
	case strings.HasPrefix(name, kindPrefix) && len(of.Columns) == 1:
		child.Role = Values
	default:
		child.Role = Unknown
	}
	values := map[string]bool{}
	for _, v := range of.Columns {
		values[strings.ToLower(v.Name)] = true
	}
	// Whose each value is comes second, after the value's own number, and then the value.
	id, link := -1, -1
	var rest []int
	for i := range child.Columns {
		v := &child.Columns[i]
		switch {
		case values[strings.ToLower(v.Name)]:
			rest = append(rest, i)
			v.attached = child.Role == Attachments && v.Type == OLE
		case v.Auto && id < 0:
			id = i
		case v.Type == Long && (link < 0 || v.owner):
			link = i
		}
	}
	if link < 0 || len(rest) == 0 {
		return nil, damaged("the values of the column %s do not say whose they are", c.Name)
	}
	order := []int{link}
	if id >= 0 {
		order = []int{id, link}
	}
	order = append(order, rest...)
	columns, moved := make([]Column, len(order)), map[int]int{}
	for to, from := range order {
		columns[to], moved[from] = child.Columns[from], to
	}
	child.Link = moved[link]
	child.Columns = columns
	child.Indexes = slices.DeleteFunc(child.Indexes, func(i Index) bool {
		return slices.ContainsFunc(i.Columns, func(c IndexColumn) bool { _, ok := moved[c.Column]; return !ok })
	})
	for i := range child.Indexes {
		for n := range child.Indexes[i].Columns {
			to := &child.Indexes[i].Columns[n]
			to.Column = moved[to.Column]
		}
	}
	return child, nil
}

const (
	relationOneToOne      = 0x1
	relationNotEnforced   = 0x2
	relationCascadeUpdate = 0x100
	relationCascadeDelete = 0x1000
	relationSetsNull      = 0x2000
	// maxRelationColumns is how many columns a relationship is on.
	maxRelationColumns = 10
)

func (f *File) relationships(ctx context.Context, o *object) error {
	t, err := f.table(o.name, o.page(), nil)
	if err != nil {
		return err
	}
	at := map[string]int{}
	err = f.rowsOf(ctx, t, func(get func(string) Value) error {
		if err := f.keeps(get("szrelationship").Bytes, get("szreferencedobject").Bytes, get("szobject").Bytes, get("szreferencedcolumn").Bytes, get("szcolumn").Bytes); err != nil {
			return err
		}
		name := string(get("szrelationship").Bytes)
		nth, count, flags := get("icolumn").Whole, get("ccolumn").Whole, get("grbit").Whole
		if count < 1 || count > maxRelationColumns || nth < 0 || nth >= count {
			return damaged("the relationship %s is on %d columns", name, count)
		}
		i, ok := at[name]
		if !ok {
			i = len(f.Relationships)
			at[name] = i
			f.Relationships = append(f.Relationships, Relationship{
				Name: name, From: string(get("szreferencedobject").Bytes), To: string(get("szobject").Bytes),
				FromColumns: make([]string, count), ToColumns: make([]string, count),
				OneToOne: flags&relationOneToOne != 0, Enforced: flags&relationNotEnforced == 0,
				CascadeUpdate: flags&relationCascadeUpdate != 0, CascadeDelete: flags&relationCascadeDelete != 0, SetsNull: flags&relationSetsNull != 0,
			})
		}
		r := &f.Relationships[i]
		if int(nth) >= len(r.FromColumns) {
			return damaged("the relationship %s is on %d columns", name, count)
		}
		r.FromColumns[nth], r.ToColumns[nth] = string(get("szreferencedcolumn").Bytes), string(get("szcolumn").Bytes)
		return nil
	})
	if err != nil {
		f.Relationships = nil
		return err
	}
	// Access keeps relationships among its own tables too.
	f.Relationships = slices.DeleteFunc(f.Relationships, func(r Relationship) bool {
		return strings.HasPrefix(strings.ToLower(r.From), "msys") && strings.HasPrefix(strings.ToLower(r.To), "msys")
	})
	slices.SortStableFunc(f.Relationships, func(a, b Relationship) int { return strings.Compare(a.Name, b.Name) })
	return nil
}

// secrets are the parts of an ODBC connection that hold a password, its value in braces or up to the next semicolon. In
// a query's text a connection is in brackets, and one that a name or a space follows is a password's own.
var secrets, secretsInSQL = secretsTo(`[^;]`), secretsTo(`(?:[^;\]]|\][^.\s;,)\]])`)

func secretsTo(end string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)((?:^|[;\s\[])[a-z ]*(?:pwd|password|passwd|secret|token)\s*=\s*)(\{(?:[^}]|\}\})*\}?|"[^"]*"?|` + end + `*)`)
}

// Redact takes the passwords out of the text of a connection, and RedactSQL out of a query's.
func Redact(s string) string { return secrets.ReplaceAllString(s, "${1}…") }

func RedactSQL(s string) string { return secretsInSQL.ReplaceAllString(s, "${1}…") }
