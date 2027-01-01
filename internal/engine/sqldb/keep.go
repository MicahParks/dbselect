package sqldb

import (
	"context"
	"errors"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

// Keep says what a column loses of a value the server takes without a word. An error refuses the value, which the
// column would hold as another one.
type Keep func(text string) (Loss, error)

// Loss is what a column does not keep of a value.
type Loss struct {
	// Cut is a value it keeps less of, which an import tells.
	Cut bool
	// Why says so of a value typed by hand, which is refused. It is empty for a number a float rounds, as it does most.
	Why string
}

// Column is a column's type and its Keep, nil where it keeps every value whole or refuses it.
type Column struct {
	Type string
	Keep Keep
	// Read, where set, is the expression an import writes a value by, of its parameter.
	Read func(param string) string
}

// keepsWhole refuses a typed value that its column would store less of.
func (r *Runner) keepsWhole(ctx context.Context, schema, name string, c engine.Changes) error {
	if r.kit.Keeps == nil || len(c.Updates)+len(c.Inserts) == 0 {
		return nil
	}
	columns, err := r.kit.Keeps(ctx, schema, name)
	if err != nil {
		return err
	}
	check := func(values []*dbselectv1.CellChange) error {
		for _, v := range values {
			keep := columns[v.GetColumn()].Keep
			if keep == nil || v.GetValue().GetIsNull() {
				continue
			}
			loss, err := keep(v.GetValue().GetText())
			if err == nil && loss.Why != "" {
				err = errors.New(loss.Why)
			}
			if err != nil {
				return &engine.ValueError{Column: v.GetColumn(), Err: err}
			}
		}
		return nil
	}
	for _, u := range c.Updates {
		if err := check(u.GetChanges()); err != nil {
			return err
		}
	}
	for _, row := range c.Inserts {
		if err := check(row.GetValues()); err != nil {
			return err
		}
	}
	return nil
}
