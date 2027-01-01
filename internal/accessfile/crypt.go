package accessfile

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"hash"
	"math"
	"strings"
	"unicode/utf16"
)

// PasswordError is a file that opens with its password alone.
type PasswordError struct {
	// Wrong is where one was given.
	Wrong bool
}

func (e *PasswordError) Error() string {
	if e.Wrong {
		return "the password is wrong"
	}
	return "it is protected by a password"
}

func unmask(page []byte) {
	n := len(headerMask)
	if page[versionAt] == 0 {
		n = jet3.masked
	}
	for i := range min(n, len(page)-maskedAt) {
		page[maskedAt+i] ^= headerMask[i]
	}
}

// passwordMask is over the password of a file of Access 2000 on.
func (l *layout) passwordMask(first []byte) []byte {
	if l.passwordDate < 0 {
		return []byte{0}
	}
	date := math.Float64frombits(binary.LittleEndian.Uint64(first[l.passwordDate:]))
	return binary.LittleEndian.AppendUint32(nil, uint32(wholeInt(date)))
}

// wholeInt cuts a number to 32 bits as Java does, whose the reading is ported from.
func wholeInt(f float64) int32 {
	switch {
	case f != f:
		return 0
	case f >= math.MaxInt32:
		return math.MaxInt32
	case f <= math.MinInt32:
		return math.MinInt32
	}
	return int32(f)
}

// unlock checks the password, and sets how the pages are decrypted. scheme names the encryption, empty without one.
func (f *File) unlock(first []byte, password string) (scheme string, err error) {
	key := first[keyAt : keyAt+4]
	blank := bytes.Equal(key, make([]byte, 4))
	refused := &PasswordError{Wrong: password != ""}
	switch f.layout.version {
	case Access97, Access2000:
		if !f.layout.storedPassword(first, password) {
			return "", refused
		}
		if blank {
			return "", nil
		}
		f.pages.decrypt = rc4Pages(bytes.Clone(key), 0, 0)
		return "encoded (RC4)", nil
	case Money:
		return f.unlockMoney(first, password, refused)
	}
	if blank {
		return "", nil
	}
	return f.unlockOffice(first, bytes.Clone(key), password, refused)
}

// storedPassword reports the password that a file of Access 2003 or older keeps in its first page, or that it has none.
func (l *layout) storedPassword(first []byte, password string) bool {
	stored := bytes.Clone(first[passwordAt : passwordAt+l.passwordSize])
	mask := l.passwordMask(first)
	for i := range stored {
		stored[i] ^= mask[i%len(mask)]
	}
	if bytes.Equal(stored, make([]byte, len(stored))) {
		return true
	}
	var given []byte
	if l.version == Access97 {
		given = encodeANSI(password, u16(first, codePageAt))
	} else {
		given = wide(password)
	}
	if len(given) > len(stored) {
		return false
	}
	return bytes.Equal(append(given, make([]byte, len(stored)-len(given))...), stored)
}

func wide(s string) []byte {
	var out []byte
	for _, c := range utf16.Encode([]rune(s)) {
		out = binary.LittleEndian.AppendUint16(out, c)
	}
	return out
}

// withPage is a key with a page's number over four of its bytes.
func withPage(key []byte, at int, page uint32) []byte {
	out := bytes.Clone(key)
	binary.LittleEndian.PutUint32(out[at:], binary.LittleEndian.Uint32(out[at:])^page)
	return out
}

// rc4Pages decrypts pages up to last, each with a key of its own: zero is every page.
func rc4Pages(key []byte, at int, last uint32) func([]byte, uint32) error {
	return func(page []byte, number uint32) error {
		if last > 0 && number > last {
			return nil
		}
		return rc4Over(withPage(key, at, number), page)
	}
}

func rc4Over(key, b []byte) error {
	c, err := rc4.NewCipher(key)
	if err == nil {
		c.XORKeyStream(b, b)
	}
	return err
}

const (
	moneySalt  = 0x72
	moneyFlags = 0x298
	moneyCheck = 0x2e9
	// moneyLast is the last page Money encrypts.
	moneyLast = 0xe
)

