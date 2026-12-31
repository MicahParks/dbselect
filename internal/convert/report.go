package convert

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"html/template"
	"io"
	"slices"

	"github.com/MicahParks/dbselect/internal/htmldoc"
)

//go:embed report.html
var reportSource string

//go:embed report.css
var reportStyles string

var reportBody = template.Must(template.New("report").Parse(reportSource))

type reportTable struct {
	Place                          int
	Source, Target, Error, Verdict string
	Rows, Skipped                  uint64
	Columns                        []*Column
	Changed                        []string
	Left                           []Left
}

// Report writes what the run made, what it left behind, and what the proof found, nil where there was none, as one
// HTML page. It holds no row's values.
func (o *Outcome) Report(w io.Writer, sourceEngine, targetEngine string, proof *Proof) error {
	p := o.Plan
	page := struct {
		Source, Target, SourceEngine, TargetEngine, Began, Verdict string
		Made                                                       int
		Rows                                                       uint64
		Notes                                                      []string
		Tables                                                     []reportTable
		Left                                                       []Left
	}{
		Source: p.Source.Schema, Target: p.Target.Schema, SourceEngine: sourceEngine, TargetEngine: targetEngine,
		Began: o.Began.UTC().Format("2006-01-02 15:04 UTC"), Verdict: "not compared", Notes: slices.Clone(p.Notes), Left: p.Left,
	}
	if o.Moves != "" {
		page.Notes = append(page.Notes, o.Moves)
	}
	if errors.Is(o.Err, context.Canceled) {
		page.Notes = append(page.Notes, "The conversion was cancelled.")
	} else if o.Err != nil {
		page.Notes = append(page.Notes, "The conversion failed before its end.")
	}
	equal, differ := 0, 0
	var skipped uint64
	for i, t := range p.Tables {
		row := reportTable{Place: i, Source: t.Source, Target: t.Target, Columns: t.Columns, Left: t.Left, Verdict: "not compared"}
		switch m := o.Tables[i]; {
		case m == nil:
			row.Verdict = "not reached"
		case !m.Created:
			row.Verdict = "not made"
			// The error itself may name a row's values.
			if m.Err != nil {
				row.Error = "It could not be converted, so it was dropped again. The conversion's tab has the error."
			}
		default:
			page.Made++
			page.Rows += m.Rows
			skipped += m.Skipped
			row.Rows, row.Skipped, row.Left = m.Rows, m.Skipped, slices.Concat(t.Left, m.Left)
			for _, c := range m.Changed {
				row.Changed = append(row.Changed, fmt.Sprintf("%s: %d values each of which %s, %s", c.Column, c.Values, words[c.Issue], chosen[c.Choice]))
			}
			if proof != nil && proof.Tables[i] != nil {
				if row.Verdict = "equal"; !proof.Tables[i].Same() {
					row.Verdict = "differs"
					differ++
				} else {
					equal++
				}
			}
		}
		page.Tables = append(page.Tables, row)
	}
	switch {
	case differ > 0:
		page.Verdict = fmt.Sprintf("%d of %d tables differ", differ, differ+equal)
	case equal > 0 && equal < len(p.Tables):
		page.Verdict = fmt.Sprintf("%d of %d tables are equal, and the others were not compared", equal, len(p.Tables))
	case equal > 0 && skipped > 0:
		page.Verdict = "every row arrived but those left out as chosen"
	case equal > 0:
		page.Verdict = "every row arrived"
	}
	var b bytes.Buffer
	if err := reportBody.Execute(&b, page); err != nil {
		return err
	}
	return htmldoc.Write(w, htmldoc.Page{Title: p.Source.Schema + " converted to " + targetEngine, Body: template.HTML(b.String()), CSS: reportStyles})
}

var chosen = [...]string{ChoiceNone: "", ChoiceNull: "written as NULL", ChoiceFit: "written as what the column keeps of it", ChoiceSkip: "whose row was left out"}
