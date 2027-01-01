package bakfile

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"
)

// wrappedKey is a symmetric key that a certificate's private key opens.
type wrappedKey struct {
	// thumbprint is the certificate's, the SHA-1 of the whole of it.
	thumbprint [20]byte
	key        []byte
}

func readWrapped(b []byte, at int) (*wrappedKey, error) {
	if len(b) < at+28 || u32(b, at) != 20 {
		return nil, unread("its key is not under a certificate, and only one that is can be opened here")
	}
	size := int(u32(b, at+24))
	if size < 128 || size > 1024 || len(b) < at+28+size {
		return nil, unread("its key is under a certificate whose kind dbSelect does not know")
	}
	w := &wrappedKey{key: bytes.Clone(b[at+28 : at+28+size])}
	copy(w.thumbprint[:], b[at+4:])
	return w, nil
}

// KeyError is a backup that needs a certificate it was not given.
type KeyError struct {
	// Thumbprint is the certificate's, in hexadecimal as SQL Server shows it.
	Thumbprint string
	// Database is a key of the database's own encryption, and not of the backup's.
	Database bool
	Why      string
}

func (e *KeyError) Error() string {
	what := "the backup is encrypted"
	if e.Database {
		what = "the database in the backup is encrypted"
	}
	return fmt.Sprintf("%s by the certificate whose thumbprint is %s: %s", what, e.Thumbprint, e.Why)
}

// Certificate is a certificate with its private key, as SQL Server's BACKUP CERTIFICATE writes the two.
type Certificate struct {
	thumbprint [20]byte
	key        *rsa.PrivateKey
}

// Thumbprint is as SQL Server shows it.
func (c *Certificate) Thumbprint() string { return fmt.Sprintf("0x%X", c.thumbprint) }

// ReadCertificate reads a certificate's file (.cer) and its private key's (.pvk) with the key's password.
func ReadCertificate(certificate, privateKey []byte, password string) (c *Certificate, err error) {
	defer guard(&err, func() string { return "the certificate" })
	if block, _ := pem.Decode(certificate); block != nil {
		certificate = block.Bytes
	}
	parsed, err := x509.ParseCertificate(certificate)
	if err != nil {
		return nil, errors.New("the certificate's file does not read as a certificate (.cer)")
	}
	public, ok := parsed.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("the certificate's key is not an RSA key, which SQL Server's are")
	}
	var key *rsa.PrivateKey
	for _, given := range passwordsOf(password) {
		if key, err = readPrivateKey(privateKey, given); !errors.Is(err, errPassword) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	if key.N.Cmp(public.N) != 0 {
		return nil, errors.New("the private key is not this certificate's")
	}
	return &Certificate{thumbprint: sha1.Sum(certificate), key: key}, nil
}

var errPassword = errors.New("the password does not open the private key")

// passwordsOf are the bytes a password may have been to the server, which takes it in the code page of its own collation,
// with a question mark for each letter that is not in it.
func passwordsOf(password string) [][]byte {
	out := [][]byte{[]byte(password)}
	if !strings.ContainsFunc(password, func(r rune) bool { return r >= utf8.RuneSelf }) {
		return out
	}
	pages := codePages()
	for _, number := range slices.Sorted(maps.Keys(pages)) {
		var given []byte
		for _, r := range password {
			given = pages[number].appendRune(given, r)
		}
		if !slices.ContainsFunc(out, func(b []byte) bool { return bytes.Equal(b, given) }) {
			out = append(out, given)
		}
	}
	return out
}

