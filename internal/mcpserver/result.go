package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/engine"
)

const (
	// defaultRows is how many rows a query returns to a client that asks for no number.
	defaultRows = 100
	// maxCellChars and maxResultChars keep one long value, and one wide result, from filling a model's context.
	maxCellChars   = 2000
	maxResultChars = 100_000
)

type column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// result is one result set of a statement, or a statement that returned none, as a tool returns it.
type result struct {
	Statement      int      `json:"statement" jsonschema:"the statement's number in the SQL, from 1"`
	Result         int      `json:"result,omitempty" jsonschema:"the result set's number in its statement, from 1, where the statement returned several: a procedure or a batch can"`
	Command        string   `json:"command,omitempty" jsonschema:"the database's tag for the statement, such as SELECT 3 or UPDATE 1"`
	Columns        []column `json:"columns,omitempty"`
	Rows           [][]any  `json:"rows,omitempty" jsonschema:"each row's values in column order: numbers and JSON as JSON, NULL as null, the rest as the database's text, as is a number a float64 cannot hold exactly"`
	RowCount       uint64   `json:"row_count" jsonschema:"how many rows the result set produced, which is more than rows holds when truncated"`
	RowCountCapped bool     `json:"row_count_capped,omitempty" jsonschema:"true when the result set produced more rows than row_count: dbSelect stopped the statement and its count at its row limit, which its user can raise in its settings"`
	RowsAffected   uint64   `json:"rows_affected,omitempty"`
	Truncated      bool     `json:"truncated,omitempty"`
	Note           string   `json:"note,omitempty" jsonschema:"what was left out of rows, and what to change to see it"`
	Error          string   `json:"error,omitempty" jsonschema:"why the statement did not finish: the database's refusal, or dbSelect's timeout"`

	// source is the result's columns as the engine typed them.
	source []*dbselectv1.ResultColumn
	// done is a statement that ran to its end.
	done bool
}

// setting tells a model where its user changes one of dbSelect's limits, so that it can say so.
func setting(label, key string) string {
	return fmt.Sprintf("The user can change it in dbSelect's settings: General, %q (%s in the config file).", label, key)
}

// collector gathers the events of one Execute into results, within the size a tool may return.
type collector struct {
	// limit is dbSelect's row limit, where a statement and its count stop.
	limit int
	// maxRows is the most rows of a result set the tool returns, and more what its client changes to see the rest.
	maxRows int
	more    string
	results []*result
	columns []*dbselectv1.ResultColumn
	chars   int
	// statement is the results of the statement being read, one a result set.
	statement []*result
	// cut counts the rows left out for size, in the result set being read.
	cut int
}

func (c *collector) send(event *dbselectv1.ExecuteQueryResponse) error {
	switch {
	case event.HasStarted():
		c.statement = nil
		c.add(&result{Statement: int(event.GetStarted().GetIndex()) + 1})
	case event.HasColumns():
		if event.GetColumns().GetResult() > 0 {
			c.add(&result{Statement: c.last().Statement})
			for i, r := range c.statement {
				r.Result = i + 1
			}
		}
		c.columns = event.GetColumns().GetColumns()
		c.last().source = c.columns
		for _, col := range c.columns {
			c.last().Columns = append(c.last().Columns, column{Name: col.GetName(), Type: col.GetDataType()})
		}
	case event.HasRows():
		for _, row := range event.GetRows().GetRows() {
			if c.chars > maxResultChars {
				c.cut++
				continue
			}
			values := make([]any, len(row.GetCells()))
			for i, cell := range row.GetCells() {
				var size int
				values[i], size = c.value(i, cell)
				c.chars += size
			}
			c.last().Rows = append(c.last().Rows, values)
		}
	case event.HasResultDone():
		done := event.GetResultDone()
		c.count(done.GetRowCount(), done.GetTruncated(), false)
	case event.HasDone():
		done, r := event.GetDone(), c.last()
		r.done = true
		for _, r := range c.statement {
			r.Command = done.GetCommandTag()
		}
		// PostgreSQL counts the rows a SELECT returned as affected, which row_count already says.
		if !strings.HasPrefix(r.Command, "SELECT") {
			r.RowsAffected = done.GetRowsAffected()
		}
		c.count(done.GetRowCount(), done.GetTruncated(), done.GetRowCountCapped())
	case event.HasFailed():
		c.last().Error = errorText(event.GetFailed().GetError())
	}
	return nil
}

// add starts the result a statement's next result set fills.
func (c *collector) add(r *result) {
	c.results = append(c.results, r)
	c.statement = append(c.statement, r)
	c.columns, c.cut = nil, 0
}

