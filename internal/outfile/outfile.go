// Package outfile writes a file the customer named: under another name beside it until its writer ends well, so a
// run that fails or is cancelled leaves nothing, and never over a file unless the OS's save dialog asked.
package outfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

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

// Create opens a file of its own beside final for a writer: part, or part with a number in its name where that is
// taken, never a file or a link that is there. It refuses a final path that exists unless overwrite. Without overwrite,
// final is claimed by an empty file of its own first, so nothing else takes the name meanwhile. finish renames the file
// over final when the writer ended well, else removes what Create made; it does the one or the other once.
func Create(final, part string, overwrite bool) (*os.File, func(ok bool) error, error) {
	if dir, err := os.Stat(filepath.Dir(final)); err != nil || !dir.IsDir() {
		return nil, nil, pathError(fmt.Sprintf("the folder of %s does not exist", final))
	}
	var claim os.FileInfo
	if !overwrite {
		f, err := os.OpenFile(final, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			return nil, nil, fmt.Errorf("%w: %s", ErrExists, final)
		}
		if err == nil {
			claim, err = f.Stat()
			_ = f.Close()
		}
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create %s: %w", final, err)
		}
	}
	// claimed is final as it is now, and whether that is still the claim: another program may have put its own there.
	claimed := func() (exists, ours bool) {
		now, err := os.Lstat(final)
		return err == nil, err == nil && claim != nil && os.SameFile(now, claim)
	}
	release := func() {
		if _, ours := claimed(); ours {
			_ = os.Remove(final)
		}
	}
	file, err := createNew(part)
	if err != nil {
		release()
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
		if exists, ours := claimed(); ok && err == nil && claim != nil && exists && !ours {
			err = fmt.Errorf("%w: %s was made by another program meanwhile", ErrExists, final)
		}
		if ok && err == nil {
			if err = os.Rename(file.Name(), final); err == nil {
				return nil
			}
		}
		_ = os.Remove(file.Name())
		release()
		return err
	}
	return file, finish, nil
}

// createNew makes a file at path, or at the first of path.2 to path.99 that is free, its extension kept. A writer may
// read back what it wrote.
func createNew(path string) (file *os.File, err error) {
	ext := filepath.Ext(path)
	for n := 1; n < 100; n++ {
		name := path
		if n > 1 {
			name = fmt.Sprintf("%s.%d%s", strings.TrimSuffix(path, ext), n, ext)
		}
		if file, err = os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600); !errors.Is(err, os.ErrExist) {
			return file, err
		}
	}
	return nil, err
}
