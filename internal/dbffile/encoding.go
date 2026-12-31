package dbffile

import (
	"bytes"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"
)

// singles are the encodings of a byte a character, and multis those of more.
var (
	singles = map[string]*charmap.Charmap{
		"cp437": charmap.CodePage437, "cp850": charmap.CodePage850, "cp852": charmap.CodePage852, "cp860": charmap.CodePage860,
		"cp863": charmap.CodePage863, "cp865": charmap.CodePage865, "cp866": charmap.CodePage866, "iso-8859-1": charmap.ISO8859_1,
		"windows-874": charmap.Windows874, "windows-1250": charmap.Windows1250, "windows-1251": charmap.Windows1251,
		"windows-1252": charmap.Windows1252, "windows-1253": charmap.Windows1253, "windows-1254": charmap.Windows1254,
		"windows-1255": charmap.Windows1255, "windows-1256": charmap.Windows1256, "windows-1257": charmap.Windows1257,
		"windows-1258": charmap.Windows1258, "macintosh": charmap.Macintosh, "x-mac-cyrillic": charmap.MacintoshCyrillic,
	}
	multis = map[string]encoding.Encoding{
		"shift_jis": japanese.ShiftJIS, "euc-jp": japanese.EUCJP, "gb18030": simplifiedchinese.GB18030,
		"big5": traditionalchinese.Big5, "euc-kr": korean.EUCKR,
	}
)

// drivers are the encodings by the number a header names one by. One that is not read is not among them.
var drivers = map[byte]string{
	0x01: "cp437", 0x02: "cp850", 0x03: "windows-1252", 0x04: "macintosh", 0x08: "cp865", 0x09: "cp437", 0x0A: "cp850", 0x0B: "cp437",
	0x0D: "cp437", 0x0E: "cp850", 0x0F: "cp437", 0x10: "cp850", 0x11: "cp437", 0x12: "cp850", 0x13: "shift_jis", 0x14: "cp850",
	0x15: "cp437", 0x16: "cp850", 0x17: "cp865", 0x18: "cp437", 0x19: "cp437", 0x1A: "cp850", 0x1B: "cp437", 0x1C: "cp863",
	0x1D: "cp850", 0x1F: "cp852", 0x22: "cp852", 0x23: "cp852", 0x24: "cp860", 0x25: "cp850", 0x26: "cp866", 0x37: "cp850",
	0x40: "cp852", 0x4D: "gb18030", 0x4E: "euc-kr", 0x4F: "big5", 0x50: "windows-874", 0x57: "windows-1252", 0x58: "windows-1252",
	0x59: "windows-1252", 0x64: "cp852", 0x65: "cp866", 0x66: "cp865", 0x6C: "cp863", 0x78: "big5", 0x79: "euc-kr", 0x7A: "gb18030",
	0x7B: "shift_jis", 0x7C: "windows-874", 0x7D: "windows-1255", 0x7E: "windows-1256", 0x87: "cp852", 0x96: "x-mac-cyrillic",
	0xC8: "windows-1250", 0xC9: "windows-1251", 0xCA: "windows-1254", 0xCB: "windows-1253", 0xCC: "windows-1257",
}

// driverNamed is an encoding by the name dBASE 7 gives a language driver, "DB850US0" or "DBWINUS0".
func driverNamed(name []byte) string {
	rest, ok := strings.CutPrefix(string(name), "DB")
	switch {
	case !ok || len(rest) < 3:
		return ""
	case rest[:3] == "WIN":
		return "windows-1252"
	}
	return Named(rest[:3])
}

// numbered are the encodings by their number alone, as a .cpg file may name one.
var numbered = map[string]string{
	"65001": "utf-8", "932": "shift_jis", "936": "gb18030", "949": "euc-kr", "950": "big5", "874": "windows-874",
	"88591": "iso-8859-1", "28591": "iso-8859-1", "54936": "gb18030", "51932": "euc-jp", "10000": "macintosh", "10007": "x-mac-cyrillic",
}

// Named is an encoding's name as this package has it, by any of the ways a .cpg file writes one: "UTF-8", "1252",
// "ANSI 1252", "CP850", "ISO 88591". It is empty where none is known.
func Named(text string) string {
	word := strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '_' || r == '\ufeff' || r < ' ' {
			return -1
		}
		return r
	}, strings.ToLower(text))
	switch word {
	case "utf8":
		return "utf-8"
	case "sjis", "shiftjis":
		return "shift_jis"
	case "eucjp":
		return "euc-jp"
	case "gbk", "gb2312", "gb18030":
		return "gb18030"
	case "big5":
		return "big5"
	case "euckr":
		return "euc-kr"
	case "latin1":
		return "iso-8859-1"
	}
	for _, before := range []string{"windows", "ansi", "oem", "ibm", "cp", "iso", "ms", "win"} {
		word = strings.TrimPrefix(word, before)
	}
	if name := numbered[word]; name != "" {
		return name
	}
	for _, before := range []string{"cp", "windows-"} {
		if singles[before+word] != nil {
			return before + word
		}
	}
	return ""
}

// Encoding turns a file's text into UTF-8. It is one goroutine's.
type Encoding struct {
	single *charmap.Charmap
	multi  *encoding.Decoder
}

// EncodingOf is an encoding by its name. It is not ok where there is none.
func EncodingOf(name string) (*Encoding, bool) {
	if c := singles[name]; c != nil {
		return &Encoding{single: c}, true
	}
	if e := multis[name]; e != nil {
		return &Encoding{multi: e.NewDecoder()}, true
	}
	return &Encoding{}, name == "utf-8"
}

// Append appends v to out as UTF-8. What the encoding does not read is U+FFFD.
func (e *Encoding) Append(out, v []byte) []byte {
	switch {
	case !bytes.ContainsFunc(v, func(r rune) bool { return r >= utf8.RuneSelf }):
		return append(out, v...)
	case e.single != nil:
		for _, c := range v {
			out = utf8.AppendRune(out, e.single.DecodeByte(c))
		}
		return out
	case e.multi != nil:
		text, err := e.multi.Bytes(v)
		if err != nil {
			return append(out, bytes.ToValidUTF8(v, []byte("\uFFFD"))...)
		}
		return append(out, text...)
	}
	return append(out, bytes.ToValidUTF8(v, []byte("\uFFFD"))...)
}
