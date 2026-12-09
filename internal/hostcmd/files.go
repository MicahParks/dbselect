package hostcmd

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Lookup is a file looked for on the host: the one at Path, or, with Glob, each file Path matches as a glob
// pattern.
type Lookup struct {
	Path string
	Glob bool
}

// File is a file found on the host, every link followed.
type File struct {
	// Path is the file as it was looked for or matched; Real is it with every link resolved.
	Path    string
	Real    string
	Mode    fs.FileMode
	Size    int64
	ModTime time.Time
}

// listFiles looks for each argument on the host, a path after "p" or a pattern after "g", and writes four fields of
// each file it finds, each ended by NUL: the argument's number from 1, the file, the file with its links resolved,
// and its raw mode in hex, size, and modification time. IFS is a newline alone, so a path's spaces split nothing.
const listFiles = `IFS='
'
i=0
for a in "$@"; do
	i=$((i + 1))
	case $a in g*) set +f ;; *) set -f ;; esac
	for f in ${a#?}; do
		[ -e "$f" ] || continue
		s=$(stat -L -c '%f %s %Y' -- "$f" 2>/dev/null) || continue
		r=$(readlink -f -- "$f" 2>/dev/null) || r=$f
		printf '%s\0%s\0%s\0%s\0' "$i" "$f" "$r" "$s"
	done
done`

// Files is what each lookup finds on the host, in the order asked; a pattern's matches in the order a glob gives.
// A file that is not there, or a pattern that matches nothing, finds nothing.
func (h Host) Files(ctx context.Context, lookups []Lookup) ([][]File, error) {
	if !h.sandboxed {
		return local(lookups), nil
	}
	if len(lookups) == 0 {
		return nil, nil
	}
	args := make([]string, len(lookups))
	for i, l := range lookups {
		args[i] = "p" + l.Path
		if l.Glob {
			args[i] = "g" + l.Path
		}
	}
	cmd, err := h.spawn(ctx, "/bin/sh", append([]string{"-c", listFiles, "sh"}, args...), Env{})
	if err != nil {
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, spawnError(err, stderr.String())
	}
	return parseFiles(out.String(), len(lookups))
}

// local is what each lookup finds on this machine.
func local(lookups []Lookup) [][]File {
	found := make([][]File, len(lookups))
	for i, l := range lookups {
		paths := []string{l.Path}
		if l.Glob {
			paths, _ = filepath.Glob(l.Path)
		}
		for _, path := range paths {
			info, err := os.Stat(path)
			if err != nil {
				continue
			}
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				real = path
			}
			found[i] = append(found[i], File{Path: path, Real: real, Mode: info.Mode(), Size: info.Size(), ModTime: info.ModTime()})
		}
	}
	return found
}

// parseFiles reads listFiles' output for n lookups.
func parseFiles(out string, n int) ([][]File, error) {
	found := make([][]File, n)
	fields := strings.Split(out, "\x00")
	if len(fields) > 0 && fields[len(fields)-1] == "" {
		fields = fields[:len(fields)-1]
	}
	if len(fields)%4 != 0 {
		return nil, fmt.Errorf("the host's file list ends in the middle of a file: %q", out)
	}
	for i := 0; i < len(fields); i += 4 {
		number, err := strconv.Atoi(fields[i])
		if err != nil || number < 1 || number > n {
			return nil, fmt.Errorf("the host's file list names lookup %q of %d", fields[i], n)
		}
		var raw uint64
		var size, mod int64
		if _, err := fmt.Sscanf(fields[i+3], "%x %d %d", &raw, &size, &mod); err != nil {
			return nil, fmt.Errorf("the host's file list gives %q for %s: %w", fields[i+3], fields[i+1], err)
		}
		found[number-1] = append(found[number-1], File{
			Path:    fields[i+1],
			Real:    fields[i+2],
			Mode:    fileMode(raw),
			Size:    size,
			ModTime: time.Unix(mod, 0),
		})
	}
	return found, nil
}

// fileMode is a Unix st_mode as Go's: its permission bits, and its type where it is not a regular file.
func fileMode(raw uint64) fs.FileMode {
	mode := fs.FileMode(raw & 0o777)
	switch raw & 0o170000 {
	case 0o100000:
	case 0o040000:
		mode |= fs.ModeDir
	default:
		mode |= fs.ModeIrregular
	}
	return mode
}
