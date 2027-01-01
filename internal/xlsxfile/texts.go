package xlsxfile

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"

	"github.com/MicahParks/dbselect/internal/bookfile"
)

// load reads the texts a workbook's cells share.
func load(t *bookfile.Texts, f *zip.File) error {
	r, err := f.Open()
	if err != nil {
		return fmt.Errorf("its texts can't be read: %w", err)
	}
	defer func() { _ = r.Close() }()
	bounded := &perToken{Reader: r}
	d := xml.NewDecoder(bounded)
	var buf []byte
	var in rich
	for {
		if err := t.Stopped(); err != nil {
			return err
		}
		bounded.left = longestToken
		token, err := d.RawToken()
		if err == io.EOF {
			return nil
		}
		if errors.Is(err, bookfile.ErrLongText) {
			return bookfile.ErrLongText
		}
		if err != nil {
			return fmt.Errorf("its texts can't be read: %w", err)
		}
		switch e := token.(type) {
		case xml.StartElement:
			if e.Name.Local == "si" {
				in, buf = rich{}, buf[:0]
			}
			in.start(e.Name.Local)
		case xml.CharData:
			if in.reads() {
				if buf = append(buf, e...); len(buf) > bookfile.LongestText {
					return bookfile.ErrLongText
				}
			}
		case xml.EndElement:
			in.end(e.Name.Local)
			if e.Name.Local == "si" {
				if err := t.Add(unescape(buf, 0)); err != nil {
					return err
				}
			}
		}
	}
}

// longestToken is a text with every character of it escaped.
const longestToken = 10 * bookfile.LongestText

// perToken bounds what is read for one token: a decoder holds all of a text before it hands it on.
type perToken struct {
	io.Reader
	left int
}

func (p *perToken) Read(b []byte) (int, error) {
	if p.left <= 0 {
		return 0, bookfile.ErrLongText
	}
	n, err := p.Reader.Read(b[:min(len(b), p.left)])
	p.left -= n
	return n, err
}

// rich is a place in a text that may be in runs of several fonts, with their reading beside it, which is no part of it.
type rich struct {
	text     bool
	phonetic int
}

func (r *rich) start(name string) {
	switch name {
	case "rPh":
		r.phonetic++
	case "t":
		r.text = true
	}
}

func (r *rich) end(name string) {
	switch name {
	case "rPh":
		r.phonetic--
	case "t":
		r.text = false
	}
}

func (r *rich) reads() bool { return r.text && r.phonetic == 0 }

// unescape reads _x000D_, the way a workbook writes a character that XML has no place for, in the text from a place on.
func unescape(buf []byte, from int) []byte {
	out := from
	for i := from; i < len(buf); i++ {
		if buf[i] == '_' && i+6 < len(buf) && buf[i+1] == 'x' && buf[i+6] == '_' {
			if r, ok := hex4(buf[i+2 : i+6]); ok {
				// What replaces it is shorter.
				out += len(appendRune(buf[out:out], r))
				i += 6
				continue
			}
		}
		buf[out] = buf[i]
		out++
	}
	return buf[:out]
}

func hex4(v []byte) (rune, bool) {
	r := rune(0)
	for _, c := range v {
		switch {
		case '0' <= c && c <= '9':
			r = r<<4 | rune(c-'0')
		case 'a' <= c|0x20 && c|0x20 <= 'f':
			r = r<<4 | rune(c|0x20-'a'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

func appendRune(out []byte, r rune) []byte { return append(out, string(r)...) }
