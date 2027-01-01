package bakfile

import (
	"bytes"
	"crypto/cipher"
	"encoding/binary"
	"math/bits"
)

// The bits of a page's flags that say how it was written. A database's first key marks its pages with the higher of
// pageLocked's bits, the key made in its place with the lower, and so on in turn.
const (
	pageTorn   = 0x0100
	pageSummed = 0x0200
	pageLocked = 0x0C00
)

// What is wrong with a page as it is in the backup.
type fault byte

const (
	faultSum fault = iota + 1
	faultNoKey
	faultOtherKey
)

func (s *pageStore) faulty(f fault, id pageID) error {
	switch f {
	case faultSum:
		return damaged("page %s does not add up to its checksum", id)
	case faultNoKey:
		if s.locked != nil {
			return s.locked
		}
		return unread("page %s is encrypted, and the backup does not name its key in a form dbSelect knows", id)
	}
	return unread("page %s is encrypted with a key that the database replaced, which the backup does not hold", id)
}

// sum is a page's checksum, taken as if the four bytes that keep it were none.
func (p page) sum() uint32 {
	var sum uint32
	for sector := range pageSize / logSector {
		var all uint64
		for b := p[sector*logSector:][:logSector]; len(b) >= 32; b = b[32:] {
			all ^= binary.LittleEndian.Uint64(b) ^ binary.LittleEndian.Uint64(b[8:]) ^ binary.LittleEndian.Uint64(b[16:]) ^ binary.LittleEndian.Uint64(b[24:])
		}
		sum ^= bits.RotateLeft32(uint32(all)^uint32(all>>32), 15-sector)
	}
	return sum ^ bits.RotateLeft32(u32(p, 60), 15)
}

// settle makes a page what it was before it was written: its torn bits put back, and its bytes opened.
func (s *pageStore) settle(p page) fault {
	if p[0] != 1 || p.kind() == pagePad {
		return 0
	}
	flags := u16(p, 4)
	if flags&pageTorn != 0 {
		// The last two bits of each sector are the server's mark, and what stood there is in the header.
		kept := u32(p, 60)
		for sector := 1; sector < pageSize/logSector; sector++ {
			last := &p[sector*logSector+logSector-1]
			*last = *last&^3 | byte(kept>>(2*sector))&3
		}
	}
	summed := flags&pageSummed != 0
	if summed && p.sum() != u32(p, 60) {
		return faultSum
	}
	locked := uint32(flags & pageLocked)
	if locked == 0 {
		return 0
	}
	if len(s.deks) == 0 {
		return faultNoKey
	}
	if !summed {
		// Nothing tells a page opened with the wrong key, so only the pages of one key are.
		if s.marked.CompareAndSwap(0, locked); len(s.deks) > 1 || s.marked.Load() != locked {
			return faultOtherKey
		}
		s.deks[0].openPage(p)
		return 0
	}
	stored := bytes.Clone(p)
	for _, key := range s.deks {
		copy(p, stored)
		key.openPage(p)
		if p.sum() == u32(p, 60) {
			return 0
		}
	}
	return faultOtherKey
}

// openPage opens an encrypted page: all but its header, which becomes that of the same page in the clear.
func (k *blockKey) openPage(p page) {
	iv := make([]byte, k.block.BlockSize())
	copy(iv, p[32:38])
	body := p[pageHeader:]
	body = body[:len(body)/len(iv)*len(iv)]
	cipher.NewCBCDecrypter(k.block, iv).CryptBlocks(body, body)
	p[5] &^= pageLocked >> 8
	copy(p[60:64], p[64:68])
	clear(p[64:68])
}
