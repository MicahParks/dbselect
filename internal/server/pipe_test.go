package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// pipeEnd is the shell's end of the pipe: what it writes the binary reads on stdin, and the reverse.
type pipeEnd struct {
	io.Reader
	io.WriteCloser
}

func (pipeEnd) Close() error                     { return nil }
func (pipeEnd) LocalAddr() net.Addr              { return pipeAddr{} }
func (pipeEnd) RemoteAddr() net.Addr             { return pipeAddr{} }
func (pipeEnd) SetDeadline(time.Time) error      { return nil }
func (pipeEnd) SetReadDeadline(time.Time) error  { return nil }
func (pipeEnd) SetWriteDeadline(time.Time) error { return nil }

func TestServePipe(t *testing.T) {
	stdinRead, shellWrites := io.Pipe()
	shellReads, stdoutWrite := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	served := make(chan error, 1)
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, r.Proto+" "+r.URL.Path+" "+string(body))
	})
	go func() {
		served <- ServePipe(ctx, app, stdinRead, stdoutWrite, func() time.Duration { return time.Second })
	}()

	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	conn := pipeEnd{Reader: shellReads, WriteCloser: shellWrites}
	client := &http.Client{Transport: &http.Transport{
		Protocols:   protocols,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
	}}
	for _, body := range []string{"one", "two"} {
		resp, err := client.Post("http://app/dbselect.v1.ConfigService/GetSettings", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if want := "HTTP/2.0 /dbselect.v1.ConfigService/GetSettings " + body; string(got) != want {
			t.Errorf("answer = %q, want %q", got, want)
		}
	}

	_ = shellWrites.Close()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("ServePipe = %v once the shell closed its end", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServePipe did not return once the shell closed its end")
	}
}
