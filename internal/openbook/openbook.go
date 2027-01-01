// Package openbook opens a workbook of any format that is read, by what the file holds and never by its name.
package openbook

import (
	"bytes"
	"errors"
	"io"
	"strings"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/compoundfile"
	"github.com/MicahParks/dbselect/internal/odsfile"
	"github.com/MicahParks/dbselect/internal/xlsbfile"
	"github.com/MicahParks/dbselect/internal/xlsfile"
	"github.com/MicahParks/dbselect/internal/xlsxfile"
)

var errOther = errors.New("it is a file of an older Microsoft program, and holds no table that is read")

var zipped = []byte("PK\x03\x04")

// Is says whether a file, which head begins, is a workbook, be it one that is not read: Open says why.
func Is(head []byte) bool {
	return bytes.HasPrefix(head, zipped) || bytes.HasPrefix(head, compoundfile.Magic) || xlsfile.Is(head)
}

// Open opens a workbook, by its password where it has one: bookfile.ErrLocked is one that was not given any, and
// bookfile.ErrPassword a wrong one.
func Open(file io.ReaderAt, size int64, password string) (*bookfile.Book, error) {
	head := make([]byte, min(8, size))
	if _, err := file.ReadAt(head, 0); err != nil {
		return nil, err
	}
	switch {
	case xlsfile.Is(head):
		return xlsfile.Open(file, func(file io.ReaderAt) io.ReaderAt { return file }, size, password)
	case !bytes.HasPrefix(head, compoundfile.Magic):
		return openZip(file, size, password)
	}
	box, err := compoundfile.Open(file, size)
	if err != nil {
		return nil, err
	}
	if !xlsxfile.Encrypted(box) {
		for _, name := range xlsfile.Streams {
			if stream, err := box.Stream(name); err == nil {
				return xlsfile.Open(file, stream.Over, stream.Size, password)
			} else if !errors.Is(err, compoundfile.ErrNone) {
				return nil, err
			}
		}
		return nil, errOther
	}
	lock, err := unlock(box, file, password)
	if err != nil {
		return nil, err
	}
	book, err := openZip(lock.Over(file), lock.Size, "")
	if err != nil {
		return nil, err
	}
	book.Over = lock.Over
	return book, nil
}

// unlock tries Excel's own password where none is given, as Excel does.
func unlock(box *compoundfile.File, file io.ReaderAt, password string) (*xlsxfile.Lock, error) {
	if password != "" {
		return xlsxfile.Unlock(box, file, password)
	}
	lock, err := xlsxfile.Unlock(box, file, bookfile.DefaultPassword)
	if errors.Is(err, bookfile.ErrPassword) {
		err = bookfile.ErrLocked
	}
	return lock, err
}

func openZip(file io.ReaderAt, size int64, password string) (*bookfile.Book, error) {
	p, err := bookfile.OpenParts(file, size)
	if err != nil {
		return nil, err
	}
	main, err := p.Main()
	if err != nil {
		return nil, err
	}
	switch {
	case strings.HasSuffix(strings.ToLower(main), ".bin"):
		return xlsbfile.Open(p, main)
	case main == "" && odsfile.Is(p):
		return odsfile.Open(file, p, password)
	case main == "" || p.Find(main) == nil:
		if main = "xl/workbook.xml"; p.Find(main) == nil {
			return nil, bookfile.ErrNotBook
		}
	}
	return xlsxfile.Open(p, main)
}
