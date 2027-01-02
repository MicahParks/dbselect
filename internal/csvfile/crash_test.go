package csvfile

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/crash"
)

// fragile reads a line a row, and panics at the word the file's damage is.
type fragile struct{ at []byte }

func (f fragile) Read(raw []byte, at int, last bool, r *Cells) (int, bool, error) {
	end := bytes.IndexByte(raw[at:], '\n')
	if end < 0 {
		return at, false, nil
	}
	line := raw[at : at+end]
	if bytes.Equal(line, f.at) {
		panic("a length beyond the file")
	}
	r.Set(0, Cell{Text: line})
	return at + end + 1, true, nil
}

// TestCrash is a reader that panics as a file is indexed: the file has an error, and nobody waits for the rest.
func TestCrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rows.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("a row\n", 20_000)+"bad\n"+strings.Repeat("a row\n", 20_000)), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(t.Context(), 20*time.Second)
	defer stop()
	for name, prepare := range map[string]func(context.Context, func(int64)) error{
		"a row":         nil,
		"the unpacking": func(context.Context, func(int64)) error { panic("a length beyond the file") },
	} {
		t.Run(name, func(t *testing.T) {
			f, err := OpenContent(path, func(file *os.File, stat os.FileInfo) (Content, error) {
				return Content{Bytes: file, End: stat.Size(), Names: []string{"a"}, Reader: func() RowReader { return fragile{[]byte("bad")} }, Prepare: prepare,
					Begin: func(raw []byte, from int, _ int64) int { return from + bytes.IndexByte(raw[from:], '\n') + 1 }, Behind: 1}, nil
			}, Options{Workers: 4, piece: 4096})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = f.Close() }()
			if p := (*crash.Panic)(nil); !errors.As(f.Wait(ctx), &p) || p.Value != "a length beyond the file" {
				t.Errorf("it ended with %v", f.Wait(ctx))
			}
		})
	}
}
