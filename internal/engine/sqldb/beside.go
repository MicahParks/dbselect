package sqldb

import (
	"strconv"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Doubt is a column of a page with a cell whose text may store another value, which the server is asked about.
type Doubt struct {
	// Column is its place in the page.
	Column int
	// Ask is the SQL beside the page's columns that answers of a row's cell, and Tell says so of it.
	Ask  string
	Tell func(cell *dbselectv1.Cell, answer string)
}

// Beside reads a page again with the answers to doubts beside its columns, and tells its cells of them. A page without a
// doubt is result, and read once.
func Beside(result *dbselectv1.ResultSet, doubts []Doubt, read func(beside string) (*dbselectv1.ResultSet, error)) (*dbselectv1.ResultSet, error) {
	if len(doubts) == 0 {
		return result, nil
	}
	var beside strings.Builder
	for _, d := range doubts {
		beside.WriteString(", " + d.Ask)
	}
	again, err := read(beside.String())
	if err != nil {
		return nil, err
	}
	width := len(again.GetColumns()) - len(doubts)
	again.SetColumns(again.GetColumns()[:width])
	for _, row := range again.GetRows() {
		cells := row.GetCells()
		for i, d := range doubts {
			if cell := cells[d.Column]; !cell.GetIsNull() {
				d.Tell(cell, cells[width+i].GetText())
			}
		}
		row.SetCells(cells[:width])
	}
	return again, nil
}

// Replaced is what a driver reads in place of half of a character past the first 65,536, which UTF-8 has no bytes for. A
// text may hold the character itself too.
const Replaced = "\uFFFD"

// Halves are the doubts of a page's cells with such a character: whether the server holds it, or half of another that is
// lost as the text is written back. Kit.Inexact says may of each, and a cell of half of another is told is. count is the
// SQL that counts the characters that a column holds, or nothing for a column that has none.
func Halves(result *dbselectv1.ResultSet, may, is string, count func(column *dbselectv1.ResultColumn) string) []Doubt {
	var out []Doubt
	for n, c := range result.GetColumns() {
		for _, row := range result.GetRows() {
			if row.GetCells()[n].GetInexact() != may {
				continue
			}
			if counted := count(c); counted != "" {
				out = append(out, Doubt{Column: n, Ask: counted, Tell: func(cell *dbselectv1.Cell, answer string) {
					held, err := strconv.Atoi(answer)
					switch {
					case cell.GetInexact() != may || err != nil:
					case held < strings.Count(cell.GetText(), Replaced):
						cell.SetInexact(is)
					default:
						cell.ClearInexact()
					}
				}})
			}
			break
		}
	}
	return out
}
