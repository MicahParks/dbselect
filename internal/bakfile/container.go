package bakfile

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"io"
	"runtime"
	"sort"
	"sync"

	"github.com/klauspost/compress/zstd"

	"github.com/MicahParks/dbselect/internal/crash"
)

// A compressed or an encrypted backup is a container of its own: a header, then for each backup set a chain of blocks,
// each unpacked by itself, which together are the set as an uncompressed backup has it.
const (
	containerHeader = 4096
	chainHeader     = 28
	// blockMost is the most a block holds.
	blockMost = 64 << 10
	// labelAt is where the header holds the media's label, and labelAtTDE where that of an encrypted database's does.
	labelAt    = 0x1E0
	labelAtTDE = 0x438
	dekAt      = 0x214
)

type packing int

const (
	stored packing = iota
	xpress
	zstded
)

// container is the header of a compressed or an encrypted backup's file.
type container struct {
	packing packing
	// wrapped is the backup's own key under a certificate, nil where the backup is not encrypted, and dek the
	// database's, where that is encrypted.
	wrapped, dek *wrappedKey
	keys         blockKeys
}

func isContainer(head []byte) bool { return bytes.HasPrefix(head, []byte("MSSQLBAK")) }

func readContainer(head []byte) (c *container, err error) {
	defer guard(&err, func() string { return "its header" })
	if version := u32(head, 8); version != 2 {
		return nil, unread("the backup is of version %d of SQL Server's compressed format, which dbSelect does not read", version)
	}
	flags := u32(head, 12)
	c = &container{packing: stored}
	switch layers := flags &^ 0xC0; {
	case flags&0x40 != 0:
		return nil, unread("the backup is compressed by Intel QuickAssist (QAT_DEFLATE), which dbSelect does not read. Back up with MS_XPRESS or ZSTD")
	case layers == 0x1B || layers == 0x1F:
		return nil, unread("it is a compressed backup of an encrypted database by SQL Server 2017 or older, which dbSelect does not read")
	case layers != 0x3 && layers != 0x5 && layers != 0x7 && layers != 0x2B && layers != 0x2F:
		return nil, unread("the backup is packed in a way dbSelect does not know (0x%X)", flags)
	}
	if flags&2 != 0 {
		c.packing = xpress
		if flags&0x80 != 0 {
			c.packing = zstded
		}
	}
	if flags&4 != 0 {
		if c.wrapped, err = readWrapped(head, 0x14); err != nil {
			return nil, err
		}
	}
	if flags&8 != 0 {
		if c.dek, err = readWrapped(head, dekAt); err != nil {
			return nil, err
		}
	}
	return c, nil
}

// chainBlock is one block of a chain: where it is in the file, and in what the chain unpacks to.
type chainBlock struct {
	kind         byte
	at, logical  int64
	size         int
	plain, holds int
}

// The kinds of block: the low half is how it is packed, and the high one what it is encrypted by.
const (
	blockPad       = 0x20
	blockStored    = 0x03
	blockEncrypted = 0x10
	blockTDE       = 0x40
)

// readChainBlock reads the header of a block, and is false where there is none, at the chain's end.
func readChainBlock(b []byte, at int64) (block chainBlock, ok bool, err error) {
	block = chainBlock{kind: b[0], at: at}
	if block.kind == blockPad {
		block.size = 24 + u16(b, 2)
		if b[1] != 0 || block.size < chainHeader && (at+int64(block.size))%512 != 0 {
			return block, false, nil
		}
		return block, true, nil
	}
	if packed := block.kind & 15; block.kind&0x20 == 0 || block.kind&0x80 != 0 || packed != 1 && packed != blockStored {
		return block, false, nil
	}
	block.holds, block.plain = int(b[1])*512, u16(b, 2)
	if block.plain == 0 {
		block.plain = blockMost
	}
	payload := block.plain
	if block.kind&(blockEncrypted|blockTDE) != 0 {
		payload = (block.plain + 15) &^ 15
		if int(u32(b, 20)) != payload {
			return block, false, damaged("an encrypted block at byte %d has two lengths", at)
		}
	}
	block.size = chainHeader + payload
	if block.holds == 0 || block.holds > blockMost || block.kind&15 == blockStored && block.plain != block.holds {
		return block, false, damaged("a block at byte %d has a length it can't have", at)
	}
	return block, true, nil
}

// chain is a backup set out of its container.
type chain struct {
	file      *mediaFile
	container *container
	// at is each block's place in the file and then the chain's end, and logical its place in the set and then its size.
	at, logical []int64
	// cut is a chain that the file ends in the middle of.
	cut bool

	scratch sync.Pool
}

const chainRead = 4 << 20

// hint is what is told of a block's first page before the set's own layout is known.
type hint struct {
	file uint16
	kind byte
	page uint32
}

