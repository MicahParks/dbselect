package parquetfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/parquet-go/parquet-go/encoding/thrift"
	"github.com/parquet-go/parquet-go/format"
)

const (
	magic          = "PAR1"
	magicEncrypted = "PARE"

	// maxFooter bounds the footer, and maxStructs what it holds: decoded, it takes many times its size.
	maxFooter  = 32 << 20
	maxStructs = 1 << 20
	// maxElements and maxDepth bound a schema, which the library reads by calling itself.
	maxElements = 20_000
	maxDepth    = 64
	// maxThrift is how deep a footer's or a page header's own fields may go. A field the library does not know is
	// skipped by calling itself, and a stack that overflows ends the process.
	maxThrift = 16
	// pageHeader is how much of a page's header is read at first, and maxPageHeader at most: its statistics hold
	// whole values.
	pageHeader    = 1 << 10
	maxPageHeader = 16 << 20
	// maxPage and maxPageValues bound one page, or a dictionary, unpacked: it is held whole.
	maxPage       = 256 << 20
	maxPageValues = 1 << 24
	// maxOpen bounds what the columns of a row group, read side by side, hold at once, and maxRow one row of them.
	maxOpen = 1 << 30
	maxRow  = 256 << 20
	// A file may unpack to minUnpacked, or to unpackedRatio times its size where that is more.
	minUnpacked   = 2 << 30
	unpackedRatio = 200
)

// plainDictionary is how older writers name a dictionary's plain encoding, which the library marks as deprecated.
const plainDictionary = format.Encoding(2)

var compactProtocol = &thrift.CompactProtocol{}

// readFooter reads a file's metadata after checking that decoding it is safe.
func readFooter(r io.ReaderAt, size int64) (*format.FileMetaData, error) {
	var head [4]byte
	var tail [8]byte
	if size < int64(len(head)+len(tail)) {
		return nil, ErrNotParquet
	}
	if _, err := r.ReadAt(head[:], 0); err != nil {
		return nil, err
	}
	if _, err := r.ReadAt(tail[:], size-int64(len(tail))); err != nil {
		return nil, err
	}
	switch end := string(tail[4:]); {
	case end == magicEncrypted || string(head[:]) == magicEncrypted:
		return nil, ErrEncrypted
	case string(head[:]) != magic && end != magic:
		return nil, ErrNotParquet
	case end != magic:
		return nil, damaged("it does not end as a Parquet file does, so its end is missing")
	case string(head[:]) != magic:
		return nil, damaged("it does not begin as a Parquet file does")
	}
	length := int64(binary.LittleEndian.Uint32(tail[:4]))
	if length > size-int64(len(head)+len(tail)) {
		return nil, damaged("its footer is longer than the file")
	}
	if length > maxFooter {
		return nil, damaged(fmt.Sprintf("its footer is %d bytes, and no more than %d are read", length, maxFooter))
	}
	footer := make([]byte, length)
	if _, err := r.ReadAt(footer, size-int64(len(tail))-length); err != nil {
		return nil, err
	}
	c := compact{b: footer}
	if err := c.structure(0); err != nil {
		return nil, damaged("its footer cannot be read: " + err.Error())
	}
	meta := &format.FileMetaData{}
	if err := thrift.Unmarshal(compactProtocol, footer[:c.i], meta); err != nil {
		return nil, damaged("its footer cannot be read: " + err.Error())
	}
	if meta.EncryptionAlgorithm.Value != nil {
		return nil, ErrEncrypted
	}
	if c.i != len(footer) {
		return nil, damaged("its footer holds more than it says")
	}
	return meta, checkMeta(meta)
}

