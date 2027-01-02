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

// servePipe serves app to a shell until the test's end, and is the shell's client, its end of the pipe, and what ends
// the app. Its served gets what ServePipe returned.
func servePipe(t *testing.T, app http.HandlerFunc, grace time.Duration) (client *http.Client, leave, stop func(), served chan error) {
	t.Helper()
	stdinRead, shellWrites := io.Pipe()
	shellReads, stdoutWrite := io.Pipe()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	served = make(chan error, 1)
	go func() {
		served <- ServePipe(ctx, app, stdinRead, stdoutWrite, cancel, func() time.Duration { return grace })
	}()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	conn := pipeEnd{Reader: shellReads, WriteCloser: shellWrites}
	client = &http.Client{Transport: &http.Transport{
		Protocols:   protocols,
		DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil },
	}}
	return client, func() {
		_ = shellWrites.Close()
		_ = shellReads.Close()
	}, cancel, served
}

func returned(t *testing.T, served <-chan error) {
	t.Helper()
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("ServePipe = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServePipe did not return")
	}
}

func TestServePipe(t *testing.T) {
	client, leave, _, served := servePipe(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = io.WriteString(w, r.Proto+" "+r.URL.Path+" "+string(body))
	}, time.Second)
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
	leave()
	returned(t, served)
}

func TestServePipeEndsItsCalls(t *testing.T) {
	tests := map[string]struct {
		// end ends the app, by the shell's leaving or by the app's own stop.
		end func(leave, stop func())
		// takes is how long the call would take, uncut.
		takes time.Duration
		want  string
	}{
		"the shell leaves: the call is cut off and cleans up":   {end: func(leave, _ func()) { leave() }, takes: time.Minute, want: "cut off, cleaned up"},
		"the app stops: the call has its time to finish":        {end: func(_, stop func()) { stop() }, takes: 300 * time.Millisecond, want: "finished, cleaned up"},
		"the app stops: a call longer than that is cut off too": {end: func(_, stop func()) { stop() }, takes: time.Minute, want: "cut off, cleaned up"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			under := make(chan struct{})
			var did string
			client, leave, stop, served := servePipe(t, func(w http.ResponseWriter, r *http.Request) {
				close(under)
				select {
				case <-r.Context().Done():
					did = "cut off"
				case <-time.After(tt.takes):
					did = "finished"
				}
				time.Sleep(200 * time.Millisecond)
				did += ", cleaned up"
			}, time.Second)
			go func() {
				if resp, err := client.Get("http://app/"); err == nil {
					_ = resp.Body.Close()
				}
			}()
			<-under
			tt.end(leave, stop)
			returned(t, served)
			if did != tt.want {
				t.Errorf("the call %s, want %s", did, tt.want)
			}
		})
	}
}
