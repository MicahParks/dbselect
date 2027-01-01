// Package infile opens a file to read that the customer named, or that is beside one.
package infile

import (
	"errors"
	"os"
)

// ErrNotFile is a folder, a pipe, or a device where a file was to be.
var ErrNotFile = errors.New("it is not a file")

// Open opens a regular file, or the one a link leads to. Anything else is ErrNotFile, and is not opened: opening a pipe
// waits for its writer, with no end.
func Open(path string) (*os.File, os.FileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, ErrNotFile
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	if info, err = file.Stat(); err == nil && !info.Mode().IsRegular() {
		err = ErrNotFile
	}
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}
