// Package resultfile writes a result's rows to a file as they arrive, in the formats the result grid downloads and
// byte for byte as it writes them: CSV, JSON, a document database's rows as Extended JSON, and INSERT statements.
// frontend/app/grid/export.ts is the grid's side, and testdata/parity.json holds both to the same bytes.
package resultfile

import (
	"bufio"
	"fmt"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
)

// Options are what a file is written as.
type Options struct {
	Format dbselectv1.ExportFormat
	// Engine is whose SQL the INSERTs are written in, and decides whether JSON is documents.
	Engine dbselectv1.Engine
	// Table is what the INSERTs name, as the engine's SQL takes it: "table" where empty, the grid's own word.
	Table string
	// QuoteEmpty writes empty text as "" in a CSV file, so it is told from NULL, which is nothing.
	QuoteEmpty bool
}

// Documents reports an engine whose rows are documents, which JSON writes as relaxed Extended JSON.
func Documents(engine dbselectv1.Engine) bool {
	return engine == dbselectv1.Engine_ENGINE_MONGODB
}

// format writes one result set: what leads it, each row, and what ends it.
type format interface {
	head(o *out, columns []*dbselectv1.ResultColumn)
	row(o *out, cells []*dbselectv1.Cell)
	foot(o *out)
}

// Writer writes one result set to a file: its columns once, its rows as they come, and its end.
type Writer struct {
	out    out
	format format
	rows   uint64
}

// New is a writer of o's format to w, which the caller flushes.
func New(w *bufio.Writer, o Options) (*Writer, error) {
	var f format
	switch o.Format {
	case dbselectv1.ExportFormat_EXPORT_FORMAT_CSV:
		f = &csv{quoteEmpty: o.QuoteEmpty}
	case dbselectv1.ExportFormat_EXPORT_FORMAT_JSON:
		f = &objects{}
		if Documents(o.Engine) {
			f = &documents{}
		}
	case dbselectv1.ExportFormat_EXPORT_FORMAT_SQL:
		table := o.Table
		if table == "" {
			table = "table"
		}
		f = &inserts{engine: o.Engine, table: table}
	default:
		return nil, fmt.Errorf("%v is not a format a result is written in", o.Format)
	}
	return &Writer{out: out{w: w}, format: f}, nil
}

// Columns starts the file with the result's columns.
func (w *Writer) Columns(columns []*dbselectv1.ResultColumn) error {
	w.format.head(&w.out, columns)
	return w.out.err
}

// Rows writes the rows that follow.
func (w *Writer) Rows(rows []*dbselectv1.Row) error {
	for _, row := range rows {
		w.format.row(&w.out, row.GetCells())
	}
	w.rows += uint64(len(rows))
	return w.out.err
}

// End writes what follows the last row.
func (w *Writer) End() error {
	w.format.foot(&w.out)
	return w.out.err
}

// Count is how many rows are written.
func (w *Writer) Count() uint64 {
	return w.rows
}

// out writes to the file and keeps the first error, after which it writes nothing.
type out struct {
	w   *bufio.Writer
	err error
}

func (o *out) str(s string) {
	if o.err == nil {
		_, o.err = o.w.WriteString(s)
	}
}

// value is a row's cell for a column: its text, and null for NULL and for a field the row lacks, which absent
// tells apart.
func value(cells []*dbselectv1.Cell, i int) (text string, null, absent bool) {
	if i >= len(cells) || cells[i].GetAbsent() {
		return "", true, true
	}
	if cells[i].GetIsNull() {
		return "", true, false
	}
	return cells[i].GetText(), false, false
}

// csv is RFC 4180: a header, CRLF line ends, NULL as nothing, and a field quoted where it holds a quote, a comma,
// or a line break.
type csv struct {
	columns int
	// quoteEmpty tells empty text from NULL, by quotes.
	quoteEmpty bool
}

func csvField(o *out, text string) {
	if !strings.ContainsAny(text, "\",\r\n") {
		o.str(text)
		return
	}
	o.str(`"`)
	o.str(strings.ReplaceAll(text, `"`, `""`))
	o.str(`"`)
}

