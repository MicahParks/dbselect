// Package officecrypt reads how the files of Office up to 2007 state their encryption by a password: [MS-OFFCRYPTO],
// 2.3.5 and 2.3.6. A file is encrypted in blocks, each with a key of its own.
package officecrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"strings"

	"github.com/MicahParks/dbselect/internal/codepage"
)

// ErrShort is what states an encryption and ends too soon.
var ErrShort = errors.New("what says how it is encrypted ends early")

// Cipher is what a password opens.
type Cipher struct {
	// Scheme is the cipher's name, for a person to read.
	Scheme string
	rc4    func(block []byte) []byte
	aes    func(block []byte) (cipher.Block, error)
}

// Open decrypts a block in place, by its number in four bytes.
func (c *Cipher) Open(block, b []byte) error {
	if c.aes != nil {
		with, err := c.aes(block)
		if err == nil {
			Blocks(with, b)
		}
		return err
	}
	with, err := rc4.NewCipher(c.rc4(block))
	if err == nil {
		with.XORKeyStream(b, b)
	}
	return err
}

// Digest is the hash of parts, one after another.
func Digest(h func() hash.Hash, parts ...[]byte) []byte {
	d := h()
	for _, p := range parts {
		d.Write(p)
	}
	return d.Sum(nil)
}

// Spun is a hash repeated, the number of the turn before it each time.
func Spun(h func() hash.Hash, base []byte, turns int) []byte {
	d := h()
	var n [4]byte
	for i := range turns {
		d.Reset()
		binary.LittleEndian.PutUint32(n[:], uint32(i))
		d.Write(n[:])
		d.Write(base)
		base = d.Sum(base[:0])
	}
	return base
}

// Sized is bytes cut to a length, or filled up to it.
func Sized(b []byte, n int, pad byte) []byte {
	out := bytes.Repeat([]byte{pad}, n)
	copy(out, b)
	return out
}

// parts takes one after another from bytes that may end too soon: short then says so.
type parts struct {
	b     []byte
	short bool
}

func (p *parts) bytes(n int) []byte {
	if n < 0 || n > len(p.b) {
		p.short, p.b = true, nil
		return nil
	}
	out := p.b[:n]
	p.b = p.b[n:]
	return out
}

func (p *parts) u32() uint32 {
	if b := p.bytes(4); b != nil {
		return binary.LittleEndian.Uint32(b)
	}
	return 0
}

// BinaryRC4 reads the encryption of Office 97, by what follows its version. ok is the right password.
func BinaryRC4(b, secret []byte) (_ *Cipher, ok bool, _ error) {
	p := parts{b: b}
	salt, verifier, check := p.bytes(16), p.bytes(16), p.bytes(16)
	if p.short {
		return nil, false, ErrShort
	}
	part := append(Digest(md5.New, secret)[:5], salt...)
	base := Digest(md5.New, bytes.Repeat(part, 16))[:5]
	out := &Cipher{Scheme: "RC4, 40 bits", rc4: func(block []byte) []byte { return Digest(md5.New, base, block) }}
	both := append(bytes.Clone(verifier), check...)
	if err := out.Open(make([]byte, 4), both); err != nil {
		return nil, false, err
	}
	return out, bytes.Equal(both[16:], Digest(md5.New, both[:16])), nil
}

const (
	flagCryptoAPI = 0x04
	flagExternal  = 0x10
	flagAES       = 0x20

	algorithmRC4 = 0x6801
	algorithmAES = 0x660e
)

