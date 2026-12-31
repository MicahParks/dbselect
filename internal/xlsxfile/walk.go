package xlsxfile

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"slices"
)

// Walk reads the rows in their order, from the first, until fn is false. A row it hands over has its number, whether
// or not the file writes it, and holds until the next.
func (r *Rows) Walk(ctx context.Context, fn func(row *Row) bool) error {
	const step = 256 << 10
	reader, number := r.Reader(), int64(0)
	var row Row
	for off, length := r.Start, int64(step); off < r.Size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		raw := make([]byte, min(length, r.Size-off))
		if _, err := r.Bytes.ReadAt(raw, off); err != nil && err != io.EOF {
			return err
		}
		last, at := off+int64(len(raw)) == r.Size, 0
		for at < len(raw) {
			row.Buf = row.Buf[:0]
			next, ok, err := reader.Read(raw, at, last, &row)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			if row.End {
				return nil
			}
			at = next
			if row.None {
				continue
			}
			if row.Number == 0 {
				row.Number = number + 1
			}
			number = row.Number
			if !fn(&row) {
				return nil
			}
		}
		if at == 0 {
			if length *= 4; length > startBytes {
				return errCorrupt
			}
			continue
		}
		off, length = off+int64(at), step
	}
	return nil
}

// mostMerges is what the sheets of a workbook may have, all together: far more than Excel is usable with.
const mostMerges = 1 << 20

var errMerges = errors.New("it has more than a million merged cells")

// Merges are the sheet's merged cells, in the order of their first rows. The sheet has been prepared.
func (r *Rows) Merges() ([]Range, error) {
	if r.Empty() {
		return nil, nil
	}
	r.book.merging.Lock()
	defer r.book.merging.Unlock()
	var tail []byte
	for length := int64(64 << 10); ; length *= 8 {
		length = min(length, r.Size-r.Start, startBytes)
		tail = make([]byte, length)
		if _, err := r.Bytes.ReadAt(tail, r.Size-length); err != nil && err != io.EOF {
			return nil, err
		}
		if i := bytes.LastIndex(tail, []byte("sheetData>")); i >= 0 {
			tail = tail[i+len("sheetData>"):]
			break
		}
		if length == r.Size-r.Start || length == startBytes {
			return nil, errCorrupt
		}
	}
	var out []Range
	d := xml.NewDecoder(bytes.NewReader(tail))
	for {
		t, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if e, ok := t.(xml.StartElement); ok && e.Name.Local == "mergeCell" {
			if at, err := ParseRange(attr(e, "ref")); err == nil {
				if out = append(out, at); r.book.merged+len(out) > mostMerges {
					return nil, errMerges
				}
			}
		}
	}
	r.book.merged += len(out)
	slices.SortFunc(out, func(a, b Range) int { return a.Top - b.Top })
	return out, nil
}
