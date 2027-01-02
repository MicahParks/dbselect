package datacompare

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/engine"
)

// lineBytes is about how long a script's line grows before a list goes on in the next: SQL*Plus drops a line past
// 2,499 characters.
const lineBytes = 1000

// statement is one being written, its values parameters, or literals in a script.
type statement struct {
	d      engine.DataDialect
	script bool
	args   []any
	err    error
}

// given is what the target is given of a row's value at place i. It is an error where the target would keep another
// and say nothing, but for what a trigger may see to.
func (st *statement) given(w *work, o *op, i int) []byte {
	c := w.t.column(i)
	v := c.pair.written(o.source[i])
	switch {
	case v == nil && !c.Target.Nullable && len(w.t.Target.Triggers) == 0:
		st.err = errors.Join(st.err, fmt.Errorf("%s is NOT NULL, and would be NULL", c.Target.Name))
	case v != nil && c.Target.Refuse != nil:
		if err := c.Target.Refuse(v); err != nil {
			st.err = errors.Join(st.err, fmt.Errorf("%s cannot hold %s: %w", c.Target.Name, quoted(c.Target, v), err))
		}
	}
	return v
}

func quoted(c *engine.DataColumn, v []byte) string {
	if v == nil {
		return "NULL"
	}
	return strconv.Quote(cut(showText(c, v, 80), 80))
}

// list joins parts, in a script over as many lines as keep each short.
func (st *statement) list(parts []string, sep string) string {
	if !st.script {
		return strings.Join(parts, sep)
	}
	var b strings.Builder
	line := 0
	for i, part := range parts {
		if i > 0 {
			if b.WriteString(sep); line+len(part) > lineBytes {
				b.WriteByte('\n')
				line = 0
			}
		}
		b.WriteString(part)
		if at := strings.LastIndexByte(part, '\n'); at >= 0 {
			line = len(part) - at
		} else {
			line += len(part)
		}
	}
	return b.String()
}

// matched is a value a column is compared with.
func (st *statement) matched(c *engine.DataColumn, v []byte) string {
	if c.Match == nil {
		return st.value(c, v)
	}
	bare := *c
	bare.Write = nil
	return c.Match(st.value(&bare, v))
}

func (st *statement) value(c *engine.DataColumn, v []byte) string {
	if st.script {
		if v == nil {
			return "NULL"
		}
		literal, err := st.d.Literal(*c, v)
		st.err = errors.Join(st.err, err)
		return literal
	}
	switch {
	case v == nil && (c.Write != nil || st.d.InsertBatch > 1):
		// A parameter of no type is not every type's NULL.
		return "NULL"
	case v == nil:
		st.args = append(st.args, nil)
	case c.Arg != nil:
		arg, err := c.Arg(v)
		st.err = errors.Join(st.err, err)
		st.args = append(st.args, arg)
	case c.Type.Kind == engine.KindBytes:
		st.args = append(st.args, v)
	default:
		st.args = append(st.args, string(v))
	}
	return render(c.Write, st.d.Param(len(st.args)))
}

func (st *statement) where(w *work, keys [][][]byte) string { return st.whereOf(w, "", keys) }

// whereOf matches the rows of the keys, in the table or as alias names it.
func (st *statement) whereOf(w *work, alias string, keys [][][]byte) string {
	columns := make([]*engine.DataColumn, len(w.t.keys))
	names := make([]string, len(w.t.keys))
	for i, k := range w.t.keys {
		columns[i] = w.t.column(k).Target
		if names[i] = st.d.Quote(columns[i].Name); alias != "" {
			names[i] = alias + "." + names[i]
		}
	}
	if len(columns) == 1 {
		values := make([]string, len(keys))
		for i, key := range keys {
			values[i] = st.matched(columns[0], key[0])
		}
		if len(values) == 1 {
			return st.d.Equals(names[0], columns[0].By, values[0])
		}
		return st.d.OneOf(names[0], columns[0].By, values, st.list)
	}
	rows := make([]string, len(keys))
	for i, key := range keys {
		eq := make([]string, len(key))
		for n, v := range key {
			eq[n] = st.d.Equals(names[n], columns[n].By, st.matched(columns[n], v))
		}
		rows[i] = strings.Join(eq, " AND ")
	}
	if len(rows) == 1 {
		return rows[0]
	}
	return "(" + st.list(rows, ") OR (") + ")"
}

func (st *statement) done(sql string) (engine.DataStatement, error) {
	return engine.DataStatement{SQL: sql, Args: st.args}, st.err
}
