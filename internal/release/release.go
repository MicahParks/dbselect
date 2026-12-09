package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
)

// prefix begins every signed manifest, and the signature covers it, binding the format's version.
const prefix = "DBSELECT-RELEASE-1."

var ErrInvalid = errors.New("the release manifest is not valid")

// publicKey, set by the linker, is the base64 Ed25519 key the release manifest is signed with. A build without it
// trusts no manifest.
var publicKey string

// PublicKey is the key this build trusts release manifests from, nil in a build that carries none.
func PublicKey() (ed25519.PublicKey, error) {
	if publicKey == "" {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		return nil, fmt.Errorf("decode the release public key this build carries: %w", err)
	}
	if len(key) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("the release public key this build carries is %d bytes, not %d", len(key), ed25519.PublicKeySize)
	}
	return key, nil
}

// Verify checks a signed manifest, DBSELECT-RELEASE-1.<payload>.<signature>, against key and returns what it lists.
// The signature is over the bytes received, which are never re-marshaled.
func Verify(key ed25519.PublicKey, signed []byte) (*releasev1.Manifest, error) {
	parts := bytes.Split(signed, []byte("."))
	if len(key) != ed25519.PublicKeySize || len(parts) != 3 || string(parts[0])+"." != prefix {
		return nil, ErrInvalid
	}
	payload, err := base64.RawURLEncoding.AppendDecode(nil, parts[1])
	if err != nil {
		return nil, ErrInvalid
	}
	signature, err := base64.RawURLEncoding.AppendDecode(nil, parts[2])
	if err != nil {
		return nil, ErrInvalid
	}
	if !ed25519.Verify(key, append([]byte(prefix), payload...), signature) {
		return nil, ErrInvalid
	}
	m := &releasev1.Manifest{}
	if err := proto.Unmarshal(payload, m); err != nil {
		return nil, ErrInvalid
	}
	return m, nil
}
