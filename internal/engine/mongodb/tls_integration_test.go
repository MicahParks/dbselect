package mongodb

import (
	"context"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/enginetest"
)

const tlsEnv = "DBSELECT_TEST_MONGODB_TLS_URL"

// TestTLS opens the compose mongodb-tls, which takes TLS alone on the test CA's certificate for localhost and
// 127.0.0.1, trusted through SSL_CERT_DIR: under each mode by the fields, by a URL, through an SSH tunnel, and by a
// mongodb+srv:// URL whose records a DNS server of the test's own answers.
func TestTLS(t *testing.T) {
	raw := os.Getenv(tlsEnv)
	if raw == "" {
		t.Skip(tlsEnv + " is not set")
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	fields := func(host, mode string) engine.Params {
		return engine.Params{Host: host, Port: uint32(port), Database: suiteDB, TLSMode: mode, PoolSize: 2, ConnectTimeout: 2 * time.Second}
	}
	reads := func(t *testing.T, dr Driver, p engine.Params) engine.DB {
		t.Helper()
		db, err := dr.Open(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		if _, err := db.Catalog(ctx, false); err != nil {
			t.Fatal(err)
		}
		return db
	}

	opened := map[string]engine.Params{
		"require": fields("localhost", "require"),
		"require by a name the certificate lacks": fields("127.0.0.2", "require"),
		"verify": fields("localhost", "verify"),
		"verify by the address the certificate names":      fields("127.0.0.1", "verify"),
		"a URL's tls=true, verified":                       {URL: raw, ConnectTimeout: 2 * time.Second},
		"a URL's tlsInsecure":                              {URL: strings.Replace(raw, "localhost", "127.0.0.2", 1) + "&tlsInsecure=true", ConnectTimeout: 2 * time.Second},
		"a URL's tlsDisableCertificateRevocationCheck":     {URL: raw + "&tlsDisableCertificateRevocationCheck=true", ConnectTimeout: 2 * time.Second},
		"a URL's tlsDisableCertificateRevocationCheck off": {URL: raw + "&tlsDisableCertificateRevocationCheck=false", ConnectTimeout: 2 * time.Second},
	}
	for name, p := range opened {
		t.Run(name, func(t *testing.T) {
			reads(t, Driver{}, p)
		})
	}

	refused := map[string]struct {
		params engine.Params
		want   string
	}{
		"verify by a name the certificate lacks": {fields("127.0.0.2", "verify"), "certificate"},
		"a URL's tls=true by that name":          {engine.Params{URL: strings.Replace(raw, "localhost", "127.0.0.2", 1), ConnectTimeout: 2 * time.Second}, "certificate"},
		"disable, which the server refuses":      {fields("localhost", "disable"), ""},
	}
	for name, tt := range refused {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, err := Driver{}.Open(ctx, tt.params)
			if err == nil {
				db.Close()
				t.Fatal("opened")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("refused by %v", err)
			}
		})
	}

	t.Run("verify through an SSH tunnel", func(t *testing.T) {
		tunnels, ssh, server := enginetest.Tunnel(t)
		p := fields("localhost", "verify")
		p.SSH = ssh
		reads(t, Driver{Tunnels: tunnels}, p)
		if server.Forwards() == 0 {
			t.Error("nothing went through the tunnel")
		}
	})

	t.Run("a mongodb+srv:// URL is the hosts its SRV records name, under TLS by default", func(t *testing.T) {
		const node = "node.dbselect.test."
		dns := dnsServer(t, func(q dnsmessage.Question) []dnsmessage.ResourceBody {
			switch {
			case q.Type == dnsmessage.TypeSRV && q.Name.String() == "_mongodb._tcp.cluster.dbselect.test.":
				return []dnsmessage.ResourceBody{&dnsmessage.SRVResource{Port: uint16(port), Target: dnsmessage.MustNewName(node)}}
			case q.Type == dnsmessage.TypeTXT && q.Name.String() == "cluster.dbselect.test.":
				return []dnsmessage.ResourceBody{&dnsmessage.TXTResource{TXT: []string{"authSource=admin"}}}
			case q.Type == dnsmessage.TypeA && q.Name.String() == node:
				return []dnsmessage.ResourceBody{&dnsmessage.AResource{A: [4]byte{127, 0, 0, 1}}}
			}
			return nil
		})
		saved := net.DefaultResolver
		net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, dns)
		}}
		t.Cleanup(func() { net.DefaultResolver = saved })
		db := reads(t, Driver{}, engine.Params{URL: "mongodb+srv://cluster.dbselect.test/dbselect?tlsInsecure=true", ConnectTimeout: 5 * time.Second})
		if info := db.Info(); info.Host != "node.dbselect.test" || int(info.Port) != int(port) || info.Database != suiteDB {
			t.Errorf("info %+v", info)
		}
	})
}

// dnsServer answers DNS over UDP on a port of its own, as a customer's DNS server would: each question with
// the records answer gives, or none.
func dnsServer(t *testing.T, answer func(dnsmessage.Question) []dnsmessage.ResourceBody) string {
	t.Helper()
	reply := func(query []byte) []byte {
		var p dnsmessage.Parser
		h, err := p.Start(query)
		if err != nil {
			return nil
		}
		q, err := p.Question()
		if err != nil {
			return nil
		}
		b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: h.ID, Response: true, Authoritative: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true})
		b.EnableCompression()
		_ = b.StartQuestions()
		_ = b.Question(q)
		_ = b.StartAnswers()
		for _, body := range answer(q) {
			rh := dnsmessage.ResourceHeader{Name: q.Name, Class: dnsmessage.ClassINET, TTL: 60}
			switch r := body.(type) {
			case *dnsmessage.SRVResource:
				_ = b.SRVResource(rh, *r)
			case *dnsmessage.TXTResource:
				_ = b.TXTResource(rh, *r)
			case *dnsmessage.AResource:
				_ = b.AResource(rh, *r)
			}
		}
		out, _ := b.Finish()
		return out
	}
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = udp.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			if out := reply(buf[:n]); out != nil {
				_, _ = udp.WriteTo(out, from)
			}
		}
	}()
	return udp.LocalAddr().String()
}