func (f *File) unlockMoney(first []byte, password string, refused error) (string, error) {
	salt := first[moneySalt : moneySalt+8]
	if first[moneyFlags]&6 == 0 {
		// The older scheme mixes the password's place and the file's name into the key, and needs no password.
		key := bytes.Clone(salt[:4])
		region := bytes.Clone(first[passwordAt : passwordAt+80])
		mask := f.layout.passwordMask(first)
		for i := range 40 {
			region[i] ^= mask[i%4]
		}
		for i := range 20 {
			region[60+i] ^= mask[i%4]
		}
		mix := func(b []byte) {
			n := binary.LittleEndian.Uint32(key)
			for i, c := range b {
				n ^= uint32(c) << (i % 24)
			}
			binary.LittleEndian.PutUint32(key, n)
		}
		every := make([]byte, 40)
		for i := range every {
			every[i] = region[i*2]
		}
		mix(every)
		mix(first[engineNameAt : engineNameAt+15])
		f.pages.decrypt = rc4Pages(key, 0, moneyLast)
		return "Microsoft Money's (RC4)", nil
	}
	given := make([]byte, 40)
	copy(given, wide(strings.ToUpper(password)))
	digest := md5.New()
	if first[moneyFlags]&0x20 != 0 {
		digest = sha1.New()
	}
	digest.Write(given)
	key := digest.Sum(nil)[:16]
	check := bytes.Clone(first[moneyCheck+int(first[moneySalt]):][:4])
	if !bytes.Equal(check, make([]byte, 4)) {
		if err := rc4Over(append(bytes.Clone(key), salt...), check); err != nil {
			return "", err
		}
		if !bytes.Equal(check, salt[:4]) {
			return "", refused
		}
	}
	f.pages.decrypt = rc4Pages(append(key, salt[:4]...), 16, moneyLast)
	return "Microsoft Money's (RC4)", nil
}

const officeAt = 0x299

// maxPassword is how many characters of a password count.
const maxPassword = 255

// unlockOffice reads the encryption of Access 2007 on, which is that of an Office document.
func (f *File) unlockOffice(first, key []byte, password string, refused error) (string, error) {
	r := &reader{b: first, at: officeAt}
	r = &reader{b: r.bytes(r.u16())}
	major, minor := r.u16(), r.u16()
	if r.err != nil {
		return "", damaged("what says how it is encrypted ends early")
	}
	if units := utf16.Encode([]rune(password)); len(units) > maxPassword {
		password = string(utf16.Decode(units[:maxPassword]))
	}
	secret := wide(password)
	var ok bool
	var scheme string
	var err error
	switch {
	case major == 4 && minor == 4:
		scheme, ok, err = f.agile(r, key, secret)
	case major == 1 && minor == 1:
		scheme, ok, err = f.binaryRC4(r, key, secret)
	case (major == 3 || major == 4) && minor == 3:
		return "", errors.New("it is encrypted by a program of someone else's (extensible encryption), which is not read")
	case major >= 2 && major <= 4 && minor == 2:
		scheme, ok, err = f.cryptoAPI(r, key, secret)
	default:
		return "", fmt.Errorf("it is encrypted in a way that is not read (version %d.%d)", major, minor)
	}
	if err != nil {
		return "", err
	}
	if !ok {
		return "", refused
	}
	return scheme, nil
}

func digest(h func() hash.Hash, parts ...[]byte) []byte {
	d := h()
	for _, p := range parts {
		d.Write(p)
	}
	return d.Sum(nil)
}

