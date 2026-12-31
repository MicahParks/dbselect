package convert

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/datacompare"
)

// A database's error may name a value, and the report is for others to read.
func TestReport(t *testing.T) {
	told := errors.New("Key (email)=(someone@example.test) is duplicated")
	people, notes := &Table{Source: "people", Target: "people"}, &Table{Source: "notes", Target: "notes"}
	made := func(t *Table, skipped uint64) *Made { return &Made{Table: t, Created: true, Rows: 2, Skipped: skipped} }
	equal := func(t *Table) *Proven { return &Proven{Table: t, Whole: &datacompare.Whole{Same: true}} }
	differs := func(t *Table) *Proven { return &Proven{Table: t, Whole: &datacompare.Whole{}} }
	for name, tt := range map[string]struct {
		tables []*Made
		proof  *Proof
		err    error
		want   string
	}{
		"every row":            {tables: []*Made{made(people, 0), made(notes, 0)}, proof: &Proof{Tables: []*Proven{equal(people), equal(notes)}}, want: "<dd>every row arrived</dd>"},
		"rows left out":        {tables: []*Made{made(people, 1), made(notes, 0)}, proof: &Proof{Tables: []*Proven{equal(people), equal(notes)}}, want: "every row arrived but those left out as chosen"},
		"a table that differs": {tables: []*Made{made(people, 0), made(notes, 0)}, proof: &Proof{Tables: []*Proven{equal(people), differs(notes)}}, want: "1 of 2 tables differ"},
		"a table that failed":  {tables: []*Made{made(people, 0), {Table: notes, Err: told}}, proof: &Proof{Tables: []*Proven{equal(people), nil}}, want: "1 of 2 tables are equal, and the others were not compared"},
		"no proof":             {tables: []*Made{made(people, 0), made(notes, 0)}, want: "<dd>not compared</dd>"},
		"a cancel":             {tables: []*Made{made(people, 0), nil}, err: context.Canceled, want: "The conversion was cancelled."},
		"a key refused": {
			tables: []*Made{{Table: people, Created: true, Left: []Left{{Kind: "unique key", Name: "people_email_key", Why: "PostgreSQL refused it", Err: told}}}, made(notes, 0)},
			err:    told, want: "PostgreSQL refused it.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := &Outcome{Plan: &Plan{Tables: []*Table{people, notes}}, Tables: tt.tables, Err: tt.err}
			var b bytes.Buffer
			if err := out.Report(&b, "MySQL", "PostgreSQL", tt.proof); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(b.String(), tt.want) {
				t.Errorf("the report does not say %q", tt.want)
			}
			if strings.Contains(b.String(), "someone@example.test") {
				t.Error("the report names a row's value")
			}
		})
	}
}
