package bakfile

import (
	"cmp"
	"slices"
)

type addedKey struct {
	rowset int64
	column int32
}

type tableIndex struct {
	id, status int32
	name       string
	kind       byte
	columns    []indexColumn
}

type indexColumn struct {
	column   int32
	order    int
	down     bool
	included bool
	// sorts is the column's place in the order a columnstore is kept in, 0 where it has none.
	sorts int
}

type foreignKey struct {
	target  int32
	columns [][3]int32
}

// extras are what the catalog says beside where the rows are.
type extras struct {
	indexes map[[2]int32]*tableIndex
	byTable map[int32][]*tableIndex
	// texts are what is written in T-SQL: a module's by its number and 0, a default's and a check's alike, and a computed
	// column's by its table's and its own.
	texts, computed, filters map[[2]int32]string
	encrypted                map[[2]int32]bool
	masks                    map[[2]int32]*mask
	added                    map[addedKey][]byte
	foreign                  map[int32]*foreignKey
	defaults                 map[[2]int32]int32
	identity                 map[[2]int32][]byte
	aliases                  map[int32]string
	synonyms                 map[int32]string
	// history is the table that keeps the old rows of another, by that one, and historyOf the other way.
	history, historyOf map[int32]int32
	children           map[int32][]*object
	// comments are those of a table, by its number and 0, and of its columns.
	comments map[[2]int32]string
}

