package service

import (
	"bufio"
	"fmt"
	"os"

	"connectrpc.com/connect/v2"

	"github.com/MicahParks/dbselect/internal/outfile"
)

// createFile is outfile.Create with the unfinished file beside path.
func createFile(path string, overwrite bool) (*os.File, func(ok bool) error, error) {
	return outfile.Create(path, path+".part", overwrite)
}

// flushed ends a file written through buf: it has its name only where err, and all that was left to do, went well.
func flushed(buf *bufio.Writer, finish func(ok bool) error, err error) error {
	if err == nil {
		err = buf.Flush()
	}
	if ferr := finish(err == nil); err == nil {
		err = ferr
	}
	return err
}

func notWritten(path string, err error) *connect.Error {
	return connect.NewError(connect.CodeFailedPrecondition, fmt.Sprintf("the file %s was not written: %v", path, err))
}

type writtenFile struct {
	path, text string
	overwrite  bool
}

// writeFiles writes every file whole, or none.
func writeFiles(files ...writtenFile) error {
	finishes := make([]func(bool) error, 0, len(files))
	defer func() {
		for _, finish := range finishes {
			_ = finish(false)
		}
	}()
	for _, f := range files {
		out, finish, err := createFile(f.path, f.overwrite)
		if err != nil {
			return err
		}
		finishes = append(finishes, finish)
		if _, err := out.WriteString(f.text); err != nil {
			return err
		}
	}
	for i, finish := range finishes {
		if err := finish(true); err != nil {
			if i > 0 {
				return fmt.Errorf("%s was written, and not %s: %w", files[0].path, files[i].path, err)
			}
			return err
		}
	}
	return nil
}
