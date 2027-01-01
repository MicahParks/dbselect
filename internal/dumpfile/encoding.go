package dumpfile

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// encodings are those that dumps name, but UTF-8, in PostgreSQL's words and MySQL's. In each, a byte of ASCII is that
// letter wherever it stands, so SQL is told from text before either is decoded.
var encodings = map[string]encoding.Encoding{
	"LATIN2": charmap.ISO8859_2, "LATIN3": charmap.ISO8859_3, "LATIN4": charmap.ISO8859_4, "LATIN5": charmap.ISO8859_9,
	"LATIN6": charmap.ISO8859_10, "LATIN7": charmap.ISO8859_13, "LATIN8": charmap.ISO8859_14, "LATIN9": charmap.ISO8859_15, "LATIN10": charmap.ISO8859_16,
	"ISO_8859_5": charmap.ISO8859_5, "ISO_8859_6": charmap.ISO8859_6, "ISO_8859_7": charmap.ISO8859_7, "ISO_8859_8": charmap.ISO8859_8,
	"WIN1250": charmap.Windows1250, "WIN1251": charmap.Windows1251, "WIN1252": charmap.Windows1252, "WIN1253": charmap.Windows1253,
	"WIN1254": charmap.Windows1254, "WIN1255": charmap.Windows1255, "WIN1256": charmap.Windows1256, "WIN1257": charmap.Windows1257, "WIN1258": charmap.Windows1258,
	"WIN866": charmap.CodePage866, "WIN874": charmap.Windows874, "KOI8R": charmap.KOI8R, "KOI8U": charmap.KOI8U,
	"EUC_JP": japanese.EUCJP, "EUC_KR": korean.EUCKR, "EUC_CN": simplifiedchinese.GBK,
	"CP1250": charmap.Windows1250, "CP1251": charmap.Windows1251, "CP1256": charmap.Windows1256, "CP1257": charmap.Windows1257,
	"CP866": charmap.CodePage866, "CP850": charmap.CodePage850, "CP852": charmap.CodePage852, "GREEK": charmap.ISO8859_7, "HEBREW": charmap.ISO8859_8,
	"UJIS": japanese.EUCJP, "EUCJPMS": japanese.EUCJP, "EUCKR": korean.EUCKR, "GB2312": simplifiedchinese.GBK,
}

// wide are PostgreSQL's encodings a letter of which may end in a backslash's byte, but in none a quote's, a tab's, or a
// line's end: a row is found first, then decoded, and only then split into its values.
var wide = map[string]encoding.Encoding{
	"SJIS": japanese.ShiftJIS, "BIG5": traditionalchinese.Big5, "GBK": simplifiedchinese.GBK, "GB18030": simplifiedchinese.GB18030, "UHC": korean.EUCKR,
}

// wide reports that the text is in one of them now.
func (r *reader) wide() bool { return r.dialect == postgres && wide[r.state.encoding] != nil }

// plain are the names of UTF-8, and of text in no encoding known, which is taken for it.
var plain = map[string]bool{"": true, "UTF8": true, "UTF-8": true, "UNICODE": true, "UTF8MB3": true, "UTF8MB4": true, "SQL_ASCII": true, "ASCII": true, "BINARY": true}

func encodingOf(d dialect, name string) (encoding.Encoding, bool) {
	name = strings.ToUpper(name)
	if name == "LATIN1" {
		if d == mysql {
			// MySQL's latin1 is Windows's.
			return charmap.Windows1252, true
		}
		return charmap.ISO8859_1, true
	}
	if plain[name] {
		return nil, true
	}
	if e := wide[name]; e != nil && d == postgres {
		return e, true
	}
	e, ok := encodings[name]
	return e, ok
}

// readable refuses an encoding that no one here knows, or whose letters may hold a backslash or a quote in SQL that
// takes a backslash for an escape.
func readable(d dialect, name string) error {
	if _, ok := encodingOf(d, name); ok || d == mysql && strings.HasPrefix(name, "@") {
		return nil
	}
	return unreadable(name)
}

func unreadable(name string) error {
	return fmt.Errorf("its text is in %s, which dbSelect does not read yet: dump it again with its text in UTF-8", strings.ToUpper(name))
}

func encodingName(d dialect, name string) string {
	if e, ok := encodingOf(d, name); e == nil && ok {
		if u := strings.ToUpper(name); u == "SQL_ASCII" || u == "ASCII" || u == "BINARY" {
			return u
		}
		return "UTF-8"
	}
	return strings.ToUpper(name)
}

// decode is text in UTF-8. What its encoding can't read is kept as a mark for a letter unknown.
func (r *reader) decode(b []byte) []byte {
	if r.decoded != r.state.encoding {
		r.decoded = r.state.encoding
		r.decoder = nil
		if e, _ := encodingOf(r.dialect, r.decoded); e != nil {
			r.decoder = e.NewDecoder()
		}
	}
	if ascii(b) {
		return b
	}
	if r.decoder == nil {
		if r.dialect != mysql || r.state.encoding != "" || utf8.Valid(b) {
			return b
		}
		// MariaDB's --compatible writes latin1, and no word of it.
		out, err := charmap.Windows1252.NewDecoder().Bytes(b)
		if err != nil {
			return b
		}
		return out
	}
	out, err := r.decoder.Bytes(b)
	if err != nil {
		return b
	}
	return out
}

func (r *reader) decodeAll(names []string) []string {
	for i, name := range names {
		names[i] = string(r.decode([]byte(name)))
	}
	return names
}

func ascii(b []byte) bool {
	for ; len(b) >= 8; b = b[8:] {
		if binary.LittleEndian.Uint64(b)&0x8080808080808080 != 0 {
			return false
		}
	}
	for _, c := range b {
		if c >= 0x80 {
			return false
		}
	}
	return true
}
