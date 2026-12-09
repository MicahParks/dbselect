package mongodb

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MicahParks/dbselect/internal/engine"
)

// TestTargetOf holds the offline rule's OCSP setting on every client, the fields' and a URL's whatever its TLS
// options, which the driver refuses beside a URL's tlsDisableCertificateRevocationCheck.
func TestTargetOf(t *testing.T) {
	tests := map[string]struct {
		params engine.Params
		// revocation is the URL's tlsDisableCertificateRevocationCheck kept, which checks no staple either.
		revocation bool
	}{
		"the fields":        {params: engine.Params{Host: "localhost"}},
		"the fields, TLS":   {params: engine.Params{Host: "localhost", TLSMode: "verify"}},
		"a URL":             {params: engine.Params{URL: "mongodb://localhost/shop"}},
		"a URL's TLS":       {params: engine.Params{URL: "mongodb://localhost/shop?tls=true"}},
		"a URL's own check": {params: engine.Params{URL: "mongodb://localhost/shop?tls=true&tlsDisableOCSPEndpointCheck=false"}},
		"a URL's tlsDisableCertificateRevocationCheck": {
			params:     engine.Params{URL: "mongodb://localhost/shop?tls=true&tlsDisableCertificateRevocationCheck=true"},
			revocation: true,
		},
		"a URL's tlsDisableCertificateRevocationCheck off": {
			params: engine.Params{URL: "mongodb://localhost/shop?tls=true&tlsDisableCertificateRevocationCheck=false"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			target, err := targetOf(tt.params)
			if err != nil {
				t.Fatal(err)
			}
			opts := target.options
			if err := opts.Validate(); err != nil {
				t.Fatal(err)
			}
			if tt.revocation {
				if opts.DisableCertificateRevocationCheck == nil || !*opts.DisableCertificateRevocationCheck || opts.DisableOCSPEndpointCheck != nil {
					t.Errorf("revocation %v, endpoint %v", opts.DisableCertificateRevocationCheck, opts.DisableOCSPEndpointCheck)
				}
				return
			}
			if opts.DisableOCSPEndpointCheck == nil || !*opts.DisableOCSPEndpointCheck || opts.DisableCertificateRevocationCheck != nil {
				t.Errorf("endpoint %v, revocation %v", opts.DisableOCSPEndpointCheck, opts.DisableCertificateRevocationCheck)
			}
		})
	}
}

// TestOCSP opens a server whose certificate names an OCSP responder and staples nothing: the client asks the
// responder nothing, the offline rule.
func TestOCSP(t *testing.T) {
	var asked atomic.Int32
	responder := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(responder.Close)

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "dbselect-ocsp-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ = x509.ParseCertificate(caDER)
	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		OCSPServer:   []string{responder.URL},
	}, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}

	// The server finishes the handshake and answers nothing after it, as no MongoDB.
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var handshakes atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				if conn.(*tls.Conn).HandshakeContext(context.Background()) == nil {
					handshakes.Add(1)
					_, _ = io.Copy(io.Discard, conn)
				}
			}()
		}
	}()

	_, port, _ := net.SplitHostPort(listener.Addr().String())
	raw := "mongodb://localhost:" + port + "/?tls=true&tlsCAFile=" + url.QueryEscape(caFile)
	if db, err := (Driver{}).Open(t.Context(), engine.Params{URL: raw, ConnectTimeout: 500 * time.Millisecond}); err == nil {
		db.Close()
		t.Fatal("opened a server that answers nothing")
	}
	if handshakes.Load() == 0 || asked.Load() != 0 {
		t.Errorf("%d handshakes, the responder asked %d times", handshakes.Load(), asked.Load())
	}
}
