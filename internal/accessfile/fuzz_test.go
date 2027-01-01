package accessfile_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/accessfile"
	"github.com/MicahParks/dbselect/internal/accessfile/accesstest"
)

// readAll reads every value of every table, and returns how many rows there were.
func readAll(ctx context.Context, f *accessfile.File) (rows int64, bad error) {
	for _, t := range f.Tables {
		r, err := t.Rows(ctx, 0)
		if err != nil {
			bad = errors.Join(bad, err)
			continue
		}
		for r.Next(ctx) {
			rows++
			for i := range t.Columns {
				if v := r.Value(i); v.Kind == accessfile.Bad {
					bad = errors.Join(bad, v.Err)
				}
			}
		}
		if err := r.Err(); err != nil {
			bad = errors.Join(bad, err)
		}
	}
	return rows, bad
}

// FuzzFile changes a few bytes of whole files, whose pages are encrypted or not. Whatever they say, reading ends, with
// every row that was there or with an error.
func FuzzFile(f *testing.F) {
	var files [][]byte
	dir := f.TempDir()
	for i, version := range versions {
		db := accesstest.Shop(version)
		if version == accessfile.Access2016 {
			db.Encryption, db.Password = accesstest.Agile, "p"
		}
		path := filepath.Join(dir, "seed")
		if err := accesstest.Write(path, db); err != nil {
			f.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			f.Fatal(err)
		}
		files = append(files, b)
		for at := 0; at < len(b); at += len(b)/40 + 1 {
			f.Add(uint8(i), uint32(at), []byte{0xff}, uint32(0))
		}
		f.Add(uint8(i), uint32(0), []byte{}, uint32(5000))
	}
	f.Fuzz(func(t *testing.T, which uint8, at uint32, change []byte, cut uint32) {
		one := files[int(which)%len(files)]
		b := bytes.Clone(one)
		if len(change) > 0 {
			copy(b[int(at)%len(b):], change)
		}
		b = b[:len(b)-int(cut)%len(b)]
		path := filepath.Join(t.TempDir(), "x.accdb")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		file, err := accessfile.Open(ctx, path, "p")
		if err == nil {
			defer func() { _ = file.Close() }()
			_, _ = readAll(ctx, file)
		}
		if ctx.Err() != nil {
			t.Fatal("it did not end")
		}
	})
}