// readPrivateKey reads Microsoft's PVK file.
func readPrivateKey(b, password []byte) (*rsa.PrivateKey, error) {
	if len(b) < 24 || u32(b, 0) != 0xB0B5F11E {
		return nil, errors.New("the private key's file does not read as one that BACKUP CERTIFICATE writes (.pvk)")
	}
	salt, size := int(u32(b, 16)), int(u32(b, 20))
	if salt > 1024 || size < 20 || size > 1<<16 || len(b) < 24+salt+size {
		return nil, errors.New("the private key's file is cut short")
	}
	blob := bytes.Clone(b[24+salt:][:size])
	if u32(b, 12) != 0 {
		sum := sha1.New()
		sum.Write(b[24:][:salt])
		sum.Write(password)
		stream, err := rc4.NewCipher(sum.Sum(nil)[:16])
		if err != nil {
			return nil, err
		}
		stream.XORKeyStream(blob[8:], blob[8:])
	}
	if !bytes.Equal(blob[8:12], []byte("RSA2")) {
		return nil, errPassword
	}
	bits := int(u32(blob, 12))
	if bits < 512 || bits > 16384 || bits%16 != 0 || len(blob) < 20+bits/8*2+bits/16*5 {
		return nil, errors.New("the private key's file is cut short")
	}
	at := 20
	number := func(n int) *big.Int {
		part := bytes.Clone(blob[at : at+n])
		slices.Reverse(part)
		at += n
		return new(big.Int).SetBytes(part)
	}
	key := &rsa.PrivateKey{PublicKey: rsa.PublicKey{E: int(u32(blob, 16)), N: number(bits / 8)}}
	key.Primes = []*big.Int{number(bits / 16), number(bits / 16)}
	at += bits / 16 * 3
	key.D = number(bits / 8)
	if err := key.Validate(); err != nil {
		return nil, errPassword
	}
	key.Precompute()
	return key, nil
}

// blockKey is a symmetric key that opens blocks.
type blockKey struct{ block cipher.Block }

// blockKeys are the backup's own and the database's.
type blockKeys struct{ backup, dek *blockKey }

func (k *blockKey) open(b, iv []byte) error {
	size := k.block.BlockSize()
	if len(b)%size != 0 {
		return damaged("an encrypted block is not whole")
	}
	cipher.NewCBCDecrypter(k.block, iv[:size]).CryptBlocks(b, b)
	return nil
}

// unwrap finds the certificate a key is under, and opens it.
func (w *wrappedKey) unwrap(certificates []*Certificate, database bool) (*blockKey, error) {
	refused := func(why string) error {
		return &KeyError{Thumbprint: fmt.Sprintf("0x%X", w.thumbprint), Database: database, Why: why}
	}
	i := slices.IndexFunc(certificates, func(c *Certificate) bool {
		return subtle.ConstantTimeCompare(c.thumbprint[:], w.thumbprint[:]) == 1
	})
	if i < 0 {
		if len(certificates) > 0 {
			return nil, refused("the certificate given is another one, " + certificates[0].Thumbprint())
		}
		return nil, refused("its certificate and private key open it")
	}
	key := certificates[i].key
	wrapped := bytes.Clone(w.key)
	slices.Reverse(wrapped)
	blob, err := rsa.DecryptOAEP(sha256.New(), nil, key, wrapped, nil)
	if err != nil {
		blob, err = rsa.DecryptPKCS1v15(nil, key, wrapped) //nolint:staticcheck // SQL Server 2017 and older wrap it so
		if err != nil {
			return nil, refused("the certificate's private key does not open its key")
		}
	}
	if len(blob) < 12 {
		return nil, refused("its key is of a kind dbSelect does not know")
	}
	size := int(u32(blob, 8))
	if size > len(blob)-12 {
		return nil, refused("its key is of a kind dbSelect does not know")
	}
	secret := blob[12 : 12+size]
	var block cipher.Block
	switch algorithm := u32(blob, 4); algorithm {
	case 0x660E, 0x660F, 0x6610:
		block, err = aes.NewCipher(secret)
	case 0x6603:
		block, err = des.NewTripleDESCipher(secret)
	default:
		return nil, refused(fmt.Sprintf("its key is of a cipher dbSelect does not know (0x%X)", algorithm))
	}
	if err != nil {
		return nil, refused("its key is of a length its cipher does not have")
	}
	return &blockKey{block}, nil
}
