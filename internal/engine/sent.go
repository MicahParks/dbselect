package engine

import (
	"errors"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// SentText is the text sent for a column's: one the database reads alike under every setting a session may have. Its
// error says why the column would keep another value.
type SentText func(text string) (string, error)

// Unclear is a SentText's error for text that could be several of the type's values. A filter refuses it as an edit does:
// what the database takes it for may be another row's.
type Unclear string

func (e Unclear) Error() string { return string(e) }

// WithSent is d for a relation some of whose columns' text is not sent as it is.
func (d Dialect) WithSent(columns map[string]SentText) Dialect {
	d.sent = columns
	return d
}

// send is c as it is sent for column: c itself where nothing of it changes.
func (d Dialect) send(column string, c *dbselectv1.Cell) (*dbselectv1.Cell, error) {
	sent, ok := d.sent[column]
	if !ok || c == nil || c.GetIsNull() || !c.HasText() {
		return c, nil
	}
	text, err := sent(c.GetText())
	switch {
	case err != nil:
		return nil, &ValueError{Column: column, Text: c.GetText(), Err: err}
	case text == c.GetText():
		return c, nil
	}
	return CellOf([]byte(text)), nil
}

// find is the text a filter on column compares it with. One the column cannot hold is compared as it is.
func (d Dialect) find(column, text string) (string, error) {
	if find := d.loose[column].Find; find != nil {
		return find(text), nil
	}
	sent, ok := d.sent[column]
	if !ok {
		return text, nil
	}
	out, err := sent(text)
	var unclear Unclear
	switch {
	case errors.As(err, &unclear):
		return "", &ValueError{Column: column, Text: text, Err: err}
	case err != nil:
		return text, nil
	}
	return out, nil
}

// SendRows gives each row's cells the text that is sent for their columns. first is the number of the first row.
func (d Dialect) SendRows(columns []string, rows []*dbselectv1.Row, first uint64) error {
	if len(d.sent) == 0 {
		return nil
	}
	for i, row := range rows {
		cells := row.GetCells()
		for j, c := range cells {
			sent, err := d.send(columns[j], c)
			if err != nil {
				return &RowError{Row: first + uint64(i), Err: err}
			}
			cells[j] = sent
		}
	}
	return nil
}

// sendKeys is keys with each cell as it is sent for its column, or as its column is compared with it.
func (d Dialect) sendKeys(columns []string, keys []*dbselectv1.RowKey) ([]*dbselectv1.RowKey, error) {
	if len(d.sent) == 0 && len(d.loose) == 0 {
		return keys, nil
	}
	out := make([]*dbselectv1.RowKey, len(keys))
	for i, k := range keys {
		cells := make([]*dbselectv1.Cell, len(columns))
		for j, column := range columns {
			var err error
			if cells[j], err = d.send(column, k.GetCells()[j]); err != nil {
				return nil, err
			}
			cells[j] = d.looked(column, cells[j])
		}
		out[i] = dbselectv1.RowKey_builder{Cells: cells}.Build()
	}
	return out, nil
}

// briefText is how much of a refused value an error repeats.
const briefText = 60

func brief(text string) string {
	if r := []rune(text); len(r) > briefText {
		return string(r[:briefText]) + "…"
	}
	return text
}
