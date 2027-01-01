package bookfile

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Listing is what the main part of an Office workbook lists, be it written in XML or not.
type Listing struct {
	Sheets []ListedSheet
	// Active is the place of the one Excel showed last.
	Active int
	// Names are ranges by their names, each on a sheet by its name.
	Names []ListedName
}

// ListedSheet is a sheet, whose part is the relation ID's.
type ListedSheet struct {
	Name, ID string
	Hidden   bool
}

// ListedName is a name of a range.
type ListedName struct {
	Sheet string
	Named
}

// ErrSheets is a workbook of too many sheets.
var ErrSheets = fmt.Errorf("it lists more than %d sheets", MostSheets)

// Main is the part that an Office workbook begins with, empty where the file names none.
func (p *Parts) Main() (string, error) {
	roots, err := p.Relations("")
	if err != nil {
		return "", err
	}
	for _, r := range roots {
		if r.Kind == "officeDocument" {
			return r.Target, nil
		}
	}
	return "", nil
}

// Office is what a workbook's parts are, beside its main one.
type Office struct {
	// Sheets are the parts of the Book's.
	Sheets []*zip.File
	// Styles and Texts are nil where there are none.
	Styles, Texts *zip.File
}

// Office finds the parts of what a workbook's main part lists, and makes its sheets.
func (b *Book) Office(p *Parts, main string, l Listing) (*Office, error) {
	relations, err := p.Relations(main)
	if err != nil {
		return nil, err
	}
	out := &Office{}
	for _, r := range relations {
		switch r.Kind {
		case "vbaProject":
			b.Macros = true
		case "styles":
			out.Styles = p.Find(r.Target)
		case "sharedStrings":
			out.Texts = p.Find(r.Target)
		}
	}
	for i, s := range l.Sheets {
		r, ok := relations[s.ID]
		part := p.Find(r.Target)
		if !ok || r.Kind != "worksheet" || part == nil {
			b.Others++
			continue
		}
		if i == l.Active {
			b.Active = len(b.Sheets)
		}
		b.Sheets = append(b.Sheets, Sheet{Name: s.Name, Hidden: s.Hidden})
		out.Sheets = append(out.Sheets, part)
	}
	if len(b.Sheets) == 0 {
		return nil, ErrNoSheets
	}
	b.Name(l.Names)
	return out, nil
}

// Name gives the sheets the names of the ranges on them.
func (b *Book) Name(names []ListedName) {
	of := map[string][]Named{}
	for _, n := range names {
		sheet := strings.ToLower(n.Sheet)
		of[sheet] = append(of[sheet], n.Named)
	}
	for i := range b.Sheets {
		s := &b.Sheets[i]
		s.Names = append(s.Names, of[strings.ToLower(s.Name)]...)
		s.SortNames()
	}
}

// Tables names the Excel tables of each sheet among its ranges. read reads one of a part.
func (b *Book) Tables(p *Parts, of *Office, read func(f *zip.File) (Named, error)) error {
	for i, part := range of.Sheets {
		relations, err := p.Relations(part.Name)
		if err != nil {
			return err
		}
		s := &b.Sheets[i]
		for _, r := range relations {
			f := p.Find(r.Target)
			if r.Kind != "table" || f == nil || len(s.Names) >= Listed {
				continue
			}
			table, err := read(f)
			if err != nil {
				return err
			}
			if table.Name != "" && table.Range.Left > 0 {
				s.Names = append(s.Names, table)
			}
		}
		s.SortNames()
	}
	return nil
}

// Contents are the parts of the sheets, each opened by a handle on the workbook.
func (of *Office) Contents(b *Book, open func(c *Content) (*Rows, error)) {
	total := Unpacked(of.Sheets)
	for i, part := range of.Sheets {
		name := b.Sheets[i].Name
		b.Sheets[i].Open = func(file io.ReaderAt) (*Rows, error) {
			c, err := ContentOf(part, file, total, len(of.Sheets))
			if errors.Is(err, ErrMethod) {
				return nil, fmt.Errorf("its sheet %s %w", name, err)
			}
			if err != nil {
				return nil, fmt.Errorf("its sheet %s can't be read: %w", name, err)
			}
			rows, err := open(c)
			if errors.Is(err, ErrNoRows) {
				return nil, fmt.Errorf("its sheet %s %w", name, err)
			}
			return rows, err
		}
	}
}

// ErrNoRows is a sheet's part that holds no rows, not even none.
var ErrNoRows = errors.New("holds no rows that can be read")
