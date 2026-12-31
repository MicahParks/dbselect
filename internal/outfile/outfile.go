// Package outfile writes a file the customer named: under another name beside it until its writer ends well, so a
// run that fails or is cancelled leaves nothing, and never over a file unless the OS's save dialog asked.
package outfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/MicahParks/dbselect/internal/homedir"
)

var (
	// ErrExists is a file that is already there, which is never replaced unless the OS's save dialog asked.
	ErrExists = errors.New("the file already exists")
	// ErrPath marks a path no file is written at; the error's text says why.
	ErrPath = errors.New("the path is not valid")
)

type pathError string

func (e pathError) Error() string { return string(e) }

func (pathError) Is(target error) bool { return target == ErrPath }

// FullPath is path cleaned, a leading ~/ taken as the home directory, and refused where it is not a full one: a
// relative path would be the app's working directory's, which the customer never chose.
func FullPath(path string) (string, error) {
	full := homedir.Expand(path)
	if !filepath.IsAbs(full) {
		return "", pathError(fmt.Sprintf("the file must be named by its full path, or one that starts with ~/, not %q", path))
	}
	return filepath.Clean(full), nil
}

// Create opens part for a writer of final, refusing a final path that exists unless overwrite. Without overwrite,
// final is claimed by an empty file of its own first, so nothing else takes the name while part is written. finish
// renames part over final when the writer ended well, else removes what Create made; it does the one or the other
// once.
func Create(final, part string, overwrite bool) (*os.File, func(ok bool) error, error) {
	if dir, err := os.Stat(filepath.Dir(final)); err != nil || !dir.IsDir() {
		return nil, nil, pathError(fmt.Sprintf("the folder of %s does not exist", final))
	}
	claimed := false
	if !overwrite {
		f, err := os.OpenFile(final, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			return nil, nil, fmt.Errorf("%w: %s", ErrExists, final)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create %s: %w", final, err)
		}
		_ = f.Close()
		claimed = true
	}
	file, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		if claimed {
			_ = os.Remove(final)
		}
		return nil, nil, fmt.Errorf("failed to create %s: %w", part, err)
	}
	finished := false
	finish := func(ok bool) error {
		if finished {
			return nil
		}
		finished = true
		var err error
		if ok {
			err = file.Sync()
		}
		err = errors.Join(err, file.Close())
		if ok && err == nil {
			if err = os.Rename(part, final); err == nil {
				return nil
			}
		}
		_ = os.Remove(part)
		if claimed {
			_ = os.Remove(final)
		}
		return err
	}
	return file, finish, nil
}
