package sshtunnel

import (
	"crypto/rand"
	"crypto/rsa"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/MicahParks/dbselect/internal/sshtest"
)

// TestHostKeyAlgorithms orders a server's host key algorithms as ssh does: certificates, then those of the keys
// recorded for the host, an RSA key's three, then the rest, and leaves an unrecorded host to the library.
func TestHostKeyAlgorithms(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{
		knownhosts.Line([]string{knownhosts.Normalize("ed25519.example:2231")}, sshtest.NewSigner(t).PublicKey()),
		knownhosts.Line([]string{knownhosts.HashHostname(knownhosts.Normalize("hashed.example:22"))}, sshtest.NewSigner(t).PublicKey()),
		knownhosts.Line([]string{knownhosts.Normalize("rsa.example:22")}, rsaKey),
	}
	path := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys([]string{path})
	if err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		host string
		want []string
	}{
		"an ed25519 key":           {host: "ed25519.example:2231", want: []string{ssh.KeyAlgoED25519}},
		"an ed25519 key, hashed":   {host: "hashed.example:22", want: []string{ssh.KeyAlgoED25519}},
		"an RSA key":               {host: "rsa.example:22", want: []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA}},
		"a host on another port":   {host: "ed25519.example:22"},
		"a host known_hosts lacks": {host: "unknown.example:22"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := keys.algorithms(tc.host, &net.TCPAddr{IP: net.IPv4zero})
			if tc.want == nil {
				if got != nil {
					t.Fatalf("Algorithms = %v, want the library's own.", got)
				}
				return
			}
			certificates := slices.IndexFunc(got, func(a string) bool { return !strings.Contains(a, "-cert-v01@") })
			if certificates <= 0 || len(got) < certificates+len(tc.want) {
				t.Fatalf("Algorithms = %v, want the certificates first.", got)
			}
			if known := got[certificates : certificates+len(tc.want)]; !slices.Equal(known, tc.want) {
				t.Errorf("Algorithms after the certificates = %v, want %v.", known, tc.want)
			}
			for _, a := range slices.Concat(ssh.SupportedAlgorithms().HostKeys, ssh.InsecureAlgorithms().HostKeys) {
				if !slices.Contains(got, a) {
					t.Errorf("Algorithms = %v, want %s among them.", got, a)
				}
			}
		})
	}
}