func checkMeta(meta *format.FileMetaData) error {
	if len(meta.Schema) > maxElements {
		return damaged(fmt.Sprintf("its schema holds %d elements, and no more than %d are read", len(meta.Schema), maxElements))
	}
	// open counts the children each group being read still lacks.
	var open []int32
	for i, e := range meta.Schema {
		for len(open) > 0 && open[len(open)-1] == 0 {
			open = open[:len(open)-1]
		}
		if i > 0 {
			if len(open) == 0 {
				return damaged("its schema holds columns outside of its root")
			}
			open[len(open)-1]--
		}
		if !e.Type.Valid {
			children := e.NumChildren.V
			if children < 0 || int(children) > len(meta.Schema) {
				return damaged("its schema holds a group with an impossible number of children")
			}
			if open = append(open, children); len(open) > maxDepth {
				return damaged(fmt.Sprintf("its schema is more than %d levels deep", maxDepth))
			}
		}
	}
	for _, g := range meta.RowGroups {
		if g.NumRows < 0 {
			return damaged("a row group holds a negative number of rows")
		}
		for i := range g.Columns {
			switch c := &g.Columns[i]; {
			case c.CryptoMetadata.Value != nil || len(c.EncryptedColumnMetadata) > 0:
				return ErrEncrypted
			case c.FilePath != "":
				return damaged("its columns are in another file")
			}
		}
	}
	return nil
}

// checkPages walks a column chunk's page headers before the library reads one: it makes room for a page by the size
// the header claims. held is the most the chunk takes in memory at a time, its dictionary and its greatest page, and
// pages how many of its data hold all its values: the chunk may go on after them, unchecked.
func checkPages(r io.ReaderAt, size int64, m *format.ColumnMetaData, repeated, optional bool) (held int64, pages int, err error) {
	at := m.DataPageOffset
	if m.DictionaryPageOffset != 0 {
		at = m.DictionaryPageOffset
	}
	if m.NumValues == 0 && m.TotalCompressedSize == 0 {
		return 0, 0, nil
	}
	if at < int64(len(magic)) || m.TotalCompressedSize < 0 || at > size-m.TotalCompressedSize {
		return 0, 0, damaged("a column's data is outside of the file")
	}
	end := at + m.TotalCompressedSize
	var dictionary, page, values int64
	for at < end && values < m.NumValues {
		header, n, err := readPageHeader(r, at, end)
		if err != nil {
			return 0, 0, err
		}
		at += int64(n)
		if header.CompressedPageSize < 0 || int64(header.CompressedPageSize) > end-at || header.UncompressedPageSize < 0 {
			return 0, 0, damaged("a page is longer than its column")
		}
		count := int64(header.DataPageHeader.V.NumValues) + int64(header.DataPageHeaderV2.V.NumValues) + int64(header.DictionaryPageHeader.V.NumValues)
		if count < 0 {
			return 0, 0, damaged("a page holds a negative number of values")
		}
		if header.UncompressedPageSize > maxPage || header.CompressedPageSize > maxPage || count > maxPageValues {
			return 0, 0, &TooLargeError{Limit: maxPage, What: "one page of it"}
		}
		// A value takes a level or two and its place in the dictionary beside its bytes.
		took := int64(header.UncompressedPageSize) + 6*count
		if header.DataPageHeader.V.Encoding == format.DeltaByteArray || header.DataPageHeaderV2.V.Encoding == format.DeltaByteArray {
			unpacked, err := deltaSize(r, at, header, m.Codec, repeated, optional)
			if err != nil {
				return 0, 0, err
			}
			if unpacked > maxPage {
				return 0, 0, &TooLargeError{Limit: maxPage, What: "one page of it"}
			}
			took += unpacked
		}
		at += int64(header.CompressedPageSize)
		if header.Type == format.DictionaryPage {
			if e := header.DictionaryPageHeader.V.Encoding; e != format.Plain && e != plainDictionary {
				return 0, 0, damaged("a dictionary is written in a way no dictionary is")
			}
			dictionary = max(dictionary, took)
			continue
		}
		page = max(page, took)
		values += count
		pages++
	}
	return dictionary + page, pages, nil
}