// readChain walks a set's blocks from its first to its last. Each one's place is only known from the one before, so the
// file is read through once, and the first bytes of every block are unpacked on the way for the pages they begin.
func readChain(ctx context.Context, f *mediaFile, c *container, from, until int64) (*chain, []hint, error) {
	out := &chain{file: f, container: c}
	group, ctx := crash.WithContext(ctx)
	group.SetLimit(runtime.GOMAXPROCS(0))
	var hinted [][]hint
	var logical int64
	at := from
	for ended := false; !ended; {
		if ctx.Err() != nil {
			// A block that does not unpack ends the group too, and says why.
			return nil, nil, cmp.Or(group.Wait(), context.Cause(ctx))
		}
		size := min(chainRead, until-at)
		if size < chainHeader {
			break
		}
		buffer := make([]byte, size)
		if _, err := f.ReadAt(buffer, at); err != nil {
			return nil, nil, err
		}
		var blocks []chainBlock
		read := 0
		for len(buffer)-read >= chainHeader {
			block, ok, err := readChainBlock(buffer[read:], at+int64(read))
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				ended = true
				break
			}
			if len(buffer)-read < block.size {
				if at+int64(read+block.size) > until {
					ended, out.cut = true, true
				}
				break
			}
			block.logical = logical
			logical += int64(block.holds)
			blocks = append(blocks, block)
			out.at, out.logical = append(out.at, block.at), append(out.logical, block.logical)
			read += block.size
		}
		if len(blocks) == 0 {
			if !ended && read == 0 {
				return nil, nil, damaged("a block at byte %d is longer than a block is", at)
			}
			break
		}
		base := at
		at += int64(read)
		if c.wrapped != nil && c.keys.backup == nil || c.dek != nil && c.keys.dek == nil {
			continue
		}
		hints := make([]hint, len(blocks))
		hinted = append(hinted, hints)
		group.Go(func() (err error) {
			defer guard(&err, func() string { return "a compressed block" })
			u := out.unpacker()
			defer out.scratch.Put(u)
			var first [pageHeader]byte
			for i, block := range blocks {
				if err := ctx.Err(); err != nil {
					return err
				}
				if block.holds < pageSize {
					continue
				}
				if err := u.unpack(block, buffer[block.at-base:][:block.size], first[:], true); err != nil {
					return err
				}
				hints[i] = hint{file: uint16(u16(first[:], 36)), kind: first[1], page: u32(first[:], 32)}
				if first[0] != 1 {
					hints[i].kind = 0
				}
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, nil, err
	}
	if len(out.at) == 0 {
		if out.cut || from >= f.size {
			return nil, nil, errCutEarly
		}
		return nil, nil, damaged("no backup set begins at byte %d", from)
	}
	out.at, out.logical = append(out.at, at), append(out.logical, logical)
	var hints []hint
	for _, h := range hinted {
		hints = append(hints, h...)
	}
	return out, hints, nil
}

// startMost is far more than what a set says of itself before its pages takes.
const startMost = 1 << 20

// start unpacks a set from its first block to the first that is damaged.
func (c *container) start(f *mediaFile, from, until int64) (out []byte) {
	var err error
	defer guard(&err, func() string { return "a compressed block" })
	u := &unpacker{container: c}
	for b := make([]byte, chainHeader+blockMost); len(out) < startMost && until-from >= chainHeader; {
		b = b[:min(int64(cap(b)), until-from)]
		if _, err := f.ReadAt(b, from); err != nil {
			return out
		}
		block, ok, err := readChainBlock(b, from)
		if err != nil || !ok || block.size > len(b) {
			return out
		}
		held := make([]byte, block.holds)
		if err := u.unpack(block, b[:block.size], held, false); err != nil {
			return out
		}
		out, from = append(out, held...), from+int64(block.size)
	}
	return out
}

func (c *chain) size() int64 { return c.logical[len(c.logical)-1] }

// unpacker holds what unpacking a block needs, used again for the next.
type unpacker struct {
	container *container
	huffman   huffman
	zstd      *zstd.Decoder
	in, out   []byte
}

func (c *chain) unpacker() *unpacker {
	if u, ok := c.scratch.Get().(*unpacker); ok {
		return u
	}
	return &unpacker{container: c.container}
}

// unpack fills out from a block, header and all. With start, out is only the first bytes of what it holds.
func (u *unpacker) unpack(block chainBlock, b, out []byte, start bool) error {
	if block.holds == 0 {
		return nil
	}
	payload := b[chainHeader:]
	if block.kind&(blockEncrypted|blockTDE) != 0 {
		u.in = append(u.in[:0], payload...)
		payload = u.in
		if block.kind&blockEncrypted != 0 {
			if err := u.container.keys.backup.open(payload, b[4:20]); err != nil {
				return err
			}
		}
		if block.kind&blockTDE != 0 {
			if err := u.container.keys.dek.open(payload, b[4:20]); err != nil {
				return err
			}
		}
	}
	payload = payload[:block.plain]
	switch {
	case block.kind&15 == blockStored:
		copy(out, payload)
		return nil
	case u.container.packing == xpress:
		return unpackXpress(&u.huffman, payload, out, start)
	case u.container.packing == zstded:
		if u.zstd == nil {
			var err error
			u.zstd, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(1<<20), zstd.WithDecoderMaxWindow(1<<20))
			if err != nil {
				return err
			}
		}
		all, err := u.zstd.DecodeAll(payload, u.out[:0])
		if err != nil || len(all) != block.holds {
			return damaged("a compressed block at byte %d does not unpack", block.at)
		}
		u.out = all
		copy(out, all)
		return nil
	}
	return damaged("a block at byte %d is compressed, and the backup says it is not", block.at)
}

// ReadAt reads the set as an uncompressed backup would hold it.
func (c *chain) ReadAt(p []byte, off int64) (n int, err error) {
	defer guard(&err, func() string { return "a compressed block" })
	if off < 0 {
		return 0, damaged("a place before its start")
	}
	// The last block that begins at or before off.
	i := sort.Search(len(c.logical), func(i int) bool { return c.logical[i] > off }) - 1
	var u *unpacker
	var raw, whole []byte
	for n < len(p) {
		if i >= len(c.at)-1 {
			return n, io.EOF
		}
		if u == nil {
			u = c.unpacker()
			defer c.scratch.Put(u)
		}
		size := int(c.at[i+1] - c.at[i])
		if cap(raw) < size {
			raw = make([]byte, max(size, chainHeader))
		}
		raw = raw[:size]
		if _, err := c.file.ReadAt(raw, c.at[i]); err != nil {
			return n, err
		}
		header := raw
		if len(header) < chainHeader {
			header = append(bytes.Clone(raw), make([]byte, chainHeader)...)
		}
		block, ok, err := readChainBlock(header, c.at[i])
		if err != nil {
			return n, err
		}
		if !ok || block.size != size || int64(block.holds) != c.logical[i+1]-c.logical[i] {
			return n, damaged("a block at byte %d is not what it was", c.at[i])
		}
		into := int(off + int64(n) - c.logical[i])
		if into == 0 && len(p)-n >= block.holds {
			if err := u.unpack(block, raw, p[n:n+block.holds], false); err != nil {
				return n, err
			}
			n += block.holds
		} else {
			if cap(whole) < block.holds {
				whole = make([]byte, blockMost)
			}
			whole = whole[:block.holds]
			if err := u.unpack(block, raw, whole, false); err != nil {
				return n, err
			}
			n += copy(p[n:], whole[into:])
		}
		i++
	}
	return n, nil
}

// label is the media's label, which the container's header holds as a block of its own.
func (c *container) label(f *mediaFile) (label []byte, err error) {
	defer guard(&err, func() string { return "its label" })
	at := int64(labelAt)
	if c.dek != nil {
		at = labelAtTDE
	}
	head := make([]byte, chainHeader)
	if _, err := f.ReadAt(head, at); err != nil {
		return nil, err
	}
	block, ok, err := readChainBlock(head, at)
	if err != nil || !ok || block.holds == 0 {
		return nil, damaged("its header has no label")
	}
	b := make([]byte, block.size)
	if _, err := f.ReadAt(b, at); err != nil {
		return nil, err
	}
	label = make([]byte, block.holds)
	u := &unpacker{container: c}
	if err := u.unpack(block, b, label, false); err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(label, []byte("TAPE")) {
		return nil, damaged("its header has no label")
	}
	return label, nil
}

// filemarks are where the file says its sets end, or nothing where it is cut short. A set takes two of them: one after
// its blocks, and one after what closes it.
func filemarks(f *mediaFile, blockSize int64) []int64 {
	if f.size < 4*blockSize || f.size%blockSize != 0 {
		return nil
	}
	var marks []int64
	end := f.size - blockSize
	for at := end; ; {
		b := make([]byte, blockSize)
		if _, err := f.ReadAt(b, at); err != nil || !isFilemark(b) {
			return nil
		}
		room, used, from := int64(u32(b, 52)), int64(u32(b, 56)), int64(u32(b, 60))
		if used == 0 || used > room || from < 64 || from+8*used > blockSize {
			return nil
		}
		earlier := make([]int64, used)
		for i := range earlier {
			earlier[used-1-int64(i)] = int64(binary.LittleEndian.Uint64(b[from+8*int64(i):]))
		}
		for i, mark := range earlier {
			if mark < 0 || mark >= at || mark%blockSize != 0 || i > 0 && mark <= earlier[i-1] {
				return nil
			}
		}
		marks = append(earlier, marks...)
		// The first is right after the header, and a list that is full begins with the filemark whose list goes on.
		if earlier[0] <= max(2*blockSize, 3072) {
			return append(marks, end)
		}
		if used != room {
			return nil
		}
		at = earlier[0]
	}
}

func isFilemark(b []byte) bool {
	return len(b) >= tapeHeader && bytes.HasPrefix(b, []byte("SFMB")) && tapeSum(b[:50]) == uint16(u16(b, 50))
}