// count ends the result set being read: how many rows it produced, and what was left out of them.
func (c *collector) count(rowCount uint64, truncated, capped bool) {
	r := c.last()
	r.RowCount = rowCount
	r.RowCountCapped = capped
	r.Truncated = truncated || c.cut > 0
	of := strconv.FormatUint(r.RowCount, 10)
	if capped {
		of = "more than " + of
	}
	switch {
	case c.cut > 0:
		r.Note = fmt.Sprintf("Showing the first %d of %s rows: the result passed %d characters. Select fewer columns, or fewer rows.", len(r.Rows), of, maxResultChars)
	case truncated && len(r.Rows) == c.maxRows && c.maxRows < c.limit:
		r.Note = fmt.Sprintf("Showing the first %d of %s rows. %s", len(r.Rows), of, c.more)
	case truncated:
		// The row limit cut the rows, which no argument of a tool raises: the note goes on to name its setting.
		r.Note = fmt.Sprintf("Showing the first %d of %s rows. Narrow the query.", len(r.Rows), of)
	}
	if capped {
		r.Note += fmt.Sprintf(" dbSelect stops a statement and its count at its row limit of %d. ", c.limit) + setting("Rows kept from a query", "maxQueryRows")
	}
}

func (c *collector) last() *result {
	return c.results[len(c.results)-1]
}

// ended is the results of an Execute that returned err. The statement it stopped in carries the error on its last
// result, after the ones that ran to their end: those stay done, and a caller told only of the error would run
// them again.
func (c *collector) ended(err error) ([]*result, error) {
	if err == nil || len(c.results) == 0 {
		return c.results, err
	}
	if last := c.last(); !last.done {
		switch said := last.Error; {
		case strings.Contains(said, engine.ErrCommitUnheard.Error()):
			// That it may have been kept is not taken back by why the wait for it ended.
		case strings.HasSuffix(said, engine.KeptByThen):
			last.Error = err.Error() + " Note: " + engine.KeptByThen + "."
		default:
			last.Error = err.Error()
		}
	}
	return c.results, nil
}

// value is a cell as JSON carries it, and the characters it adds to the result.
func (c *collector) value(i int, cell *dbselectv1.Cell) (any, int) {
	if cell.GetIsNull() {
		return nil, 4
	}
	text := cell.GetText()
	if i < len(c.columns) && len(text) <= maxCellChars {
		switch c.columns[i].GetCategory() {
		case dbselectv1.TypeCategory_TYPE_CATEGORY_NUMBER:
			if isNumber(text) && exact(text) {
				return json.Number(text), len(text)
			}
		case dbselectv1.TypeCategory_TYPE_CATEGORY_JSON:
			if json.Valid([]byte(text)) && exactNumbers(text) {
				return json.RawMessage(text), len(text)
			}
		}
	}
	if count := utf8.RuneCountInString(text); count > maxCellChars {
		runes := []rune(text)
		text = fmt.Sprintf("%s… [%d more characters]", string(runes[:maxCellChars]), count-maxCellChars)
	}
	return text, len(text)
}

// isNumber reports text JSON takes as a number: an engine also writes NaN and Infinity in a numeric column.
func isNumber(text string) bool {
	if text == "" || (text[0] != '-' && (text[0] < '0' || text[0] > '9')) {
		return false
	}
	return json.Valid([]byte(text))
}

// exact reports whether a float64 holds a number's value. The SDK decodes a tool's output to check it, and a client
// parses it, into float64s, so a number one cannot hold goes out as its text.
func exact(text string) bool {
	f, err := strconv.ParseFloat(text, 64)
	return err == nil && decimal(text) == decimal(strconv.FormatFloat(f, 'e', -1, 64))
}

// exactNumbers reports whether a float64 holds every number in a JSON text.
func exactNumbers(text string) bool {
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	for {
		token, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return true
		}
		if err != nil {
			return false
		}
		if n, ok := token.(json.Number); ok && !exact(n.String()) {
			return false
		}
	}
}

// decimal is a number as its sign, its significant digits, and the power of ten of the last: "-1.50" is "-15e-1".
func decimal(text string) string {
	sign := ""
	if rest, ok := strings.CutPrefix(text, "-"); ok {
		sign, text = "-", rest
	}
	exp := 0
	if i := strings.IndexAny(text, "eE"); i >= 0 {
		exp, _ = strconv.Atoi(text[i+1:])
		text = text[:i]
	}
	whole, fraction, _ := strings.Cut(text, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	significant := strings.TrimRight(digits, "0")
	if significant == "" {
		return "0"
	}
	exp += len(digits) - len(significant) - len(fraction)
	return sign + significant + "e" + strconv.Itoa(exp)
}

// errorText is a database's refusal on one line, with what helps to correct the statement.
func errorText(qe *dbselectv1.QueryError) string {
	var b strings.Builder
	if severity := qe.GetSeverity(); severity != "" {
		b.WriteString(severity + ": ")
	}
	b.WriteString(qe.GetMessage())
	if code := qe.GetCode(); code != "" {
		fmt.Fprintf(&b, " (%s)", code)
	}
	if position := qe.GetPosition(); position > 0 {
		fmt.Fprintf(&b, ", at character %d", position)
	}
	for _, part := range []struct{ label, text string }{
		{"Detail", qe.GetDetail()},
		{"Hint", qe.GetHint()},
	} {
		if part.text != "" {
			fmt.Fprintf(&b, ". %s: %s", part.label, part.text)
		}
	}
	return b.String()
}