func (c *csv) head(o *out, columns []*dbselectv1.ResultColumn) {
	c.columns = len(columns)
	for i, column := range columns {
		if i > 0 {
			o.str(",")
		}
		csvField(o, column.GetName())
	}
	o.str("\r\n")
}

func (c *csv) row(o *out, cells []*dbselectv1.Cell) {
	for i := range c.columns {
		if i > 0 {
			o.str(",")
		}
		text, null, _ := value(cells, i)
		switch {
		case null:
		case text == "" && c.quoteEmpty:
			o.str(`""`)
		default:
			csvField(o, text)
		}
	}
	o.str("\r\n")
}

func (*csv) foot(*out) {}

// objects is an array of an object a row, each value its text or null, indented by two spaces as
// JSON.stringify(rows, null, 2) writes it.
type objects struct {
	keys  []objectKey
	wrote bool
}

func (j *objects) head(_ *out, columns []*dbselectv1.ResultColumn) {
	j.keys = objectKeys(columns)
}

func (j *objects) row(o *out, cells []*dbselectv1.Cell) {
	if j.wrote {
		o.str(",\n")
	} else {
		o.str("[\n")
		j.wrote = true
	}
	if len(j.keys) == 0 {
		o.str("  {}")
		return
	}
	o.str("  {")
	for i, key := range j.keys {
		if i > 0 {
			o.str(",")
		}
		o.str("\n    ")
		o.str(key.quoted)
		o.str(": ")
		if text, null, _ := value(cells, key.column); null {
			o.str("null")
		} else {
			quote(o, text)
		}
	}
	o.str("\n  }")
}

func (j *objects) foot(o *out) {
	if j.wrote {
		o.str("\n]")
	} else {
		o.str("[]")
	}
}

// documents is an array of a document a line, as relaxed Extended JSON by each field's type and without the fields
// a document lacks, which mongoimport --jsonArray reads.
type documents struct {
	fields []documentField
	wrote  bool
}

// documentField is a column as a document's field: its name as a JSON key, and how its text is written.
type documentField struct {
	quoted string
	write  func(o *out, text string)
}

func (d *documents) head(o *out, columns []*dbselectv1.ResultColumn) {
	d.fields = make([]documentField, len(columns))
	for i, column := range columns {
		d.fields[i] = documentField{quoted: quoted(column.GetName()), write: documentValue(column)}
	}
	o.str("[\n")
}

func (d *documents) row(o *out, cells []*dbselectv1.Cell) {
	if d.wrote {
		o.str(",\n")
	}
	d.wrote = true
	o.str("  {")
	first := true
	for i, field := range d.fields {
		text, null, absent := value(cells, i)
		if absent {
			continue
		}
		if !first {
			o.str(", ")
		}
		first = false
		o.str(field.quoted)
		o.str(": ")
		if null {
			o.str("null")
		} else {
			field.write(o, text)
		}
	}
	o.str("}")
}

func (*documents) foot(o *out) {
	o.str("\n]\n")
}

// inserts is an INSERT statement a row, every name quoted and every value a literal of the engine's SQL: a string, or
// bytes.
type inserts struct {
	engine  dbselectv1.Engine
	table   string
	lead    string
	columns []*dbselectv1.ResultColumn
}

func (s *inserts) head(_ *out, columns []*dbselectv1.ResultColumn) {
	names := make([]string, len(columns))
	for i, column := range columns {
		names[i] = quoteIdent(s.engine, column.GetName())
	}
	s.columns = columns
	s.lead = "INSERT INTO " + s.table + " (" + strings.Join(names, ", ") + ") VALUES ("
}

func (s *inserts) row(o *out, cells []*dbselectv1.Cell) {
	long := oracleLong(s.engine, s.columns, cells)
	if long != nil {
		oracleBlock(o, long, cells)
	}
	o.str(s.lead)
	for i := range s.columns {
		if i > 0 {
			o.str(", ")
		}
		if text, null, _ := value(cells, i); null {
			o.str("NULL")
		} else if name := long[i]; name != "" {
			o.str(name)
		} else {
			sqlLiteral(o, s.engine, s.columns[i], text)
		}
	}
	o.str(");\n")
	if long != nil {
		o.str("END;\n/\n")
	}
}

func (*inserts) foot(*out) {}