func readPageHeader(r io.ReaderAt, at, end int64) (*format.PageHeader, int, error) {
	for window := int64(pageHeader); ; window *= 8 {
		b := make([]byte, min(window, end-at))
		if n, err := r.ReadAt(b, at); n < len(b) {
			return nil, 0, damaged(fmt.Sprintf("a page cannot be read: %v", err))
		}
		c := compact{b: b}
		err := c.structure(0)
		if errors.Is(err, errShort) && window < end-at && window < maxPageHeader {
			continue
		}
		if err != nil {
			return nil, 0, damaged("a page's header cannot be read: " + err.Error())
		}
		header := &format.PageHeader{}
		if err := thrift.Unmarshal(compactProtocol, b[:c.i], header); err != nil {
			return nil, 0, damaged("a page's header cannot be read: " + err.Error())
		}
		return header, c.i, nil
	}
}

var (
	errShort = errors.New("it ends early")
	errDeep  = errors.New("it is nested too deep")
	errMany  = errors.New("it holds too much")
	errThing = errors.New("it holds a type that does not exist")
)

// compact steps over Thrift's compact encoding, allocating nothing, to find a structure's end and to refuse one
// nested deeper, or holding more, than is safe to decode.
type compact struct {
	b       []byte
	i       int
	structs int
}

// The compact protocol's types.
const (
	thriftStop = iota
	thriftTrue
	thriftFalse
	thriftByte
	thriftI16
	thriftI32
	thriftI64
	thriftDouble
	thriftBinary
	thriftList
	thriftSet
	thriftMap
	thriftStruct
	thriftUUID
)

func (c *compact) structure(depth int) error {
	if depth > maxThrift {
		return errDeep
	}
	if c.structs++; c.structs > maxStructs {
		return errMany
	}
	for {
		head, err := c.byte()
		if err != nil {
			return err
		}
		typ := head & 0x0f
		if typ == thriftStop {
			return nil
		}
		if head>>4 == 0 {
			if _, err := c.varint(); err != nil {
				return err
			}
		}
		if typ == thriftTrue || typ == thriftFalse {
			continue
		}
		if err := c.value(typ, depth); err != nil {
			return err
		}
	}
}

func (c *compact) value(typ byte, depth int) error {
	switch typ {
	case thriftTrue, thriftFalse, thriftByte:
		return c.skip(1)
	case thriftI16, thriftI32, thriftI64:
		_, err := c.varint()
		return err
	case thriftDouble:
		return c.skip(8)
	case thriftUUID:
		return c.skip(16)
	case thriftBinary:
		n, err := c.varint()
		if err != nil {
			return err
		}
		return c.skip(n)
	case thriftStruct:
		return c.structure(depth + 1)
	case thriftList, thriftSet:
		head, err := c.byte()
		if err != nil {
			return err
		}
		n := uint64(head >> 4)
		if n == 15 {
			if n, err = c.varint(); err != nil {
				return err
			}
		}
		return c.items(n, depth, head&0x0f)
	case thriftMap:
		n, err := c.varint()
		if err != nil || n == 0 {
			return err
		}
		types, err := c.byte()
		if err != nil {
			return err
		}
		return c.items(n, depth, types>>4, types&0x0f)
	}
	return errThing
}

// items steps over n items, each a value of every type.
func (c *compact) items(n uint64, depth int, types ...byte) error {
	if depth >= maxThrift {
		return errDeep
	}
	if n > uint64(len(c.b)-c.i) {
		return errShort
	}
	for range n {
		for _, typ := range types {
			if err := c.value(typ, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *compact) byte() (byte, error) {
	if c.i >= len(c.b) {
		return 0, errShort
	}
	c.i++
	return c.b[c.i-1], nil
}

func (c *compact) varint() (uint64, error) {
	n, size := binary.Uvarint(c.b[c.i:])
	if size == 0 {
		return 0, errShort
	}
	if size < 0 {
		return 0, errThing
	}
	c.i += size
	return n, nil
}

func (c *compact) skip(n uint64) error {
	if n > uint64(len(c.b)-c.i) {
		return errShort
	}
	c.i += int(n)
	return nil
}
