package openbook

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/bookfile/booktest"
)

func readAll(raw []byte, password string) ([]string, error) {
	file := bytes.NewReader(raw)
	b, err := Open(file, file.Size(), password)
	if err != nil {
		return nil, err
	}
	defer b.Close()
	return booktest.Rows(b, 0, file)
}

// TestFormats opens one sheet that LibreOffice saved in each format, and holds them to one another.
func TestFormats(t *testing.T) {
	var want []string
	for _, c := range []struct{ name, password string }{
		{"xlsfile/testdata/sample.xls", ""}, {"xlsfile/testdata/locked.xls", "sekret"},
		{"odsfile/testdata/sample.ods", ""}, {"odsfile/testdata/locked.ods", "sekret"}, {"odsfile/testdata/locked-whole.ods", "sekret"},
		{"xlsxfile/testdata/agile.xlsx", "café 7"},
	} {
		raw, err := os.ReadFile("../" + c.name)
		if err != nil {
			t.Fatal(err)
		}
		if !Is(raw[:8]) {
			t.Errorf("%s is not told as a workbook", c.name)
		}
		got, err := readAll(raw, c.password)
		if want == nil {
			want = got
		}
		if err != nil || len(got) < 5 || !strings.Contains(c.name, "agile") && !slices.Equal(got[:5], want[:5]) {
			t.Errorf("%s: %q, %v, want %q", c.name, got, err, want)
		}
		if c.password == "" {
			continue
		}
		if _, err := readAll(raw, ""); !errors.Is(err, bookfile.ErrLocked) {
			t.Errorf("%s without a password: %v", c.name, err)
		}
		if _, err := readAll(raw, "another"); !errors.Is(err, bookfile.ErrPassword) {
			t.Errorf("%s with another password: %v", c.name, err)
		}
	}
}

func TestRefused(t *testing.T) {
	old, err := os.ReadFile("../xlsfile/testdata/sample.xls")
	if err != nil {
		t.Fatal(err)
	}
	named := []byte("W\x00o\x00r\x00k\x00b\x00o\x00o\x00k\x00")
	for name, c := range map[string]struct {
		file []byte
		want string
	}{
		"a document of another program": {bytes.Replace(old, named, []byte("W\x00o\x00r\x00d\x00D\x00o\x00c\x00u\x00"), 1), "older Microsoft program"},
		"a zip file":                    {booktest.Zip(zip.Deflate, booktest.Part{"a.txt", "x"}), bookfile.ErrNotBook.Error()},
		"an OpenDocument text":          {booktest.Zip(zip.Store, booktest.Part{"mimetype", "application/vnd.oasis.opendocument.text"}, booktest.Part{"content.xml", "<x/>"}), "OpenDocument"},
		"an old OpenOffice sheet":       {booktest.Zip(zip.Store, booktest.Part{"mimetype", "application/vnd.sun.xml.calc"}, booktest.Part{"content.xml", "<x/>"}), ".sxc"},
		"half a container":              {old[:600], "damaged"},
		"nothing":                       {[]byte("PK\x03\x04"), "damaged"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := readAll(c.file, ""); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%q, %v, want %q", got, err, c.want)
			}
		})
	}
}