// CryptoAPI reads the encryption of Office 2002 to 2007, which a header and a verifier state, by what follows its
// version. ok is the right password.
func CryptoAPI(b, secret []byte) (_ *Cipher, ok bool, _ error) {
	p := parts{b: b}
	outer := p.u32()
	if outer&flagCryptoAPI == 0 {
		return nil, false, errors.New("it is encrypted in a way that is not read")
	}
	h := parts{b: p.bytes(int(p.u32()))}
	flags := h.u32()
	h.bytes(4)
	algorithm, hashing, bits := h.u32(), h.u32(), int(h.u32())
	h.bytes(12)
	if h.short || p.short {
		return nil, false, ErrShort
	}
	provider, _, _ := strings.Cut(codepage.Wide(h.b), "\x00")
	if algorithm == 0 && flags&flagExternal == 0 && flags&flagCryptoAPI != 0 {
		if algorithm = algorithmRC4; flags&flagAES != 0 {
			algorithm = algorithmAES
		}
	}
	if hashing != 0x8004 && (hashing != 0 || flags&flagExternal != 0) {
		return nil, false, fmt.Errorf("it is encrypted with a hash that is not read (%#x)", hashing)
	}
	least, most := 0, 0
	switch algorithm {
	case algorithmRC4:
		least, most = 0x28, 0x200
		if bits == 0 {
			bits = 0x80
			if name := strings.ToLower(strings.TrimSpace(provider)); name == "" || strings.Contains(name, " base ") {
				bits = 0x28
			}
		}
	case algorithmAES, algorithmAES + 1, algorithmAES + 2:
		least = 128 + 64*int(algorithm-algorithmAES)
		most = least
	default:
		return nil, false, fmt.Errorf("it is encrypted with a cipher that is not read (%#x)", algorithm)
	}
	if bits == 0 {
		bits = least
	}
	if bits < least || bits > most || bits%8 != 0 || bits/8 > 40 {
		return nil, false, fmt.Errorf("it is encrypted with a key of %d bits, which its cipher does not take", bits)
	}
	if p.u32() != 16 {
		return nil, false, ErrShort
	}
	stream := algorithm == algorithmRC4
	salt, verifier := p.bytes(16), p.bytes(16)
	hashSize, long := int(p.u32()), 32
	if stream {
		long = 20
	}
	both := append(bytes.Clone(verifier), p.bytes(long)...)
	if p.short || hashSize < 1 || hashSize > long {
		return nil, false, ErrShort
	}
	base := Digest(sha1.New, salt, secret)
	out := &Cipher{}
	switch {
	case stream && outer&flagAES != 0:
		return nil, false, errors.New("it is encrypted in a way that contradicts itself")
	case stream:
		out.Scheme = fmt.Sprintf("RC4, %d bits", bits)
		out.rc4 = func(block []byte) []byte {
			k := Sized(Digest(sha1.New, base, block), bits/8, 0)
			if bits == 40 {
				k = Sized(k, 16, 0)
			}
			return k
		}
	default:
		turns := 50000
		if outer&flagAES == 0 {
			// A header that names AES under the flags of RC4 is written by programs that skip the turns.
			turns = 0
		}
		base = Spun(sha1.New, base, turns)
		out.Scheme = fmt.Sprintf("AES, %d bits", bits)
		out.aes = func(block []byte) (cipher.Block, error) {
			return aes.NewCipher(wider(Digest(sha1.New, base, block), bits/8))
		}
	}
	if err := out.Open(make([]byte, 4), both); err != nil {
		return nil, false, err
	}
	return out, bytes.Equal(Sized(Digest(sha1.New, both[:16]), hashSize, 0), both[16:][:hashSize]), nil
}

// wider is a key of more bytes than the hash it is made of.
func wider(last []byte, n int) []byte {
	x := func(pad byte) []byte {
		b := bytes.Repeat([]byte{pad}, 64)
		for i, c := range last {
			b[i] ^= c
		}
		return Digest(sha1.New, b)
	}
	return Sized(append(x(0x36), x(0x5c)...), n, 0)
}

// Blocks decrypts each block by itself.
func Blocks(c cipher.Block, b []byte) {
	for n := c.BlockSize(); len(b) >= n; b = b[n:] {
		c.Decrypt(b, b)
	}
}
