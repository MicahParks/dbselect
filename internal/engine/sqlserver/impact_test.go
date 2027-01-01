package sqlserver

import (
	"testing"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	et "github.com/MicahParks/dbselect/internal/engine/enginetest"
)

func TestJudge(t *testing.T) {
	const (
		unknown = dbselectv1.TableWork_TABLE_WORK_UNSPECIFIED
		none    = dbselectv1.TableWork_TABLE_WORK_NONE
		unset   = dbselectv1.Blocking_BLOCKING_UNSPECIFIED
	)
	table := assessing{schema: "s", name: "t", rel: "[s].[t]", kind: "U", edition: "Enterprise Edition", engineEdition: enterprise, major: 16, row: 100}
	with := func(change func(*assessing)) assessing {
		a := table
		change(&a)
		return a
	}
	standard := with(func(a *assessing) { a.edition, a.engineEdition = "Standard Edition", 2 })
	column := et.AddColumn("x", "int", "", true)
	for name, c := range map[string]struct {
		on       assessing
		change   *dbselectv1.TableChange
		work     dbselectv1.TableWork
		blocking dbselectv1.Blocking
		// gentler is whether it comes with statements to copy.
		gentler bool
	}{
		"a column":                               {on: table, change: column, work: none, blocking: blocksAll},
		"a column on an older server":            {on: with(func(a *assessing) { a.major = 14 }), change: column, work: unknown, blocking: unset},
		"a column on Azure":                      {on: with(func(a *assessing) { a.engineEdition = 5 }), change: column, work: unknown, blocking: unset},
		"a column of a temporal table":           {on: with(func(a *assessing) { a.unmeasured = "temporal" }), change: column, work: unknown, blocking: unset},
		"a column past a page":                   {on: with(func(a *assessing) { a.row = maxRow }), change: column, work: unknown, blocking: unset},
		"NOT NULL with a constant":               {on: table, change: et.AddColumn("x", "int", "0", false), work: none, blocking: blocksAll},
		"NOT NULL with a constant on Standard":   {on: standard, change: et.AddColumn("x", "int", "0", false), work: rewrites, blocking: blocksAll, gentler: true},
		"NOT NULL with a new value for each":     {on: table, change: et.AddColumn("x", "uniqueidentifier", "NEWID()", false), work: rewrites, blocking: blocksAll, gentler: true},
		"NOT NULL with another function":         {on: table, change: et.AddColumn("x", "int", "dbo.f()", false), work: unknown, blocking: unset},
		"NOT NULL without a default":             {on: table, change: et.AddColumn("x", "int", "", false), work: unknown, blocking: unset},
		"an index":                               {on: table, change: et.AddIndex("i", false, "a"), work: indexes, blocking: blocksWrites, gentler: true},
		"an index on Standard, which has no way": {on: standard, change: et.AddIndex("i", false, "a"), work: indexes, blocking: blocksWrites},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := c.on.judge(t.Context(), c.change)
			if err != nil {
				t.Fatal(err)
			}
			if got.GetWork() != c.work || got.GetBlocking() != c.blocking {
				t.Errorf("%v and %v, not %v and %v: %s", got.GetWork(), got.GetBlocking(), c.work, c.blocking, got.GetReason())
			}
			if gentler := len(got.GetGentler().GetStatements()) > 0; gentler != c.gentler {
				t.Errorf("the gentler way is %v", got.GetGentler())
			}
		})
	}
}

func TestNormal(t *testing.T) {
	for text, want := range map[string]string{
		"INT": "int", "Decimal": "decimal(18,0)", "numeric (12)": "numeric(12,0)", "datetime2": "datetime2(7)", "datetime2(3)": "datetime2(3)",
		"nvarchar( MAX )": "nvarchar(max)", "int identity": "", "varchar(9) COLLATE Latin1_General_BIN": "", "int SPARSE": "", "xml": "",
	} {
		if got, ok := normal(text); got != want || ok != (want != "") {
			t.Errorf("normal(%q) is %q, %v", text, got, ok)
		}
	}
}
