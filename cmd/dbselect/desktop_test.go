package main

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// asDesktop has the test's own program be `dbselect desktop`.
const asDesktop = "DBSELECT_TEST_DESKTOP"

func TestMain(m *testing.M) {
	if os.Getenv(asDesktop) != "" {
		os.Args = []string{"dbselect", desktopArg}
		main()
		return
	}
	os.Exit(m.Run())
}

func TestDesktopEndsCleanly(t *testing.T) {
	tests := map[string]func(app *exec.Cmd, stdin io.Closer, outputs ...io.Closer){
		"the shell is gone, its pipes with it": func(_ *exec.Cmd, stdin io.Closer, outputs ...io.Closer) {
			for _, output := range outputs {
				_ = output.Close()
			}
			_ = stdin.Close()
		},
		"the system ends it": func(app *exec.Cmd, _ io.Closer, _ ...io.Closer) {
			_ = app.Process.Signal(syscall.SIGTERM)
		},
		"its terminal closes": func(app *exec.Cmd, _ io.Closer, _ ...io.Closer) {
			_ = app.Process.Signal(syscall.SIGHUP)
		},
	}
	for name, end := range tests {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			program, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			app := exec.Command(program)
			app.Env = append(os.Environ(), asDesktop+"=1", "HOME="+home, "XDG_CONFIG_HOME="+home, "DBSELECT_CONFIG=", "DBUS_SESSION_BUS_ADDRESS=unix:path=/nonexistent")
			stdin, err := app.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			stdout, err := app.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			stderr, err := app.StderrPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := app.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = app.Process.Kill() }()
			// The client's preface, then its empty SETTINGS frame: the server answers with its own, so it serves.
			if _, err := io.WriteString(stdin, "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"+"\x00\x00\x00\x04\x00\x00\x00\x00\x00"); err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(stdout, make([]byte, 9)); err != nil {
				t.Fatal(err)
			}
			end(app, stdin, stdout, stderr)
			ended := make(chan error, 1)
			go func() { ended <- app.Wait() }()
			select {
			case err := <-ended:
				if err != nil {
					t.Errorf("it ended with %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("it did not end")
			}
		})
	}
}
