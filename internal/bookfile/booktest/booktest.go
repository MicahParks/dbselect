// Package booktest reads a workbook whole, for the tests of what reads each format.
package booktest

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

var kinds = map[bookfile.Kind]string{
	bookfile.Text: "t", bookfile.Number: "n", bookfile.Padded: "p", bookfile.Bool: "b", bookfile.Error: "e", bookfile.Date: "d",
	bookfile.Moment: "m", bookfile.Time: "c", bookfile.Uncalculated: "?",
}

// Guessed says that the format's Begin may be wrong, and is put right by where the row before ends.
var Guessed bool

// Part is the name and the text of a file in a workbook that is a zip file.
type Part [2]string

// Zip is a workbook of these parts.
func Zip(method uint16, parts ...Part) []byte {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, p := range parts {
		w, err := z.CreateHeader(&zip.FileHeader{Name: p[0], Method: method})
		if err == nil {
			_, err = w.Write([]byte(p[1]))
		}
		if err != nil {
			panic(err)
		}
	}
	if err := z.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

// ErrDiffers is a sheet whose rows are not the same when it is read in parts.
var ErrDiffers = errors.New("read in parts, it is not the same")

// Text is a row as text: "2: At(one) Bn(5)".
func Text(row *bookfile.Row) string {
	text := fmt.Sprintf("%d:", row.Number)
	for _, c := range row.Cells {
		text += fmt.Sprintf(" %s%s(%s)", bookfile.Letters(c.Column), kinds[c.Kind], c.Text)
	}
	return text
}

// Rows is every row of a sheet, as text. It reads the sheet to its end a second time in parts, as a table is read, and
// is an error where the two are not the same.
func Rows(b *bookfile.Book, sheet int, file io.ReaderAt) (out []string, err error) {
	rows, err := b.Rows(sheet, file)
	if err != nil {
		return nil, err
	}
	if err := rows.Prepare(context.Background(), func(int64) {}); err != nil {
		return nil, err
	}
	err = rows.Walk(context.Background(), func(row *bookfile.Row) bool {
		out = append(out, Text(row))
		return true
	})
	if err != nil {
		return out, err
	}
	if _, err = rows.Merges(); err != nil {
		return out, err
	}
	parts, err := inParts(rows)
	if err != nil && !errors.Is(err, ErrDiffers) {
		err = fmt.Errorf("%w: %w", ErrDiffers, err)
	}
	if err == nil && fmt.Sprint(parts) != fmt.Sprint(out) {
		err = fmt.Errorf("%w: %q", ErrDiffers, parts)
	}
	return out, err
}

// inParts reads each block's rows from the place Begin gives.
func inParts(rows *bookfile.Rows) (out []string, err error) {
	block, next, number := bookfile.Block, rows.Start, int64(0)
	for at := rows.Start / block * block; at < rows.Size; at += block {
		from := max(at-1, rows.Start)
		raw := make([]byte, min(at+block, rows.Size)-from)
		if _, err := rows.Bytes.ReadAt(raw, from); err != nil && err != io.EOF {
			return out, err
		}
		begin := 0
		if at > rows.Start {
			begin = rows.Begin(raw, 1, at)
		}
		here := next < min(at+block, rows.Size)
		if Guessed {
			if begin = -1; here {
				begin = int(next - from)
			}
		} else if begin >= 0 && from+int64(begin) != next || begin < 0 && here {
			return out, fmt.Errorf("%w: the block at %d begins at %d, and the rows before it end at %d", ErrDiffers, at, from+int64(begin), next)
		}
		if begin < 0 {
			continue
		}
		if known, ok := rows.Number(next); ok && known != number {
			return out, fmt.Errorf("%w: the row at %d has %d before it, not %d", ErrDiffers, next, number, known)
		}
		reader, last := rows.Reader(), from+int64(len(raw)) == rows.Size
		var row bookfile.Row
		for p := begin; p < len(raw) && from+int64(p) < at+block; {
			row.Buf = row.Buf[:0]
			to, ok, err := reader.Read(raw, p, last, &row)
			if err != nil {
				return out, err
			}
			if !ok {
				// The row goes on past the block.
				had := from + int64(len(raw))
				more := make([]byte, min(int64(len(raw)), rows.Size-had))
				if len(more) == 0 || len(raw) > bookfile.Longest {
					return out, fmt.Errorf("%w: a row does not end", ErrDiffers)
				}
				if _, err := rows.Bytes.ReadAt(more, had); err != nil && err != io.EOF {
					return out, err
				}
				raw = append(raw, more...)
				last = from+int64(len(raw)) == rows.Size
				continue
			}
			if row.End {
				return out, nil
			}
			had := p
			if p, next = to, from+int64(to); row.None {
				continue
			}
			// A table is later read from one row to another, as if that were all there is.
			one := bookfile.Row{Number: row.Number}
			if end, ok, err := rows.Reader().Read(raw[had:to:to], 0, true, &one); err != nil || !ok || end != to-had {
				return out, fmt.Errorf("the row that ends at %d is not read by itself: %v", next, err)
			}
			if one.Number = row.Number; Text(&one) != Text(&row) {
				return out, fmt.Errorf("the row that ends at %d is %q by itself", next, Text(&one))
			}
			if row.Number == 0 {
				row.Number = number + 1 + row.After
			}
			number = row.Number
			out = append(out, Text(&row))
		}
	}
	return out, nil
}

// Divided reads rows in one, and again in two parts divided at a place. It is an error where the two are not the same,
// or where the reader neither reads nor refuses a row, or does not move on.
func Divided(reader func() bookfile.Reader, raw []byte, split int) error {
	read := func(r bookfile.Reader, raw []byte, at int, last bool) (out []string, next int, ended bool, err, wrong error) {
		var row bookfile.Row
		for at < len(raw) {
			row.Buf = row.Buf[:0]
			next, ok, err := r.Read(raw, at, last, &row)
			switch {
			case err == nil && !ok && last:
				return out, at, false, nil, fmt.Errorf("at %d: neither read nor refused", at)
			case err != nil || !ok:
				return out, at, false, err, nil
			case next <= at:
				return out, at, false, nil, fmt.Errorf("at %d: does not move on", at)
			}
			if at = next; row.End {
				return out, at, true, nil, nil
			}
			if !row.None {
				out = append(out, Text(&row))
			}
		}
		return out, at, false, nil, nil
	}
	whole, _, _, failed, wrong := read(reader(), raw, 0, true)
	if wrong != nil || split < 0 || split > len(raw) {
		return wrong
	}
	parts, at, ended, err, wrong := read(reader(), raw[:split:split], 0, false)
	if err == nil && !ended && wrong == nil {
		var rest []string
		rest, _, _, err, wrong = read(reader(), bytes.Clone(raw[at:]), 0, true)
		parts = append(parts, rest...)
	}
	if wrong == nil && ((err == nil) != (failed == nil) || fmt.Sprint(parts) != fmt.Sprint(whole)) {
		wrong = fmt.Errorf("divided it is %q, %v, and in one %q, %v", parts, err, whole, failed)
	}
	return wrong
}
