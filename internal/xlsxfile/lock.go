package xlsxfile

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/MicahParks/dbselect/internal/bookfile"
	"github.com/MicahParks/dbselect/internal/compoundfile"
)

var errCipher = errors.New("it is protected by a password in a way that is not read. Save a copy without one in Excel, and open that")

const (
	// mostSpins is Excel's own limit on how often a password is hashed, and longestInfo far more than what says how a
	// workbook is encrypted takes.
	mostSpins   = 10_000_000
	longestInfo = 1 << 20
	// segment is how many bytes of a workbook are encrypted together.
	segment = 4096
	// legacySpins is how often the older of the two ways hashes a password.
	legacySpins = 50_000
)

// encryptedPackage is the stream that an encrypted workbook is.
const encryptedPackage = "EncryptedPackage"

// Encrypted says whether a container is a workbook, or another file of Office 2007's or later, that a password opens.
func Encrypted(c *compoundfile.File) bool {
	_, err := c.Stream(encryptedPackage)
	return err == nil
}

// Lock is what a password opens of an encrypted workbook. The workbook is decrypted as it is read, in memory alone.
type Lock struct {
	// Size is the workbook's.
	Size  int64
	at    *compoundfile.Stream
	block cipher.Block
	// salt and hash make the start of each segment of the newer way. The older has neither.
	salt []byte
	hash func() hash.Hash
}

// Unlock finds what a password opens of an encrypted workbook, as Excel 2007 and later save one. It is
// bookfile.ErrPassword where the password is wrong.
func Unlock(c *compoundfile.File, file io.ReaderAt, password string) (*Lock, error) {
	stated, err := c.Stream("EncryptionInfo")
	if err != nil {
		return nil, err
	}
	if stated.Size < 8 || stated.Size > longestInfo {
		return nil, errCipher
	}
	info := make([]byte, stated.Size)
	if _, err := stated.Over(file).ReadAt(info, 0); err != nil {
		return nil, compoundfile.ErrCorrupt
	}
	l := &Lock{}
	if l.at, err = c.Stream(encryptedPackage); err != nil {
		return nil, err
	}
	head := make([]byte, 8)
	if _, err := l.at.Over(file).ReadAt(head, 0); err != nil || l.at.Size < 8 {
		return nil, compoundfile.ErrCorrupt
	}
	l.Size = int64(binary.LittleEndian.Uint64(head))
	if l.Size < 0 || l.Size > l.at.Size-8 {
		return nil, compoundfile.ErrCorrupt
	}
	major, minor := binary.LittleEndian.Uint16(info), binary.LittleEndian.Uint16(info[2:])
	switch {
	case major == 4 && minor == 4:
		err = l.agile(info[8:], password)
	case minor == 2 && major >= 2 && major <= 4:
		err = l.standard(info[8:], password)
	default:
		err = errCipher
	}
	if err != nil {
		return nil, err
	}
	return l, nil
}

// Over is the workbook, by a handle on its encrypted file.
func (l *Lock) Over(file io.ReaderAt) io.ReaderAt {
	return &unlocked{Lock: l, in: l.at.Over(file)}
}

type unlocked struct {
	*Lock
	in io.ReaderAt
}

func (u *unlocked) ReadAt(p []byte, off int64) (n int, err error) {
	if off < 0 {
		return 0, errors.New("a place below zero")
	}
	for n < len(p) {
		if off >= u.Size {
			return n, io.EOF
		}
		// Whole segments at once, as many as are asked for.
		first := off / segment
		last := min((off+int64(len(p)-n)+segment-1)/segment, first+256)
		from := first * segment
		sealed := make([]byte, min((last-first)*segment, (u.Size-from+aes.BlockSize-1)/aes.BlockSize*aes.BlockSize))
		if got, err := u.in.ReadAt(sealed, 8+from); got < len(sealed) {
			if err == nil || err == io.EOF {
				err = compoundfile.ErrCorrupt
			}
			return n, err
		}
		for i := 0; i < len(sealed); i += segment {
			u.open(sealed[i:min(i+segment, len(sealed))], uint32(first)+uint32(i/segment))
		}
		plain := sealed[off-from : min(int64(len(sealed)), u.Size-from)]
		copied := copy(p[n:], plain)
		n, off = n+copied, off+int64(copied)
	}
	return n, nil
}

