package convert_test

import (
	"context"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/convert"
	"github.com/MicahParks/dbselect/internal/engine"
)

// fragile is a source whose reader panics at the rows of one table, after the first.
type fragile struct {
	engine.ConvertSource
	table string
}

func (f fragile) DataReader(ctx context.Context, beside bool) (engine.DataReader, error) {
	r, err := f.ConvertSource.DataReader(ctx, beside)
	return fragileReader{r, f.table}, err
}

type fragileReader struct {
	engine.DataReader
	table string
}

func (f fragileReader) ReadData(ctx context.Context, st engine.DataStatement, columns []engine.DataColumn, row func([][]byte) error) error {
	return f.DataReader.ReadData(ctx, st, columns, func(values [][]byte) error {
		if err := row(values); err != nil || !strings.Contains(st.SQL, f.table) {
			return err
		}
		panic("a length beyond the file")
	})
}

// A table whose rows make the app panic is dropped like any other that fails, and the next is made.
func TestCrash(t *testing.T) {
	source, target := file.place(t, "source"), file.place(t, "target")
	source.run(t, "CREATE TABLE {s}.bad (id INTEGER PRIMARY KEY)", "INSERT INTO {s}.bad VALUES (1), (2)", "CREATE TABLE {s}.good (id INTEGER PRIMARY KEY)", "INSERT INTO {s}.good VALUES (1)")
	of := source.source()
	of.DB = fragile{of.DB, "bad"}
	plan, err := convert.NewPlan(t.Context(), of, target.side(), convert.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := plan.Run(t.Context(), ignore, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Err != nil || out.Tables[0].Err == nil || !strings.Contains(out.Tables[0].Err.Error(), "internal error") || out.Tables[0].Created || !out.Tables[1].Created {
		t.Errorf("ended with %v, %+v, %+v", out.Err, out.Tables[0], out.Tables[1])
	}
	if got := target.text(t, tablesSQL); got != "good" {
		t.Errorf("the target has %q", got)
	}
}
