package files

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/bookfile"
)

// mostAdded is far more tables than are read out of one file beside its own.
const mostAdded = 200

// checkAdded refuses tables added to a file that it can't give.
func checkAdded(added []*dbselectv1.AddedTable, k kind) error {
	if len(added) > mostAdded {
		return fmt.Errorf("%d tables are added to it, more than the %d that are read", len(added), mostAdded)
	}
	seen := map[string]bool{}
	for _, a := range added {
		name := strings.ToLower(strings.TrimSpace(a.GetName()))
		if name == "" {
			return errors.New("a table added to it has no name")
		}
		if seen[name] {
			return fmt.Errorf("two tables added to it have the name %s", a.GetName())
		}
		seen[name] = true
		if a.HasSheet() && k != kindWorkbook || a.HasJson() && k != kindJSON || !a.HasSheet() && !a.HasJson() {
			return fmt.Errorf("the table %s added to it is not of a file of its kind", a.GetName())
		}
	}
	return nil
}

// addedSheets are a workbook's ranges that are tables beside its sheets.
func (w *workbook) addedSheets(added []*dbselectv1.AddedTable, name string, named func(name string) string) error {
	for _, a := range added {
		at := slices.IndexFunc(w.book.Sheets, func(s bookfile.Sheet) bool { return s.Name == a.GetSheet().GetName() })
		if at < 0 || at == w.recorded {
			return fmt.Errorf("its table %s: it has no sheet %s", a.GetName(), a.GetSheet().GetName())
		}
		t, err := w.sheet(named(name+"_"+a.GetName()), at, a.GetSheet())
		if err != nil {
			return fmt.Errorf("its table %s: %w", a.GetName(), err)
		}
		t.added = a.GetName()
		w.sheets = append(w.sheets, t)
	}
	return nil
}

// tablesOf is a JSON file with the arrays inside it that are tables beside its own, each read by itself.
type tablesOf []*csvTable

func (o tablesOf) tables() []fileTable {
	out := make([]fileTable, len(o))
	for i, t := range o {
		out[i] = t
	}
	return out
}

func (o tablesOf) changed() error { return o[0].changed() }

func (o tablesOf) close() {
	for _, t := range o {
		t.close()
	}
}

func openJSONs(path, name string, layout *dbselectv1.JsonLayout, added []*dbselectv1.AddedTable, named func(name string) string) (opened, error) {
	own, err := openJSON(path, name, layout)
	if err != nil {
		return nil, err
	}
	out := tablesOf{own}
	for _, a := range added {
		t, err := openJSON(path, named(name+"_"+a.GetName()), a.GetJson())
		if err != nil {
			out.close()
			return nil, fmt.Errorf("its table %s: %w", a.GetName(), err)
		}
		t.added = a.GetName()
		out = append(out, t)
	}
	return out, nil
}

// asAdded is a table's file as it holds that table alone, where the table was added to it.
func asAdded(file *dbselectv1.DataFile, name string) *dbselectv1.DataFile {
	added := dbselectv1.AddedTable_builder{Name: &name}
	if sheets := file.GetWorkbook().GetSheets(); len(sheets) > 0 {
		added.Sheet = sheets[0]
	} else {
		added.Json = file.GetJson()
	}
	path := file.GetPath()
	return dbselectv1.DataFile_builder{Path: &path, Added: []*dbselectv1.AddedTable{added.Build()}}.Build()
}
