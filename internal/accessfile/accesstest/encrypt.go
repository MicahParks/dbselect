package accesstest

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"

	"github.com/MicahParks/dbselect/internal/accessfile"
)

// Encryption is how a file is encrypted.
type Encryption int

const (
	// Plain is not encrypted: a file of Access 2003 or older still keeps its password, where it has one.
	Plain Encryption = iota
	// Encoded is Access 2003's, whose key is in the file.
	Encoded
	// RC4 and AES are Access 2007's, and Agile that of Access 2010 on.
	RC4
	AES
	Agile
)

// spin is how many turns Agile's password hash takes: few, for a test to be quick.
const spin = 1000

func sum(h func() hash.Hash, parts ...[]byte) []byte {
	d := h()
	for _, p := range parts {
		d.Write(p)
	}
	return d.Sum(nil)
}

func fill(b []byte, n int, pad byte) []byte {
	out := bytes.Repeat([]byte{pad}, n)
	copy(out, b)
	return out
}

// some are bytes that would be random.
func some(seed byte, n int) []byte {
	return bytes.Repeat(sum(sha1.New, []byte{seed}), n/20+1)[:n]
}

func (w *writer) encrypt(page []byte, db *DB) error {
	old := db.Version <= accessfile.Access2000
	if old && db.Encryption > Encoded || !old && db.Encryption == Encoded {
		return errors.New("a version of Access and an encryption that do not go together")
	}
	secret := w.text(db.Password)
	if old {
		region := page[66:86]
		if !w.jet3 {
			region = page[66:106]
		}
		if len(secret) > len(region) {
			return errors.New("the password is too long")
		}
		copy(region, secret)
		if !w.jet3 && db.Password != "" {
			for i := range region {
				region[i] ^= []byte{0x40, 0x9c, 0, 0}[i%4]
			}
		} else if !w.jet3 {
			copy(region, bytes.Repeat([]byte{0x40, 0x9c, 0, 0}, 10))
		}
		if w.err != nil {
			return w.err
		}
	}
	if db.Encryption == Plain {
		return nil
	}
	key := []byte{0x12, 0x34, 0x56, 0x78}
	copy(page[62:], key)
	numbered := func(number int) []byte {
		return binary.LittleEndian.AppendUint32(nil, binary.LittleEndian.Uint32(key)^uint32(number))
	}
	stream := func(key, b []byte) {
		c, err := rc4.NewCipher(key)
		if err != nil {
			panic(err)
		}
		c.XORKeyStream(b, b)
	}
	var says []byte
	switch db.Encryption {
	case Encoded:
		w.seal = func(page []byte, number int) { stream(numbered(number), page) }
		return nil
	case Agile:
		says = w.agile(secret, numbered)
	default:
		says = w.header(db.Encryption, secret, numbered, stream)
	}
	if 0x29b+len(says) > len(page) {
		return errors.New("what says how it is encrypted does not fit")
	}
	binary.LittleEndian.PutUint16(page[0x299:], uint16(len(says)))
	copy(page[0x29b:], says)
	return nil
}

func ecb(key, b []byte) {
	c, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	for ; len(b) > 0; b = b[16:] {
		c.Encrypt(b, b)
	}
}

func (w *writer) header(how Encryption, secret []byte, numbered func(int) []byte, stream func(key, b []byte)) []byte {
	u32 := func(out []byte, n uint32) []byte { return binary.LittleEndian.AppendUint32(out, n) }
	salt, verifier := some(1, 16), some(2, 16)
	base := sum(sha1.New, salt, secret)
	flags, algorithm, provider := uint32(4), uint32(0x6801), "Microsoft Enhanced Cryptographic Provider v1.0"
	keyed := func(block []byte) []byte { return sum(sha1.New, base, block)[:16] }
	cover := stream
	check := sum(sha1.New, verifier)
	if how == AES {
		flags, algorithm, provider = 0x24, 0x660e, "Microsoft Enhanced RSA and AES Cryptographic Provider"
		for i := range 50000 {
			base = sum(sha1.New, u32(nil, uint32(i)), base)
		}
		keyed = func(block []byte) []byte {
			x := bytes.Repeat([]byte{0x36}, 64)
			for i, c := range sum(sha1.New, base, block) {
				x[i] ^= c
			}
			return sum(sha1.New, x)[:16]
		}
		cover = ecb
		check = fill(check, 32, 0)
	}
	covered := bytes.Clone(verifier)
	first := keyed(make([]byte, 4))
	both := append(covered, check...)
	if how == AES {
		cover(first, both)
	} else {
		stream(first, both)
	}
	w.seal = func(page []byte, number int) { cover(keyed(numbered(number)), page) }
	head := u32(u32(u32(u32(u32(nil, flags), 0), algorithm), 0x8004), 128)
	head = append(u32(u32(u32(head, 0x18), 0), 0), w.text(provider+"\x00")...)
	minor := []byte{4, 0, 2, 0}
	out := u32(u32(minor, flags), uint32(len(head)))
	out = u32(append(out, head...), 16)
	out = u32(append(append(out, salt...), both[:16]...), 20)
	return append(out, both[16:]...)
}

func cbc(key, iv, b []byte) []byte {
	c, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	out := bytes.Clone(b)
	cipher.NewCBCEncrypter(c, iv).CryptBlocks(out, out)
	return out
}

func (w *writer) agile(secret []byte, numbered func(int) []byte) []byte {
	salt, dataSalt, verifier, value := some(3, 16), some(4, 16), some(5, 16), some(6, 32)
	base := sum(sha512.New, salt, secret)
	for i := range spin {
		base = sum(sha512.New, binary.LittleEndian.AppendUint32(nil, uint32(i)), base)
	}
	cover := func(block string, b []byte) string {
		return base64.StdEncoding.EncodeToString(cbc(sum(sha512.New, base, []byte(block))[:32], salt, b))
	}
	w.seal = func(page []byte, number int) {
		copy(page, cbc(value, sum(sha512.New, dataSalt, numbered(number))[:16], page))
	}
	text := base64.StdEncoding.EncodeToString
	const shape = `saltSize="16" blockSize="16" keyBits="256" hashSize="64" cipherAlgorithm="AES" cipherChaining="ChainingModeCBC" hashAlgorithm="SHA512"`
	return append([]byte{4, 0, 4, 0, 0x40, 0, 0, 0}, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<encryption xmlns="http://schemas.microsoft.com/office/2006/encryption" xmlns:p="http://schemas.microsoft.com/office/2006/keyEncryptor/password">`+
		`<keyData %s saltValue="%s"/><keyEncryptors><keyEncryptor uri="http://schemas.microsoft.com/office/2006/keyEncryptor/password">`+
		`<p:encryptedKey spinCount="%d" %s saltValue="%s" encryptedVerifierHashInput="%s" encryptedVerifierHashValue="%s" encryptedKeyValue="%s"/>`+
		`</keyEncryptor></keyEncryptors></encryption>`, shape, text(dataSalt), spin, shape, text(salt),
		cover("\xfe\xa7\xd2\x76\x3b\x4b\x9e\x79", verifier), cover("\xd7\xaa\x0f\x6d\x30\x61\x34\x4e", sum(sha512.New, verifier)), cover("\x14\x6e\x0b\xe7\xab\xac\xd0\xd6", value))...)
}
