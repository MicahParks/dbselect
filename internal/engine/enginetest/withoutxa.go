package enginetest

import (
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/url"
	"slices"
	"testing"
)

// WithoutXA is a MySQL or MariaDB test URL through a proxy that answers XA START as a Galera cluster does, which takes
// no XA transaction, and passes everything else.
func WithoutXA(t *testing.T, raw string) string {
	t.Helper()
	return refusing(t, raw, "XA START")
}

// WithoutReadOnly is one through a proxy that refuses a read-only transaction too, and a session of them, as TiDB does.
func WithoutReadOnly(t *testing.T, raw string) string {
	t.Helper()
	return refusing(t, raw, "XA START", "SET SESSION TRANSACTION READ ONLY", "START TRANSACTION READ ONLY")
}

func refusing(t *testing.T, raw string, statements ...string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	server := u.Host
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			go refuse(client, server, statements)
		}
	}()
	u.Host = l.Addr().String()
	// The proxy reads what passes.
	query := u.Query()
	query.Set("tls", "disabled")
	u.RawQuery = query.Encode()
	return u.String()
}

func refuse(client net.Conn, address string, statements []string) {
	defer func() { _ = client.Close() }()
	server, err := net.Dial("tcp", address)
	if err != nil {
		return
	}
	defer func() { _ = server.Close() }()
	go func() {
		_, _ = io.Copy(client, server)
		_ = client.Close()
	}()
	// Error 1235, as Galera gives it, in a packet that answers a statement: its length, its number, and its payload.
	refusal := append([]byte{0xff, 0xd3, 0x04}, "#42000This version of MariaDB doesn't yet support 'XA transactions with Galera replication'"...)
	answer := append([]byte{byte(len(refusal)), 0, 0, 1}, refusal...)
	for {
		head := make([]byte, 4)
		if _, err := io.ReadFull(client, head); err != nil {
			return
		}
		payload := make([]byte, binary.LittleEndian.Uint32([]byte{head[0], head[1], head[2], 0}))
		if _, err := io.ReadFull(client, payload); err != nil {
			return
		}
		if slices.ContainsFunc(statements, func(s string) bool { return bytes.HasPrefix(payload, []byte("\x03"+s)) }) {
			if _, err := client.Write(answer); err != nil {
				return
			}
			continue
		}
		if _, err := server.Write(append(head, payload...)); err != nil {
			return
		}
	}
}