// open decrypts a segment in its place.
func (l *Lock) open(sealed []byte, number uint32) {
	if l.hash == nil {
		for i := 0; i+aes.BlockSize <= len(sealed); i += aes.BlockSize {
			l.block.Decrypt(sealed[i:i+aes.BlockSize], sealed[i:i+aes.BlockSize])
		}
		return
	}
	start := digest(l.hash, l.salt, binary.LittleEndian.AppendUint32(nil, number))
	cipher.NewCBCDecrypter(l.block, sized(start, aes.BlockSize)).CryptBlocks(sealed, sealed)
}

func digest(of func() hash.Hash, parts ...[]byte) []byte {
	h := of()
	for _, p := range parts {
		_, _ = h.Write(p)
	}
	return h.Sum(nil)
}

// sized is a hash cut to a length, or filled up to it as the format has it.
func sized(sum []byte, length int) []byte {
	out := bytes.Repeat([]byte{0x36}, length)
	copy(out, sum)
	return out
}

// spun hashes a password as often as a workbook asks, which is what makes guessing one slow.
func spun(of func() hash.Hash, salt []byte, password string, times int) []byte {
	var wide []byte
	for _, c := range utf16.Encode([]rune(password)) {
		wide = binary.LittleEndian.AppendUint16(wide, c)
	}
	sum, h, count := digest(of, salt, wide), of(), make([]byte, 4)
	for i := range times {
		binary.LittleEndian.PutUint32(count, uint32(i))
		h.Reset()
		_, _ = h.Write(count)
		_, _ = h.Write(sum)
		sum = h.Sum(sum[:0])
	}
	return sum
}

// standard is the way of Excel 2007: AES with no chaining, and SHA-1.
func (l *Lock) standard(info []byte, password string) error {
	if len(info) < 4 {
		return errCipher
	}
	length := int(binary.LittleEndian.Uint32(info))
	if length < 32 || length > len(info)-4 {
		return errCipher
	}
	header, verifier := info[4:4+length], info[4+length:]
	bits := int(binary.LittleEndian.Uint32(header[16:]))
	const sha1ID, aes128, aes256 = 0x8004, 0x660E, 0x6610
	kind, hashed := binary.LittleEndian.Uint32(header[8:]), binary.LittleEndian.Uint32(header[12:])
	if kind < aes128 || kind > aes256 || hashed != sha1ID && hashed != 0 || bits != 128 && bits != 192 && bits != 256 {
		return errCipher
	}
	if len(verifier) < 4+16+16+4+32 || binary.LittleEndian.Uint32(verifier) != 16 {
		return errCipher
	}
	sum := digest(sha1.New, spun(sha1.New, verifier[4:20], password, legacySpins), make([]byte, 4))
	var key []byte
	for _, fill := range []byte{0x36, 0x5C} {
		block := bytes.Repeat([]byte{fill}, 64)
		for i, b := range sum {
			block[i] ^= b
		}
		key = append(key, digest(sha1.New, block)...)
	}
	var err error
	if l.block, err = aes.NewCipher(key[:bits/8]); err != nil {
		return err
	}
	check, want := bytes.Clone(verifier[20:36]), bytes.Clone(verifier[40:72])
	l.open(check, 0)
	l.open(want, 0)
	if subtle.ConstantTimeCompare(digest(sha1.New, check), want[:sha1.Size]) != 1 {
		return bookfile.ErrPassword
	}
	return nil
}

