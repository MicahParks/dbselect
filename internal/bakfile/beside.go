package bakfile

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// besideMost is how many files of a folder are looked at for the rest of a backup, those named most like it first,
	// and besideWait how long.
	besideMost = 200
	besideWait = 15 * time.Second
)

// lackError is a backup some of whose files are not among those opened.
type lackError struct {
	// stripes is a set that is not whole, and base the full backup that a differential one needs.
	stripes *backup
	base    GUID
}

func (e *lackError) Error() string {
	if e.stripes == nil {
		return "it is a differential backup, which holds only what changed since a full backup, and that one is not beside it"
	}
	n := len(e.stripes.stripes)
	verb := "are"
	if n == 1 {
		verb = "is"
	}
	return fmt.Sprintf("the backup is striped over %d files, and only %d of them %s here. Put them all in one folder", e.stripes.Families, n, verb)
}

// wants reports a set of what the backup lacks.
func (e *lackError) wants(s *Set) bool {
	if s.broken != nil {
		return false
	}
	if e.stripes == nil {
		return s.Kind == Full && s.id == e.base
	}
	return s.media == e.stripes.media && s.id == e.stripes.id && s.Position == e.stripes.Position &&
		!slices.ContainsFunc(e.stripes.stripes, func(have *Set) bool { return have.Family == s.Family })
}

// beside finds what the backup lacks in the folders of the files opened.
func (e *lackError) beside(ctx context.Context, paths []string, certificates []*Certificate) []string {
	ctx, cancel := context.WithTimeout(ctx, besideWait)
	defer cancel()
	var near []string
	for _, path := range paths {
		folder := filepath.Dir(path)
		entries, err := os.ReadDir(folder)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if at := filepath.Join(folder, entry.Name()); entry.Type().IsRegular() && !slices.Contains(paths, at) && !slices.Contains(near, at) {
				near = append(near, at)
			}
		}
	}
	likeness := func(path string) int {
		most := 0
		for _, have := range paths {
			n := 0
			for n < min(len(path), len(have)) && path[n] == have[n] {
				n++
			}
			most = max(most, n)
		}
		return most
	}
	slices.SortStableFunc(near, func(a, b string) int {
		return cmp.Or(cmp.Compare(likeness(b), likeness(a)), strings.Compare(a, b))
	})
	left := 1
	if e.stripes != nil {
		left = e.stripes.Families - len(e.stripes.stripes)
	}
	var found []string
	have := map[int]bool{}
	for i := 0; i < len(near) && i < besideMost && left > 0 && ctx.Err() == nil; i++ {
		if !Is(near[i]) {
			continue
		}
		f, err := openMedia(near[i])
		if err != nil {
			continue
		}
		m, err := readMedia(ctx, f, certificates)
		if err == nil {
			for _, s := range m.sets {
				if e.wants(s) && !have[s.Family] {
					have[s.Family] = true
					found = append(found, near[i])
					left--
					break
				}
			}
		}
		_ = f.file.Close()
	}
	return found
}
