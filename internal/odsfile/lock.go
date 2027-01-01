package odsfile

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"hash"
	"io"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/blowfish" //nolint:staticcheck // The format's own cipher until ODF 1.2.

	"github.com/MicahParks/dbselect/internal/bookfile"
)

var errCipher = errors.New("it is protected by a password in a way that is not read. Save a copy without one in LibreOffice, and open that")

const (
	manifestPart = "META-INF/manifest.xml"
	// wholePart is a workbook encrypted whole, which is another zip file.
	wholePart = "encrypted-package"

	// Each is far more than a program asks for, and what a hostile file could ask for.
	mostTurns  = 10_000_000
	mostPasses = 64
	mostMemory = 1 << 20
	mostLanes  = 64
	// mostWork is passes over so many KiB.
	mostWork = 4 << 20
)

// sealed is how a part is encrypted.
type sealed struct {
	size                               int64
	algorithm, derivation, check, hash string
	iv, salt, sum                      []byte
	turns, key                         int
	passes, memory, lanes              int
}

// document is a workbook's zip file, and how each of its parts is encrypted.
type document struct {
	file   io.ReaderAt
	parts  *bookfile.Parts
	sealed map[string]*sealed
	// password is the one that opened it.
	password string
}

// unlock reads what the workbook says of its password, and holds the one given to it.
func (d *document) unlock(password string) error {
	f := d.parts.Find(manifestPart)
	if f == nil {
		return nil
	}
	if err := d.manifest(f); err != nil {
		return err
	}
	whole, part := d.sealed[wholePart], d.sealed[contentPart]
	if whole == nil && part == nil {
		return nil
	}
	if password == "" {
		return bookfile.ErrLocked
	}
	d.password = password
	if whole == nil {
		_, err := d.open(contentPart, part)
		return err
	}
	opened, err := d.open(wholePart, whole)
	if err != nil {
		return err
	}
	inner, err := unpacked(opened, whole.size)
	if err != nil {
		return err
	}
	parts, err := bookfile.OpenParts(inner, inner.Size)
	if err != nil {
		return err
	}
	*d = document{file: inner, parts: parts}
	return nil
}

// unpacked is a workbook that was encrypted whole. Its tag is not what tells a wrong password, as that takes all of it:
// what the right one decrypts unpacks to a zip file, each of whose parts has a sum of its own.
func unpacked(s *secret, size int64) (*bookfile.Content, error) {
	if size > mostContent {
		return nil, errContent
	}
	out, err := bookfile.Packed{Method: zip.Deflate, Size: size}.Content(s, s.size, size, 1)
	if err != nil {
		return nil, err
	}
	head := make([]byte, 4)
	if _, err := out.ReadAt(head, 0); err != nil || !bytes.Equal(head, []byte("PK\x03\x04")) {
		return nil, bookfile.ErrPassword
	}
	return out, out.Prepare(context.Background(), func(int64, []byte) error { return nil })
}

func (d *document) manifest(f *zip.File) error {
	d.sealed = map[string]*sealed{}
	var name string
	var at *sealed
	size := int64(0)
	return d.parts.Tokens(f, func(t xml.Token) error {
		e, ok := t.(xml.StartElement)
		if !ok {
			return nil
		}
		of := func(name string) string { return bookfile.Attr(e, name) }
		raw := func(name string) []byte { b, _ := base64.StdEncoding.DecodeString(of(name)); return b }
		number := func(name string) int { n, _ := strconv.Atoi(of(name)); return n }
		switch e.Name.Local {
		case "file-entry":
			name, at = of("full-path"), nil
			size, _ = strconv.ParseInt(of("size"), 10, 64)
		case "encryption-data":
			if len(d.sealed) >= bookfile.Listed {
				return bookfile.ErrCorrupt
			}
			at = &sealed{size: size, check: of("checksum-type"), sum: raw("checksum"), hash: "SHA1", key: 16}
			d.sealed[name] = at
		case "algorithm":
			if at != nil {
				at.algorithm, at.iv = of("algorithm-name"), raw("initialisation-vector")
			}
		case "start-key-generation":
			if at != nil {
				at.hash = of("start-key-generation-name")
			}
		case "key-derivation":
			if at != nil {
				at.derivation, at.salt, at.turns = of("key-derivation-name"), raw("salt"), number("iteration-count")
				if n := number("key-size"); n > 0 {
					at.key = n
				}
				at.passes, at.memory, at.lanes = number("argon2-iterations"), number("argon2-memory"), number("argon2-lanes")
			}
		}
		return nil
	})
}

// last is the end of a name that is a URL or a word: "aes256-cbc" of "http://www.w3.org/2001/04/xmlenc#aes256-cbc".
func last(name string) string {
	return strings.ToLower(name[strings.LastIndexAny(name, "#:")+1:])
}

func (s *sealed) derive(password string) ([]byte, error) {
	var first []byte
	switch last(s.hash) {
	case "sha1":
		sum := sha1.Sum([]byte(password))
		first = sum[:]
	case "sha256":
		sum := sha256.Sum256([]byte(password))
		first = sum[:]
	default:
		return nil, errCipher
	}
	switch last(s.derivation) {
	case "pbkdf2":
		if s.turns < 1 || s.turns > mostTurns || s.key > 64 {
			return nil, errCipher
		}
		return pbkdf2.Key(sha1.New, string(first), s.salt, s.turns, s.key)
	case "argon2id":
		if s.passes < 1 || s.passes > mostPasses || s.memory < 1 || s.memory > mostMemory || s.passes*s.memory > mostWork || s.lanes < 1 || s.lanes > mostLanes || s.key > 64 {
			return nil, errCipher
		}
		return argon2.IDKey(first, s.salt, uint32(s.passes), uint32(s.memory), uint8(s.lanes), uint32(s.key)), nil
	}
	return nil, errCipher
}