var hashes = map[string]func() hash.Hash{"SHA1": sha1.New, "SHA-1": sha1.New, "SHA256": sha256.New, "SHA384": sha512.New384, "SHA512": sha512.New}

// sealed is how one thing of a workbook is encrypted, by the attributes that say so.
type sealed struct {
	hash func() hash.Hash
	salt []byte
	bits int
}

func sealedBy(e xml.StartElement) (sealed, error) {
	s := sealed{hash: hashes[strings.ToUpper(bookfile.Attr(e, "hashAlgorithm"))]}
	var err error
	if s.salt, err = base64.StdEncoding.DecodeString(bookfile.Attr(e, "saltValue")); err != nil {
		return s, errCipher
	}
	s.bits, _ = strconv.Atoi(bookfile.Attr(e, "keyBits"))
	if s.hash == nil || bookfile.Attr(e, "cipherAlgorithm") != "AES" || bookfile.Attr(e, "cipherChaining") != "ChainingModeCBC" || bookfile.Attr(e, "blockSize") != "16" || len(s.salt) == 0 ||
		s.bits != 128 && s.bits != 192 && s.bits != 256 {
		return s, errCipher
	}
	return s, nil
}

// agile is the way of Excel 2010 and later: AES in chains, whose key is itself encrypted by the password.
func (l *Lock) agile(info []byte, password string) error {
	var data, own sealed
	var spins int
	var input, value, key []byte
	d := xml.NewDecoder(bytes.NewReader(info))
	for {
		t, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errCipher
		}
		e, ok := t.(xml.StartElement)
		switch {
		case !ok:
		case e.Name.Local == "keyData":
			if data, err = sealedBy(e); err != nil {
				return err
			}
		case e.Name.Local == "encryptedKey" && bookfile.Attr(e, "spinCount") != "":
			if own, err = sealedBy(e); err != nil {
				return err
			}
			if spins, err = strconv.Atoi(bookfile.Attr(e, "spinCount")); err != nil || spins < 0 || spins > mostSpins {
				return errCipher
			}
			for name, into := range map[string]*[]byte{"encryptedVerifierHashInput": &input, "encryptedVerifierHashValue": &value, "encryptedKeyValue": &key} {
				if *into, err = base64.StdEncoding.DecodeString(bookfile.Attr(e, name)); err != nil || len(*into) == 0 || len(*into)%aes.BlockSize != 0 {
					return errCipher
				}
			}
		}
	}
	if data.hash == nil || own.hash == nil {
		return errCipher
	}
	sum := spun(own.hash, own.salt, password, spins)
	reveal := func(sealed []byte, purpose ...byte) error {
		block, err := aes.NewCipher(sized(digest(own.hash, sum, purpose), own.bits/8))
		if err != nil {
			return err
		}
		cipher.NewCBCDecrypter(block, sized(own.salt, aes.BlockSize)).CryptBlocks(sealed, sealed)
		return nil
	}
	if err := errors.Join(
		reveal(input, 0xfe, 0xa7, 0xd2, 0x76, 0x3b, 0x4b, 0x9e, 0x79),
		reveal(value, 0xd7, 0xaa, 0x0f, 0x6d, 0x30, 0x61, 0x34, 0x4e),
		reveal(key, 0x14, 0x6e, 0x0b, 0xe7, 0xab, 0xac, 0xd0, 0xd6),
	); err != nil {
		return err
	}
	want := digest(own.hash, input[:min(len(input), len(own.salt))])
	if len(value) < len(want) || subtle.ConstantTimeCompare(want, value[:len(want)]) != 1 {
		return bookfile.ErrPassword
	}
	if len(key) < data.bits/8 {
		return errCipher
	}
	block, err := aes.NewCipher(key[:data.bits/8])
	if err != nil {
		return fmt.Errorf("it can't be decrypted: %w", err)
	}
	l.block, l.salt, l.hash = block, data.salt, data.hash
	return nil
}
