package release

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	releasev1 "github.com/MicahParks/dbselect/gen/dbselect/release/v1"
)

func sign(t *testing.T, key ed25519.PrivateKey, prefix string, payload []byte) []byte {
	t.Helper()
	signature := ed25519.Sign(key, append([]byte(prefix), payload...))
	return []byte(prefix + base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(signature))
}

func TestVerify(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPublic, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	want := releasev1.Manifest_builder{
		Releases: []*releasev1.Release{
			releasev1.Release_builder{
				Version:     proto.String("1.0.0"),
				ReleaseTime: timestamppb.New(time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)),
				Builds: []*releasev1.Build{
					releasev1.Build_builder{
						Os:        releasev1.OperatingSystem_OPERATING_SYSTEM_LINUX.Enum(),
						Arch:      releasev1.Architecture_ARCHITECTURE_X64.Enum(),
						Format:    releasev1.Format_FORMAT_DEB.Enum(),
						Path:      proto.String("/apt/pool/main/dbSelect-1.0.0-linux-amd64.deb"),
						Sha256:    make([]byte, 32),
						SizeBytes: proto.Int64(123),
					}.Build(),
				},
			}.Build(),
		},
	}.Build()
	payload, err := proto.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	signed := sign(t, private, prefix, payload)
	tampered := sign(t, private, prefix, payload)
	tampered[len(prefix)] ^= 1

	tests := map[string]struct {
		key    ed25519.PublicKey
		signed []byte
		ok     bool
	}{
		"signed by the key":         {key: public, signed: signed, ok: true},
		"no releases":               {key: public, signed: sign(t, private, prefix, nil), ok: true},
		"another key":               {key: otherPublic, signed: signed},
		"no key":                    {key: nil, signed: signed},
		"a license key's prefix":    {key: public, signed: sign(t, private, "DBSELECT-1.", payload)},
		"a later format":            {key: public, signed: sign(t, private, "DBSELECT-RELEASE-2.", payload)},
		"the payload changed":       {key: public, signed: tampered},
		"a trailing newline":        {key: public, signed: append(append([]byte{}, signed...), '\n'), ok: true},
		"two parts":                 {key: public, signed: []byte("DBSELECT-RELEASE-1.abc")},
		"empty":                     {key: public, signed: nil},
		"a payload that is not one": {key: public, signed: sign(t, private, prefix, []byte{0xff, 0xff})},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Verify(tc.key, tc.signed)
			if !tc.ok {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("Verify = %v, %v; want ErrInvalid", got, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if name == "signed by the key" && !proto.Equal(got, want) {
				t.Errorf("Verify = %v, want %v", got, want)
			}
		})
	}
}

func TestPublicKey(t *testing.T) {
	tests := map[string]struct {
		linked string
		want   int
		fails  bool
	}{
		"none":       {linked: "", want: 0},
		"a key":      {linked: "bn8zo/AAy4meVXfhYLbE7mZZi24ZFMV+Yy1s48HxIOw=", want: ed25519.PublicKeySize},
		"not base64": {linked: "not base64!", fails: true},
		"too short":  {linked: "AAAA", fails: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			was := publicKey
			publicKey = tc.linked
			t.Cleanup(func() { publicKey = was })
			got, err := PublicKey()
			if (err != nil) != tc.fails {
				t.Fatalf("PublicKey: %v", err)
			}
			if len(got) != tc.want {
				t.Errorf("PublicKey is %d bytes, want %d", len(got), tc.want)
			}
		})
	}
}