func (c *catalog) readExtras() (*extras, error) {
	x := &extras{
		indexes: map[[2]int32]*tableIndex{}, byTable: map[int32][]*tableIndex{}, texts: map[[2]int32]string{}, computed: map[[2]int32]string{},
		filters: map[[2]int32]string{}, encrypted: map[[2]int32]bool{}, added: map[addedKey][]byte{}, foreign: map[int32]*foreignKey{},
		defaults: map[[2]int32]int32{}, identity: map[[2]int32][]byte{}, aliases: map[int32]string{}, synonyms: map[int32]string{},
		children: map[int32][]*object{}, comments: map[[2]int32]string{}, masks: map[[2]int32]*mask{}, history: map[int32]int32{},
		historyOf: map[int32]int32{},
	}
	for _, id := range c.order {
		if o := c.objects[id]; o.parent != 0 {
			x.children[o.parent] = append(x.children[o.parent], o)
		}
	}
	pair := func(r *systemRow, a, b string) [2]int32 { return [2]int32{int32(r.number(a)), int32(r.number(b))} }
	own := func(id int32) bool { o := c.objects[id]; return o != nil && o.status&1 == 0 }
	err := c.table("sysidxstats", func(r *systemRow) error {
		at := pair(r, "id", "indid")
		index := &tableIndex{id: at[1], status: int32(r.number("status")), kind: byte(r.number("type"))}
		if index.status&1 == 0 || index.status&0x04000100 != 0 || !own(at[0]) {
			return nil
		}
		index.name = r.text("name")
		x.indexes[at] = index
		x.byTable[at[0]] = append(x.byTable[at[0]], index)
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("sysiscols", func(r *systemRow) error {
		status := r.number("status")
		index := x.indexes[pair(r, "idmajor", "idminor")]
		if index == nil || status&2 == 0 {
			return nil
		}
		index.columns = append(index.columns, indexColumn{
			int32(r.number("intprop")), int(r.number("tinyprop1")), status&4 != 0, status&0x10 != 0, int(r.number("tinyprop4")),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, index := range x.indexes {
		slices.SortStableFunc(index.columns, func(a, b indexColumn) int { return cmp.Compare(a.order, b.order) })
	}
	err = c.table("sysobjvalues", func(r *systemRow) error {
		at := pair(r, "objid", "subobjid")
		class := r.number("valclass")
		if !own(at[0]) {
			return nil
		}
		into := map[int64]map[[2]int32]string{1: x.texts, 2: x.computed, 66: x.filters}[class]
		switch {
		case class == 115 && r.number("valnum") == 0:
			x.encrypted[at] = true
		case class == 120 && r.number("valnum") >= 0 && r.number("valnum") <= 3:
			return x.mask(at, int(r.number("valnum")), r.bytes("value"))
		case class == 4 && r.number("valnum") == 0:
			if of, v, err := variant(r.bytes("value")); err == nil && of.kind == typeNvarchar {
				x.synonyms[at[0]] = wide(v)
			}
		case into != nil && r.number("valnum") <= 1:
			text, err := moduleText(r.bytes("value"), r.bytes("imageval"))
			if err != nil {
				return err
			}
			into[at] = text
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("sysseobjvalues", func(r *systemRow) error {
		if r.number("valclass") == 1 && r.number("valnum") == 0 {
			if v := r.bytes("value"); v != nil {
				x.added[addedKey{r.number("id"), int32(r.number("subid"))}] = slices.Clone(v)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("syssingleobjrefs", func(r *systemRow) error {
		class := r.number("class")
		if class == 112 {
			keeps, of := int32(r.number("depid")), int32(r.number("indepid"))
			x.history[of], x.historyOf[keeps] = keeps, of
		}
		if class != 28 && class != 29 {
			return nil
		}
		at, to := pair(r, "depid", "depsubid"), pair(r, "indepid", "indepsubid")
		f := x.foreign[at[0]]
		if f == nil {
			f = &foreignKey{}
			x.foreign[at[0]] = f
		}
		i := slices.IndexFunc(f.columns, func(c [3]int32) bool { return c[0] == at[1] })
		if i < 0 {
			i = len(f.columns)
			f.columns = append(f.columns, [3]int32{at[1]})
		}
		if class == 29 {
			f.target = to[0]
		}
		f.columns[i][class-27] = to[1]
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, f := range x.foreign {
		slices.SortFunc(f.columns, func(a, b [3]int32) int { return cmp.Compare(a[0], b[0]) })
	}
	err = c.table("syscolpars", func(r *systemRow) error {
		at := pair(r, "id", "colid")
		if r.number("number") != 0 || !own(at[0]) {
			return nil
		}
		if d := int32(r.number("dflt")); d != 0 {
			x.defaults[at] = d
		}
		if r.number("status")&columnIdentity != 0 {
			x.identity[at] = slices.Clone(r.bytes("idtval"))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = c.table("sysxprops", func(r *systemRow) error {
		if r.number("class") != 1 || r.text("name") != "MS_Description" {
			return nil
		}
		of, v, err := variant(r.bytes("value"))
		if err != nil {
			return nil //nolint:nilerr // A comment of another form is none that is shown.
		}
		switch of.kind {
		case typeNvarchar, typeNchar:
			x.comments[pair(r, "id", "subid")] = wide(v)
		case typeVarchar, typeChar:
			if text, err := appendText(nil, v, of.collation); err == nil {
				x.comments[pair(r, "id", "subid")] = string(text)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return x, c.table("sysscalartypes", func(r *systemRow) error {
		if id := int32(r.number("id")); id > 256 {
			x.aliases[id] = r.text("name")
		}
		return nil
	})
}

// mask keeps one value of a column's mask: its function first, and then each of its arguments.
func (x *extras) mask(at [2]int32, number int, value []byte) error {
	if len(value) == 0 {
		return nil
	}
	of, v, err := variant(value)
	if err != nil {
		return err
	}
	m := x.masks[at]
	if m == nil {
		m = &mask{}
		x.masks[at] = m
	}
	if number > 0 {
		m.arguments[number-1] = argument{of.kind, slices.Clone(v)}
	} else if of.kind == typeInt && len(v) == 4 {
		m.function = int64(i32(v, 0))
	}
	return nil
}

// moduleText is code as it is stored: in one byte a letter where it can be, and else in two.
func moduleText(flags, b []byte) (string, error) {
	if len(flags) > 0 {
		c, v, err := variant(flags)
		if err != nil {
			return "", err
		}
		if c.kind == typeInt && len(v) == 4 && u32(v, 0)&2 != 0 {
			out := make([]rune, len(b))
			for i, letter := range b {
				out[i] = rune(letter)
			}
			return string(out), nil
		}
	}
	return string(appendWide(nil, b)), nil
}

// assembled are the kinds of code that is an assembly's: a procedure, two kinds of function, an aggregate, a trigger.
var assembled = []string{"PC", "FS", "FT", "AF", "TA"}

func (x *extras) module(c *catalog, o *object, schema string) *Module {
	m := &Module{Schema: schema, Name: o.name, Text: x.texts[[2]int32{o.id, 0}]}
	switch o.kind {
	case "V":
		m.Kind = View
	case "SO":
		m.Kind = Sequence
		return m
	case "SN":
		m.Kind, m.Text = Synonym, x.synonyms[o.id]
		return m
	case "PC":
		m.Kind = Procedure
	case "P":
		m.Kind = Procedure
		// A procedure is one of a group by its number, which is 1.
		m.Text = cmp.Or(m.Text, x.texts[[2]int32{o.id, 1}])
	case "TR", "TA":
		m.Kind, m.Disabled = Trigger, o.status&objectDisabled != 0
		if on := c.objects[o.parent]; on != nil {
			m.On = on.name
		}
	default:
		m.Kind = Function
	}
	switch {
	case slices.Contains(assembled, o.kind):
		m.Unread = "it is code of an assembly, and not SQL"
	case o.status&0x10000 != 0:
		m.Text, m.Unread = "", "it was made WITH ENCRYPTION, so its definition is encrypted in the backup"
	case m.Text == "":
		m.Unread = "its text is not in the backup"
	}
	return m
}