// spun is a hash repeated, the number of the turn before it each time.
func spun(h func() hash.Hash, base []byte, turns int) []byte {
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

func sized(b []byte, n int, pad byte) []byte {
	out := bytes.Repeat([]byte{pad}, n)
	copy(out, b)
	return out
}

func (f *File) binaryRC4(r *reader, key, secret []byte) (string, bool, error) {
	salt, verifier, check := r.bytes(16), bytes.Clone(r.bytes(16)), bytes.Clone(r.bytes(16))
	if r.err != nil {
		return "", false, r.err
	}
	part := append(digest(md5.New, secret)[:5], salt...)
	base := digest(md5.New, bytes.Repeat(part, 16))[:5]
	of := func(block []byte) []byte { return digest(md5.New, base, block) }
	c, err := rc4.NewCipher(of(make([]byte, 4)))
	if err != nil {
		return "", false, err
	}
	c.XORKeyStream(verifier, verifier)
	c.XORKeyStream(check, check)
	f.pages.decrypt = func(page []byte, number uint32) error { return rc4Over(of(withPage(key, 0, number)), page) }
	return "RC4, 40 bits", bytes.Equal(check, digest(md5.New, verifier)), nil
}

const (
	flagCryptoAPI = 0x04
	flagExternal  = 0x10
	flagAES       = 0x20
)

// cryptoAPI is the encryption an Office 2007 document states with a header and a verifier.
func (f *File) cryptoAPI(r *reader, key, secret []byte) (string, bool, error) {
	outer := r.u32()
	if outer&flagCryptoAPI == 0 {
		return "", false, errors.New("it is encrypted in a way that is not read")
	}
	h := &reader{b: r.bytes(int(r.u32()))}
	flags := h.u32()
	h.skip(4)
	algorithm, hashing, bits := h.u32(), h.u32(), int(h.u32())
	h.skip(12)
	if h.err != nil {
		return "", false, h.err
	}
	provider, _, _ := strings.Cut(decodeWide(h.b[h.at:]), "\x00")
	if algorithm == 0 && flags&flagExternal == 0 && flags&flagCryptoAPI != 0 {
		if algorithm = 0x6801; flags&flagAES != 0 {
			algorithm = 0x660e
		}
	}
	if hashing != 0x8004 && (hashing != 0 || flags&flagExternal != 0) {
		return "", false, fmt.Errorf("it is encrypted with a hash that is not read (%#x)", hashing)
	}
	least, most := 0, 0
	switch algorithm {
	case 0x6801:
		least, most = 0x28, 0x200
		if bits == 0 {
			bits = 0x80
			if name := strings.ToLower(strings.TrimSpace(provider)); name == "" || strings.Contains(name, " base ") {
				bits = 0x28
			}
		}
	case 0x660e, 0x660f, 0x6610:
		least = 128 + 64*int(algorithm-0x660e)
		most = least
	default:
		return "", false, fmt.Errorf("it is encrypted with a cipher that is not read (%#x)", algorithm)
	}
	if bits == 0 {
		bits = least
	}
	if bits < least || bits > most || bits%8 != 0 || bits/8 > 40 {
		return "", false, fmt.Errorf("it is encrypted with a key of %d bits, which its cipher does not take", bits)
	}
	if r.u32() != 16 {
		return "", false, damaged("its password's salt is not of 16 bytes")
	}
	stream := algorithm == 0x6801
	salt, verifier := r.bytes(16), bytes.Clone(r.bytes(16))
	hashSize, long := int(r.u32()), 32
	if stream {
		long = 20
	}
	check := bytes.Clone(r.bytes(long))
	if r.err != nil {
		return "", false, r.err
	}
	if hashSize < 1 || hashSize > long {
		return "", false, damaged("its password's check is of %d bytes", hashSize)
	}
	base := digest(sha1.New, salt, secret)
	if stream && outer&flagAES == 0 {
		of := func(block []byte) []byte {
			k := digest(sha1.New, base, block)
			k = sized(k, bits/8, 0)
			if bits == 40 {
				k = sized(k, 16, 0)
			}
			return k
		}
		c, err := rc4.NewCipher(of(make([]byte, 4)))
		if err != nil {
			return "", false, err
		}
		c.XORKeyStream(verifier, verifier)
		c.XORKeyStream(check, check)
		f.pages.decrypt = func(page []byte, number uint32) error { return rc4Over(of(withPage(key, 0, number)), page) }
		return fmt.Sprintf("RC4, %d bits", bits), bytes.Equal(sized(digest(sha1.New, verifier), hashSize, 0), check[:hashSize]), nil
	}
	if stream {
		return "", false, errors.New("it is encrypted in a way that contradicts itself")
	}
	turns := 50000
	if outer&flagAES == 0 {
		// A header that names AES under the flags of RC4 is written by programs that skip the turns.
		turns = 0
	}
	base = spun(sha1.New, base, turns)
	of := func(block []byte) (cipher.Block, error) {
		last := digest(sha1.New, base, block)
		x := func(pad byte) []byte {
			b := bytes.Repeat([]byte{pad}, 64)
			for i, c := range last {
				b[i] ^= c
			}
			return digest(sha1.New, b)
		}
		return aes.NewCipher(sized(append(x(0x36), x(0x5c)...), bits/8, 0))
	}
	c, err := of(make([]byte, 4))
	if err != nil {
		return "", false, err
	}
	blocks(c, verifier)
	blocks(c, check)
	f.pages.decrypt = func(page []byte, number uint32) error {
		c, err := of(withPage(key, 0, number))
		if err == nil {
			blocks(c, page)
		}
		return err
	}
	return fmt.Sprintf("AES, %d bits", bits), bytes.Equal(sized(digest(sha1.New, verifier), hashSize, 0), check[:hashSize]), nil
}

// blocks decrypts each block by itself.
func blocks(c cipher.Block, b []byte) {
	for n := c.BlockSize(); len(b) >= n; b = b[n:] {
		c.Decrypt(b, b)
	}
}

// agileXML is what an Office 2010 document states its encryption with.
type agileXML struct {
	Key       agileKey `xml:"keyData"`
	Encryptor []struct {
		URI      string     `xml:"uri,attr"`
		Password []agileKey `xml:"encryptedKey"`
	} `xml:"keyEncryptors>keyEncryptor"`
}

type agileKey struct {
	SaltSize   int    `xml:"saltSize,attr"`
	BlockSize  int    `xml:"blockSize,attr"`
	KeyBits    int    `xml:"keyBits,attr"`
	HashSize   int    `xml:"hashSize,attr"`
	Cipher     string `xml:"cipherAlgorithm,attr"`
	Chaining   string `xml:"cipherChaining,attr"`
	Hash       string `xml:"hashAlgorithm,attr"`
	Salt       string `xml:"saltValue,attr"`
	Spin       int    `xml:"spinCount,attr"`
	Verifier   string `xml:"encryptedVerifierHashInput,attr"`
	VerifyHash string `xml:"encryptedVerifierHashValue,attr"`
	KeyValue   string `xml:"encryptedKeyValue,attr"`
}

// maxSpin is the most turns the format lets a password's hash take.
const maxSpin = 10_000_000

const passwordURI = "http://schemas.microsoft.com/office/2006/keyEncryptor/password"

func plain(name string) string {
	return strings.NewReplacer("-", "", "_", "").Replace(strings.ToUpper(strings.TrimSpace(name)))
}

func (k *agileKey) hash() (func() hash.Hash, error) {
	switch plain(k.Hash) {
	case "SHA1":
		return sha1.New, nil
	case "SHA256":
		return sha256.New, nil
	case "SHA384":
		return sha512.New384, nil
	case "SHA512":
		return sha512.New, nil
	case "MD5":
		return md5.New, nil
	}
	return nil, fmt.Errorf("it is encrypted with the hash %q, which is not read", k.Hash)
}

// opener decrypts bytes in place with a key.
type opener func(key, iv, b []byte) error

func (k *agileKey) cipher() (opener, error) {
	var make func(key []byte) (cipher.Block, error)
	name := plain(k.Cipher)
	switch name {
	case "AES":
		make = aes.NewCipher
	case "DES":
		make = des.NewCipher
	case "3DES", "3DES112":
		make = func(key []byte) (cipher.Block, error) {
			if len(key) == 16 {
				key = append(bytes.Clone(key), key[:8]...)
			}
			return des.NewTripleDESCipher(key)
		}
	default:
		return nil, fmt.Errorf("it is encrypted with the cipher %q, which is not read", k.Cipher)
	}
	chaining := plain(k.Chaining)
	if chaining != "CHAININGMODECBC" && chaining != "CHAININGMODECFB" && chaining != "CHAININGMODEECB" {
		return nil, fmt.Errorf("it is encrypted with the chaining %q, which is not read", k.Chaining)
	}
	return func(key, iv, b []byte) error {
		c, err := make(key)
		if err != nil {
			return err
		}
		if len(b)%c.BlockSize() != 0 {
			return damaged("what is encrypted does not fill its last block")
		}
		switch chaining {
		case "CHAININGMODEECB":
			blocks(c, b)
		case "CHAININGMODECBC":
			cipher.NewCBCDecrypter(c, sized(iv, c.BlockSize(), 0)).CryptBlocks(b, b)
		default:
			// The feedback is a byte at a time.
			register, out := sized(iv, c.BlockSize(), 0), bytes.Repeat([]byte{0}, c.BlockSize())
			for i, coded := range b {
				c.Encrypt(out, register)
				b[i] = coded ^ out[0]
				register = append(register[1:], coded)
			}
		}
		return nil
	}, nil
}

func (f *File) agile(r *reader, key, secret []byte) (string, bool, error) {
	if r.u32() != 0x40 {
		return "", false, errors.New("it is encrypted in a way that is not read")
	}
	var x agileXML
	if err := xml.Unmarshal(bytes.TrimRight(r.b[r.at:], "\x00"), &x); err != nil {
		return "", false, damaged("what says how it is encrypted is not XML")
	}
	if len(x.Encryptor) != 1 || x.Encryptor[0].URI != passwordURI || len(x.Encryptor[0].Password) != 1 {
		return "", false, errors.New("it is encrypted by something other than a password, as a certificate, which is not read")
	}
	p := &x.Encryptor[0].Password[0]
	data := &x.Key
	if p.Spin < 0 || p.Spin > maxSpin || p.KeyBits < 8 || p.KeyBits > 512 || p.BlockSize < 1 || p.BlockSize > 64 || data.BlockSize < 1 || data.BlockSize > 64 {
		return "", false, damaged("what says how it is encrypted is out of its bounds")
	}
	var err error
	coded := func(s string) []byte {
		b, bad := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(s), ""))
		if bad != nil {
			err = damaged("what says how it is encrypted is not base64")
		}
		return b
	}
	salt, verifier, check, value, dataSalt := coded(p.Salt), coded(p.Verifier), coded(p.VerifyHash), coded(p.KeyValue), coded(data.Salt)
	if err != nil {
		return "", false, err
	}
	hashed, err := p.hash()
	if err != nil {
		return "", false, err
	}
	open, err := p.cipher()
	if err != nil {
		return "", false, err
	}
	pageHash, err := data.hash()
	if err != nil {
		return "", false, err
	}
	openPage, err := data.cipher()
	if err != nil {
		return "", false, err
	}
	base := spun(hashed, digest(hashed, salt, secret), p.Spin)
	for _, part := range []struct {
		b     []byte
		block string
	}{
		{verifier, "\xfe\xa7\xd2\x76\x3b\x4b\x9e\x79"},
		{check, "\xd7\xaa\x0f\x6d\x30\x61\x34\x4e"},
		{value, "\x14\x6e\x0b\xe7\xab\xac\xd0\xd6"},
	} {
		if err := open(sized(digest(hashed, base, []byte(part.block)), p.KeyBits/8, 0x36), salt, part.b); err != nil {
			return "", false, err
		}
	}
	sum := digest(hashed, verifier)
	if rest := len(sum) % p.BlockSize; rest != 0 {
		sum = sized(sum, len(sum)+p.BlockSize-rest, 0)
	}
	if !bytes.Equal(sum, check) {
		return "", false, nil
	}
	f.pages.decrypt = func(page []byte, number uint32) error {
		return openPage(value, sized(digest(pageHash, dataSalt, withPage(key, 0, number)), data.BlockSize, 0x36), page)
	}
	return fmt.Sprintf("%s, %d bits", data.Cipher, data.KeyBits), true, nil
}
