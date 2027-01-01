// Package accessfile reads Microsoft Access databases, .mdb and .accdb, from Access 97 on: their tables, rows,
// relationships, saved queries, and attached files. It only reads, and needs neither Access nor a driver.
//
// It is a port to Go of the reading parts of Jackcess and Jackcess Encrypt, by James Ahlborn and others, which are
// under the Apache License 2.0. A file is never trusted: every length, place, and pointer in it is checked.
package accessfile

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

// Version is the format a file is of.
type Version int

const (
	Access97 Version = iota
	Access2000
	Access2007
	Access2010
	Access2016
	Access2019
	// Money is Microsoft Money's, whose files are Access's by another name.
	Money
)

func (v Version) String() string {
	switch v {
	case Access97:
		return "Access 97"
	case Access2000:
		return "Access 2000 to 2003"
	case Access2007:
		return "Access 2007"
	case Access2010:
		return "Access 2010 to 2013"
	case Access2016:
		return "Access 2016"
	case Access2019:
		return "Access 2019 or later"
	case Money:
		return "Microsoft Money"
	}
	return "Access"
}

// layout is where a format keeps things. A place below zero is one the format does not have.
type layout struct {
	version  Version
	pageSize int
	// masked is how much of the first page, from maskedAt on, is under the mask.
	masked int
	// passwordDate is a date whose number is over the password, at passwordAt.
	passwordDate, passwordSize int
	// Of a table's definition.
	rowCount, varColumns, columns, indexSlots, indexes, ownedPages, indexBlock int
	indexSize, columnSize, nameSize                                            int
	beforeIndexFlags, afterIndexFlags, beforeSlot, afterSlot, beforeIndex      int
	// Of a column's definition.
	columnNumber, columnPrecision, columnScale, columnCodePage, columnComplex int
	columnFlags, columnMore, columnLength, columnVar, columnFixed             int
	// Of a data page and a row: countSize is of the number of columns a row has, and offsetSize of a place in it.
	rowsOnPage, rowStart, countSize, offsetSize int
}

const (
	versionAt    = 0x14
	engineNameAt = 4
	maskedAt     = 24
	codePageAt   = 60
	keyAt        = 62
	passwordAt   = 66
)

const nextDefinition = 4

var jet3 = layout{
	version: Access97, pageSize: 2048, masked: 126, passwordDate: -1, passwordSize: 20,
	rowCount: 12, varColumns: 23, columns: 25, indexSlots: 27, indexes: 31, ownedPages: 35, indexBlock: 43,
	indexSize: 8, columnSize: 18, nameSize: 1,
	columnNumber: 1, columnPrecision: 11, columnScale: 12, columnCodePage: 11, columnComplex: -1,
	columnFlags: 13, columnMore: -1, columnLength: 16, columnVar: 3, columnFixed: 14,
	rowsOnPage: 8, rowStart: 10, countSize: 1, offsetSize: 1,
}

var jet4 = layout{
	version: Access2000, pageSize: 4096, masked: 128, passwordDate: 114, passwordSize: 40,
	rowCount: 16, varColumns: 43, columns: 45, indexSlots: 47, indexes: 51, ownedPages: 55, indexBlock: 63,
	indexSize: 12, columnSize: 25, nameSize: 2,
	beforeIndexFlags: 4, afterIndexFlags: 5, beforeSlot: 4, afterSlot: 4, beforeIndex: 4,
	columnNumber: 5, columnPrecision: 11, columnScale: 12, columnCodePage: -1, columnComplex: -1,
	columnFlags: 15, columnMore: 16, columnLength: 23, columnVar: 7, columnFixed: 21,
	rowsOnPage: 12, rowStart: 14, countSize: 2, offsetSize: 2,
}

func layoutOf(head []byte) (*layout, error) {
	if !Is(head) {
		return nil, errors.New("it is not an Access database: it does not begin as one")
	}
	l := jet4
	switch code := head[versionAt]; code {
	case 0:
		l = jet3
	case 1:
		if bytes.HasPrefix(head[engineNameAt:], moneyName) {
			l.version = Money
		}
	case 2, 3, 5, 6:
		l.version = map[byte]Version{2: Access2007, 3: Access2010, 5: Access2016, 6: Access2019}[code]
		l.columnComplex = 11
	default:
		return nil, fmt.Errorf("it is of a version of Access that dbSelect does not know (%d)", code)
	}
	return &l, nil
}

var moneyName = []byte("MSISAM Database")

// headSize is how much of a file Is looks at.
const headSize = 32

// Is reports a file that begins as an Access database does.
func Is(head []byte) bool {
	if len(head) < headSize || !bytes.Equal(head[:4], []byte{0, 1, 0, 0}) {
		return false
	}
	name := head[engineNameAt:]
	return bytes.HasPrefix(name, []byte("Standard Jet DB\x00")) || bytes.HasPrefix(name, []byte("Standard ACE DB\x00")) || bytes.HasPrefix(name, moneyName)
}

