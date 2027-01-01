package xlsfile

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/bits"
	"unicode/utf16"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/officecrypt"
)

// unlock makes the key of a workbook by what its record says of it and the password. Without one it tries Excel's own,
// as Excel does.
func unlock(stated []byte, old *old, password string) (key, error) {
	given := password != ""
	if !given {
		password = bookfile.DefaultPassword
	}
	k, ok, err := keyOf(stated, old, password)
	switch {
	case err != nil:
		return nil, err
	case !ok && given:
		return nil, bookfile.ErrPassword
	case !ok:
		return nil, bookfile.ErrLocked
	}
	return k, nil
}

func keyOf(stated []byte, old *old, password string) (_ key, ok bool, _ error) {
	f := &fields{b: stated}
	if old != nil || f.u16() == 0 {
		own, check := uint16(f.u16()), uint16(f.u16())
		if f.short {
			return nil, false, bookfile.ErrCorrupt
		}
		k, ok := newMask(password, own, check)
		return k, ok, nil
	}
	major, minor := f.u16(), f.u16()
	read := officecrypt.CryptoAPI
	switch {
	case major == 1 && minor == 1:
		read = officecrypt.BinaryRC4
	case minor != 2 || major < 2 || major > 4:
		return nil, false, fmt.Errorf("it is encrypted in a way that is not read (version %d.%d)", major, minor)
	}
	var secret []byte
	for _, c := range utf16.Encode([]rune(password)) {
		secret = binary.LittleEndian.AppendUint16(secret, c)
	}
	c, ok, err := read(f.b, secret[:min(len(secret), 2*255)])
	if errors.Is(err, officecrypt.ErrShort) {
		err = bookfile.ErrCorrupt
	}
	return &blocks{Cipher: c, held: -1}, ok, err
}

const blockSize = 1024

// blocks is the key of a workbook encrypted by RC4. Each block of the stream has a key of its own, and the bytes that are
// not encrypted take their part of it all the same.
type blocks struct {
	*officecrypt.Cipher
	// stream is what the block held is encrypted with.
	held   int64
	stream [blockSize]byte
}

func (k *blocks) fresh() key { return &blocks{Cipher: k.Cipher, held: -1} }

func (k *blocks) over(b []byte, off, _ int64, _ int) {
	for len(b) > 0 {
		if block := off / blockSize; block != k.held {
			k.held, k.stream = block, [blockSize]byte{}
			// A key it makes is never of a length that RC4 refuses.
			_ = k.Open(binary.LittleEndian.AppendUint32(nil, uint32(block)), k.stream[:])
		}
		in := int(off % blockSize)
		n := min(len(b), blockSize-in)
		for i := range n {
			b[i] ^= k.stream[in+i]
		}
		b, off = b[n:], off+int64(n)
	}
}

// mask is the key of a workbook obfuscated by the oldest way, which is no more than an XOR with the password.
type mask [16]byte

func (m mask) fresh() key { return m }

func (m mask) over(b []byte, off, body int64, length int) {
	for i := range b {
		b[i] = bits.RotateLeft8(b[i], 3) ^ m[(off+int64(i)+int64(length))%int64(len(m))]
	}
}

// longestMask is how many characters of a password count in it.
const longestMask = 15

// newMask makes the key of a password, by the two numbers that the workbook keeps of its own.
func newMask(password string, own, check uint16) (m mask, ok bool) {
	var secret []byte
	for _, c := range utf16.Encode([]rune(password)) {
		if c&0xFF != 0 {
			secret = append(secret, byte(c))
		} else {
			secret = append(secret, byte(c>>8))
		}
	}
	secret = secret[:min(len(secret), longestMask)]
	copy(m[:], secret)
	copy(m[len(secret):], []byte{0xBB, 0xFF, 0xFF, 0xBA, 0xFF, 0xFF, 0xB9, 0x80, 0x00, 0xBE, 0x0F, 0x00, 0xBF, 0x0F, 0x00})
	for i := range m {
		m[i] = bits.RotateLeft8(m[i]^byte(own>>(8*(i&1))), 2)
	}
	return m, own == maskKey(secret) && check == maskCheck(secret)
}

func maskKey(secret []byte) uint16 {
	turn := func(v uint16) uint16 {
		if v = bits.RotateLeft16(v, 1); v&1 != 0 {
			v ^= 0x1020
		}
		return v
	}
	key, base, end := uint16(0), uint16(0x8000), uint16(0xFFFF)
	for i := len(secret) - 1; i >= 0; i-- {
		for bit := range 8 {
			base = turn(base)
			if secret[i]&0x7F>>bit&1 != 0 {
				key ^= base
			}
			end = turn(end)
		}
	}
	return key ^ end
}

func maskCheck(secret []byte) uint16 {
	sum := uint16(len(secret))
	if sum > 0 {
		sum ^= 0xCE4B
	}
	for i, c := range secret {
		// It turns in 15 bits.
		v, by := uint16(c), (i+1)%15
		sum ^= (v<<by | v>>(15-by)) & 0x7FFF
	}
	return sum
}
