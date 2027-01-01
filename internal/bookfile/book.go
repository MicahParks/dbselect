// Package bookfile is what the readers of workbooks share, whatever their format: a workbook's sheets, their rows and
// cells, its number formats and dates, and the texts its cells share. A reader of a format makes a Book of a file. What
// it holds in memory is capped, and it writes nothing.
package bookfile

import (
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
)

const (
	// Listed is how many of a kind a workbook may list, and longestCode how long a number format's code is at most.
	Listed      = 100_000
	longestCode = 1024
	// MostSheets is far more than Excel is usable with.
	MostSheets = 1000
	// MostColumns is a sheet's. MostRows is past any sheet's: LibreOffice writes more than Excel's 1,048,576.
	MostColumns = 16384
	MostRows    = 1<<31 - 1
	// MostMerges is what the sheets of a workbook may have, all together: far more than Excel is usable with.
	MostMerges = 1 << 20
)

var (
	// ErrCorrupt is a workbook whose bytes do not fit together.
	ErrCorrupt = errors.New("it is damaged: what it holds does not fit together")
	// ErrNoSheets is a workbook of charts or macros alone.
	ErrNoSheets = errors.New("it holds no sheet of cells")
	// ErrLocked is a workbook that a password opens, where none was given, and ErrPassword where a wrong one was.
	ErrLocked   = errors.New("it is protected by a password")
	ErrPassword = errors.New("the password does not open it")

	// ErrMerges is a workbook of more merged cells than MostMerges.
	ErrMerges = errors.New("it has more than a million merged cells")
)

// DefaultPassword is the one Excel tries before it asks: it encrypts by it a workbook whose sheets are only guarded
// against changes.
const DefaultPassword = "VelvetSweatshop"

// Book is an open workbook.
type Book struct {
	Sheets []Sheet
	// Dates1904 says that its dates count from 1904, as old workbooks of a Mac do.
	Dates1904 bool
	// OpenDocument says that it is in the format of LibreOffice, and not in one of Excel's.
	OpenDocument bool
	// Macros says that it holds some.
	Macros bool
	// Others is how many of its sheets hold a chart or a macro, and no cells.
	Others int
	// Active is the place in Sheets of the one Excel showed last.
	Active int
	// App is the program that wrote it, by its own name, empty where it does not say.
	App string
	// Styles are its cells' number formats, and Texts what they share, nil where nothing.
	Styles Styles
	Texts  *Texts
	// Over is what the workbook is read from, by a handle on its file, nil where that is the file itself.
	Over func(file io.ReaderAt) io.ReaderAt

	// merging is held while a sheet's merged cells are counted, and merged is how many the sheets have.
	merging sync.Mutex
	merged  int
}

// Sheet is a sheet of cells.
type Sheet struct {
	Name   string
	Hidden bool
	// Names are the ranges on it that have a name.
	Names []Named
	// Open opens its rows by a handle on the workbook.
	Open func(book io.ReaderAt) (*Rows, error)
}

// Named is a range with a name.
type Named struct {
	Name  string
	Range Range
}

// SortNames sorts a sheet's ranges by their names.
func (s *Sheet) SortNames() {
	slices.SortFunc(s.Names, func(a, b Named) int { return strings.Compare(a.Name, b.Name) })
}

// Rows opens a sheet's rows, by a handle of its own on the workbook's file.
func (b *Book) Rows(sheet int, file io.ReaderAt) (*Rows, error) {
	if b.Over != nil {
		file = b.Over(file)
	}
	return b.Sheets[sheet].Open(file)
}

// Merged puts a sheet's merged cells in the order of their first rows, and counts them toward the workbook's most.
func (b *Book) Merged(cells []Range) ([]Range, error) {
	b.merging.Lock()
	defer b.merging.Unlock()
	if b.merged += len(cells); b.merged > MostMerges {
		return nil, ErrMerges
	}
	slices.SortFunc(cells, func(a, b Range) int { return a.Top - b.Top })
	return cells, nil
}

// Close lets go of what the workbook holds.
func (b *Book) Close() {
	if b.Texts != nil {
		b.Texts.close()
	}
}