// headerMask is over the first page of every file.
const headerMask = "\xb5\x6f\x03\x62\x61\x08\xc2\x55\xeb\xa9\x67\x72\x43\x3f\x00\x9c\x7a\x9f\x90\xff\x80\x9a\x31\xc5\x79\xba\xed\x30\xbc\xdf\xcc\x9d" +
	"\x63\xd9\xe4\xc3\x7b\x42\xfb\x8a\xbc\x4e\x86\xfb\xec\x37\x5d\x44\x9c\xfa\xc6\x5e\x28\xe6\x13\xb6\x8a\x60\x54\x94\x7b\x36\xf5\x72" +
	"\xdf\xb1\x77\xf4\x13\x43\xcf\xaf\xb1\x33\x34\x61\x79\x5b\x92\xb5\x7c\x2a\x05\xf1\x7c\x99\x01\x1b\x98\xfd\x12\x4f\x4a\x94\x6c\x3e" +
	"\x60\x26\x5f\x95\xf8\xd0\x89\x24\x85\x67\xc6\x1f\x27\x44\xd2\xee\xcf\x65\xed\xff\x07\xc7\x46\xa1\x78\x16\x0c\xed\xe9\x2d\x62\xd4"

// The kinds of page, by their first byte.
const (
	pageData  = 1
	pageTable = 2
	pageUsage = 5
)

// Type is a column's type, by Access's own number for it.
type Type uint8

const (
	Boolean          Type = 1
	Byte             Type = 2
	Integer          Type = 3
	Long             Type = 4
	Currency         Type = 5
	Single           Type = 6
	Double           Type = 7
	DateTime         Type = 8
	Binary           Type = 9
	ShortText        Type = 10
	OLE              Type = 11
	LongText         Type = 12
	GUID             Type = 15
	Decimal          Type = 16
	BigBinary        Type = 17
	Complex          Type = 18
	BigInteger       Type = 19
	DateTimeExtended Type = 20
)

var typeNames = map[Type]string{
	Boolean: "Yes/No", Byte: "Byte", Integer: "Integer", Long: "Long Integer", Currency: "Currency", Single: "Single", Double: "Double",
	DateTime: "Date/Time", Binary: "Binary", ShortText: "Short Text", OLE: "OLE Object", LongText: "Long Text", GUID: "Replication ID",
	Decimal: "Decimal", BigBinary: "Binary", Complex: "Complex", BigInteger: "Large Number", DateTimeExtended: "Date/Time Extended",
}

// String is what Access calls the type.
func (t Type) String() string {
	if name, ok := typeNames[t]; ok {
		return name
	}
	return fmt.Sprintf("Unknown (%d)", uint8(t))
}

func (t Type) known() bool { return typeNames[t] != "" }

// fixedSize is how many bytes a value takes of a type whose values are all of one size, else zero.
func (t Type) fixedSize() int {
	switch t {
	case Boolean, Byte:
		return 1
	case Integer:
		return 2
	case Long, Single, Complex:
		return 4
	case Currency, Double, DateTime, BigInteger:
		return 8
	case GUID:
		return 16
	case Decimal:
		return 17
	case DateTimeExtended:
		return 42
	case BigBinary:
		return 3992
	}
	return 0
}

// DamagedError is a file that contradicts itself.
type DamagedError struct{ What string }

func (e *DamagedError) Error() string { return "the file is damaged: " + e.What }

func damaged(format string, args ...any) error {
	return &DamagedError{What: fmt.Sprintf(format, args...)}
}

// reader takes values one after another from bytes that may end too soon: it then gives zeros, and err says so.
type reader struct {
	b   []byte
	at  int
	err error
}

func (r *reader) bytes(n int) []byte {
	if n < 0 || n > len(r.b)-r.at || r.err != nil {
		if r.err == nil {
			r.err = damaged("something in it ends early")
		}
		return nil
	}
	r.at += n
	return r.b[r.at-n : r.at]
}

func (r *reader) skip(n int) { r.bytes(n) }
func (r *reader) left() int  { return len(r.b) - r.at }

func (r *reader) u8() int {
	if b := r.bytes(1); b != nil {
		return int(b[0])
	}
	return 0
}

func (r *reader) u16() int {
	if b := r.bytes(2); b != nil {
		return int(binary.LittleEndian.Uint16(b))
	}
	return 0
}

func (r *reader) u32() uint32 {
	if b := r.bytes(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

// pointer is a row's place: its number on a page, and the page's.
func pointer(b []byte) (row int, page uint32) {
	return int(b[0]), uint32(b[1]) | uint32(b[2])<<8 | uint32(b[3])<<16
}
