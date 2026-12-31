package parquetfile

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/gzip"
	"github.com/klauspost/compress/snappy"
	"github.com/klauspost/compress/zstd"
	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/encoding/delta"
	"github.com/parquet-go/parquet-go/format"
)

// deltaSize is what a page of texts, each written as what it shares with the one before it, unpacks to. The library
// makes room for all of it, and a page of a few bytes can say it is terabytes.
func deltaSize(r io.ReaderAt, at int64, header *format.PageHeader, codec format.CompressionCodec, repeated, optional bool) (int64, error) {
	page := make([]byte, header.CompressedPageSize)
	if n, err := r.ReadAt(page, at); n < len(page) {
		return 0, damaged(fmt.Sprintf("a page cannot be read: %v", err))
	}
	size := int64(header.UncompressedPageSize)
	if header.Type == format.DataPageV2 {
		v2 := &header.DataPageHeaderV2.V
		levels := int64(v2.RepetitionLevelsByteLength) + int64(v2.DefinitionLevelsByteLength)
		if v2.RepetitionLevelsByteLength < 0 || v2.DefinitionLevelsByteLength < 0 || levels > int64(len(page)) || levels > size {
			return 0, damaged("a page's levels are longer than the page")
		}
		page, size = page[levels:], size-levels
		if v2.IsCompressed.Valid && !v2.IsCompressed.V {
			codec = format.Uncompressed
		}
		repeated, optional = false, false
	}
	page, err := unpack(codec, page, size)
	if err != nil {
		return 0, damaged("a page cannot be unpacked: " + err.Error())
	}
	for _, levels := range []bool{repeated, optional} {
		if !levels {
			continue
		}
		if len(page) < 4 || uint64(binary.LittleEndian.Uint32(page)) > uint64(len(page)-4) {
			return 0, damaged("a page's levels are longer than the page")
		}
		page = page[4+binary.LittleEndian.Uint32(page):]
	}
	return int64((&delta.ByteArrayEncoding{}).EstimateDecodeByteArraySize(page)), nil
}

// unpack decompresses a page, no further than the size its header gives.
func unpack(codec format.CompressionCodec, page []byte, size int64) ([]byte, error) {
	var from io.Reader
	switch codec {
	case format.Uncompressed:
		return page, nil
	case format.Snappy:
		if n, err := snappy.DecodedLen(page); err != nil || int64(n) > size {
			return nil, fmt.Errorf("it holds more than the %d bytes it says", size)
		}
		return snappy.Decode(nil, page)
	case format.Gzip:
		r, err := gzip.NewReader(bytes.NewReader(page))
		if err != nil {
			return nil, err
		}
		from = r
	case format.Zstd:
		r, err := zstd.NewReader(bytes.NewReader(page), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(maxPage))
		if err != nil {
			return nil, err
		}
		defer r.Close()
		from = r
	case format.Brotli:
		from = brotli.NewReader(bytes.NewReader(page))
	default:
		// LZ4 unpacks to 255 times its size at most, and any other codec is refused.
		return parquet.LookupCompressionCodec(codec).Decode(make([]byte, 0, size), page)
	}
	out, err := io.ReadAll(io.LimitReader(from, size+1))
	if err == nil && int64(len(out)) > size {
		err = fmt.Errorf("it holds more than the %d bytes it says", size)
	}
	return out, err
}