// checked says how the bytes of a part tell a wrong password: by a hash of the first of them.
func (s *sealed) checked() (of func() hash.Hash, first int64) {
	switch last(s.check) {
	case "sha1/1k", "sha1-1k":
		return sha1.New, 1024
	case "sha1":
		return sha1.New, s.size
	case "sha256-1k":
		return sha256.New, 1024
	}
	return nil, 0
}

// secret is a part decrypted as it is read.
type secret struct {
	src    io.ReaderAt
	size   int64
	block  cipher.Block
	iv     []byte
	chains chaining
}

type chaining uint8

const (
	// feedback is CFB, chained CBC, and counted the counter that is under GCM.
	feedback chaining = iota
	chained
	counted
)

// open decrypts a part by the password, or is bookfile.ErrPassword.
func (d *document) open(name string, s *sealed) (*secret, error) {
	f := d.parts.Find(name)
	if f == nil {
		return nil, bookfile.ErrCorrupt
	}
	at, err := f.DataOffset()
	if err != nil {
		return nil, err
	}
	if f.Method != zip.Store {
		return nil, errCipher
	}
	key, err := s.derive(d.password)
	if err != nil {
		return nil, err
	}
	out := &secret{src: io.NewSectionReader(d.file, at, int64(f.CompressedSize64)), size: int64(f.CompressedSize64), iv: s.iv}
	switch last(s.algorithm) {
	case "blowfish", "blowfish cfb":
		out.block, err = blowfish.NewCipher(key)
	case "aes128-cbc", "aes192-cbc", "aes256-cbc":
		out.chains = chained
		out.size -= out.size % aes.BlockSize
		out.block, err = aes.NewCipher(key)
	case "aes256-gcm":
		out.chains = counted
		return out, out.counter(key)
	default:
		return nil, errCipher
	}
	if err != nil || len(out.iv) != out.block.BlockSize() {
		return nil, errCipher
	}
	of, first := s.checked()
	if of == nil {
		return nil, errCipher
	}
	sum := of()
	if out.chains == chained && first >= out.size {
		// What fills the last block up is none of the part.
		fill := make([]byte, 1)
		if _, err := out.ReadAt(fill, out.size-1); err != nil {
			return nil, err
		}
		if fill[0] == 0 || fill[0] > aes.BlockSize {
			return nil, bookfile.ErrPassword
		}
		out.size -= int64(fill[0])
	}
	if _, err := io.Copy(sum, io.NewSectionReader(out, 0, min(first, out.size))); err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare(sum.Sum(nil), s.sum) != 1 {
		return nil, bookfile.ErrPassword
	}
	return out, nil
}

const (
	nonceSize = 12
	tagSize   = 16
)

// counter readies what AES-GCM encrypted: a nonce, the bytes, and a tag of them all.
func (s *secret) counter(key []byte) error {
	var err error
	if s.block, err = aes.NewCipher(key); err != nil {
		return errCipher
	}
	if s.size -= nonceSize + tagSize; s.size < 4 {
		return bookfile.ErrCorrupt
	}
	s.iv = make([]byte, nonceSize)
	if _, err := s.src.ReadAt(s.iv, 0); err != nil {
		return err
	}
	s.src = io.NewSectionReader(s.src, nonceSize, s.size)
	return nil
}

func (s *secret) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("a place below zero")
	}
	n := int(min(int64(len(p)), max(s.size-off, 0)))
	var ended error
	if n < len(p) {
		ended = io.EOF
	}
	if n == 0 {
		return 0, ended
	}
	// Whole blocks are decrypted, by the one ahead of the first.
	size := int64(s.block.BlockSize())
	from := off / size * size
	sealed := make([]byte, (off+int64(n)-from+size-1)/size*size)
	got, err := s.src.ReadAt(sealed, from)
	if int64(got) < off+int64(n)-from {
		if err == nil || err == io.EOF {
			err = bookfile.ErrCorrupt
		}
		return 0, err
	}
	before := bytes.Clone(s.iv)
	if s.chains == counted {
		before = binary.BigEndian.AppendUint32(before, uint32(from/size)+2)
		cipher.NewCTR(s.block, before).XORKeyStream(sealed, sealed)
		return copy(p[:n], sealed[off-from:]), ended
	}
	if from > 0 {
		if _, err := s.src.ReadAt(before, from-size); err != nil {
			return 0, err
		}
	}
	if s.chains == chained {
		cipher.NewCBCDecrypter(s.block, before).CryptBlocks(sealed, sealed)
		return copy(p[:n], sealed[off-from:]), ended
	}
	pad, next := make([]byte, size), make([]byte, size)
	for b := sealed; len(b) > 0; b = b[size:] {
		s.block.Encrypt(pad, before)
		copy(next, b)
		subtle.XORBytes(b[:size], b[:size], pad)
		before, next = next, before
	}
	return copy(p[:n], sealed[off-from:]), ended
}

// content is a part as it unpacks, decrypted where it has to be.
func (d *document) content(name string) (*bookfile.Content, error) {
	f := d.parts.Find(name)
	if f == nil {
		return nil, bookfile.ErrNotBook
	}
	s := d.sealed[name]
	if s == nil {
		if f.UncompressedSize64 > mostContent {
			return nil, errContent
		}
		return bookfile.ContentOf(f, d.file, int64(f.UncompressedSize64), 1)
	}
	if s.size > mostContent {
		return nil, errContent
	}
	plain, err := d.open(name, s)
	if err != nil {
		return nil, err
	}
	return bookfile.Packed{Method: zip.Deflate, Size: s.size}.Content(plain, plain.size, s.size, 1)
}
