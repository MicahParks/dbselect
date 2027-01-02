package datacompare

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/editbook"
	"github.com/MicahParks/dbselect/internal/engine"
)

// EditExport is a table's rows to write as a workbook that is to be edited and brought back.
type EditExport struct {
	Table   string
	Filters []*dbselectv1.ColumnFilter
	Where   string
}

// LeftOut is a column an export has no cells for, and why.
type LeftOut struct{ Column, Why string }

// identity tells a database from another to who can name it and has the salt, and says nothing of where it is.
func identity(i engine.Info, salt string) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\n%s\n%s\n%d\n%s\n%s", salt, i.Engine, strings.ToLower(i.Host), i.Port, i.Database, i.File))
	return hex.EncodeToString(sum[:12])
}

// Here reports an export of the table that it is compared with, by its database and its name.
func (p *Plan) Here(t *Table) bool {
	return t.Exported.Database == identity(p.Target.DB.Info(), t.Exported.Salt) && t.Exported.Schema == p.Target.Schema && t.Exported.Table == t.Target.Name
}

// ErrNoKey is an export of a table whose rows nothing names.
var ErrNoKey = errors.New("the table has no primary key, so an edited row could not be told from another")

// Export writes the rows as a compare reads them, all of one moment where the engine can hold one. hidden says why they
// may not be every row.
func Export(ctx context.Context, from Side, what EditExport, to io.Writer, progress func(rows int)) (rows int, left []LeftOut, hidden string, err error) {
	db := from.database()
	table, err := db.DataTable(ctx, from.Schema, what.Table)
	if err != nil {
		return 0, nil, "", err
	}
	if len(table.Key) == 0 {
		return 0, nil, "", ErrNoKey
	}
	table = table.ForFile()
	salt := rand.Text()
	of := editbook.Table{Engine: db.Info().Engine.String(), Database: identity(db.Info(), salt), Salt: salt, Schema: from.Schema, Name: table.Name, At: time.Now().UTC().Truncate(time.Second)}
	t := &Table{Target: &table}
	var bytes []bool
	for i := range table.Columns {
		c := &table.Columns[i]
		key := false
		for _, k := range table.Key {
			key = key || k == c.Name
		}
		why := c.Computed
		switch {
		case c.Type.Kind == engine.KindNone:
			why = c.Type.Why
		case why == "" && c.Fixed != "" && !key:
			why = c.Fixed
		}
		if why != "" {
			if key {
				return 0, nil, "", fmt.Errorf("the key's column %s cannot be exported: %s", c.Name, why)
			}
			left = append(left, LeftOut{Column: c.Name, Why: why})
			of.Left = append(of.Left, c.Name)
			continue
		}
		t.compared = append(t.compared, len(t.Columns))
		t.Columns = append(t.Columns, Column{Target: c})
		of.Columns = append(of.Columns, editbook.Column{Name: c.Name, Kind: c.Type.Kind, Own: c.Type.Own, Key: key})
		bytes = append(bytes, c.Type.Kind == engine.KindBytes)
	}
	for _, k := range table.Key {
		for i, c := range of.Columns {
			if c.Name == k {
				t.keys = append(t.keys, i)
			}
		}
	}
	d := db.DataDialect().Dialect
	if f, ok := db.(interface {
		Filtered(ctx context.Context, schema, name string, filters []*dbselectv1.ColumnFilter) (engine.Dialect, error)
	}); ok {
		if d, err = f.Filtered(ctx, from.Schema, table.Name, what.Filters); err != nil {
			return 0, nil, "", err
		}
	}
	where, args, err := d.Predicate(what.Filters, what.Where)
	if err != nil {
		return 0, nil, "", err
	}
	of.Part = where != "" || table.Hidden != ""
	st, columns := t.read(from, false, t.keys, where)
	for _, a := range args {
		st.Args = append(st.Args, a)
	}
	w, err := editbook.NewWriter(to, of)
	if err != nil {
		return 0, nil, "", err
	}
	reader, err := db.DataReader(ctx, false)
	if err != nil {
		return 0, nil, "", err
	}
	defer reader.Close()
	hexes := make([][]byte, len(columns))
	err = reader.ReadData(ctx, st, columns, func(values [][]byte) error {
		for i, is := range bytes {
			if is && values[i] != nil {
				hexes[i] = hex.AppendEncode(append(hexes[i][:0], `\x`...), values[i])
				values[i] = hexes[i]
			}
		}
		if progress != nil && w.Rows()%batchRows == 0 {
			progress(w.Rows())
		}
		return w.Row(values)
	})
	if err != nil {
		return 0, nil, "", err
	}
	return w.Rows(), left, cmp.Or(table.Hidden, table.Unsure), w.End()
}
