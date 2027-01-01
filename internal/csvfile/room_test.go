package csvfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoom(t *testing.T) {
	room := NewRoom(1600)
	first, back := room.take(800)
	second, _ := room.take(800)
	if first != 800 || second != 480 {
		t.Errorf("two at once hold %d and %d", first, second)
	}
	for range 20 {
		if least, _ := room.take(800); least < 100 {
			t.Fatalf("one is given %d", least)
		}
	}
	before := room.left
	back()
	back()
	if room.left != before+first {
		t.Errorf("%d are left of %d with %d given back", room.left, before, first)
	}
	if held, _ := (*Room)(nil).take(800); held != 800 {
		t.Errorf("a file by itself holds %d", held)
	}

	room = NewRoom(0)
	var text strings.Builder
	text.WriteString("id,n\n")
	for i := range 1000 {
		fmt.Fprintf(&text, "%d,%d\n", i, 7919*i%1000)
	}
	var files []*File
	for i := range roomSorts + 2 {
		path := filepath.Join(t.TempDir(), fmt.Sprintf("%d.csv", i))
		if err := os.WriteFile(path, []byte(text.String()), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := Open(path, Options{Room: room})
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	page := func(f *File) {
		t.Helper()
		var got []string
		_, err := f.Select(t.Context(), Query{Order: []Order{{Column: 1}}, Key: "n"}, 500, 2, func(r *Row) error {
			got = append(got, string(r.Value(1)))
			return nil
		})
		if err != nil || strings.Join(got, " ") != "500 501" {
			t.Fatalf("a sorted page is %v, %v", got, err)
		}
	}
	for _, f := range files {
		page(f)
	}
	for i, f := range files {
		if kept := len(f.queries.kept); kept != min(1, max(0, i-1)) {
			t.Errorf("file %d keeps %d sorts", i, kept)
		}
	}
	page(files[0])
	if len(files[0].queries.kept) != 1 || len(files[2].queries.kept) != 0 {
		t.Error("the sort used longest ago is not the one given up")
	}
	for _, f := range files {
		if err := f.Close(); err != nil {
			t.Error(err)
		}
	}
	if len(room.sorting) != 0 || room.left != room.size {
		t.Errorf("once closed, %d files sort, and %d of %d are left", len(room.sorting), room.left, room.size)
	}
}
