//go:build unix

package hostcmd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shells are the host's /bin/sh on Debian and Ubuntu, dash, and on Fedora, bash, where this machine has them.
func shells(t *testing.T) []string {
	var found []string
	for _, sh := range []string{"dash", "bash"} {
		if path, err := exec.LookPath(sh); err == nil {
			found = append(found, path)
		}
	}
	if len(found) == 0 {
		t.Skip("neither dash nor bash is on the PATH")
	}
	return found
}

func TestSupervise(t *testing.T) {
	tests := map[string]struct {
		signal syscall.Signal
		child  string
		exit   int
		marker bool
	}{
		"a terminate reaches the group": {
			signal: syscall.SIGTERM,
			child:  `trap 'echo > "$1"; exit 0' TERM; echo > "$2"; while :; do sleep 0.1; done`,
			marker: true,
		},
		"an interrupt kills the group": {
			signal: syscall.SIGINT,
			child:  `trap '' TERM INT; echo > "$2"; sleep 30`,
			exit:   -1,
		},
	}
	for name, tc := range tests {
		for _, sh := range shells(t) {
			t.Run(name+" in "+filepath.Base(sh), func(t *testing.T) {
				dir := t.TempDir()
				marker, ready := filepath.Join(dir, "marker"), filepath.Join(dir, "ready")
				cmd := exec.Command(sh, "-c", supervise, "sh", "/bin/sh", "-c", tc.child, "child", marker, ready)
				cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				cmd.WaitDelay = time.Second
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					if _, err := os.Stat(ready); err == nil {
						break
					}
					if time.Now().After(deadline) {
						_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
						t.Fatal("The program did not start.")
					}
				}
				if err := cmd.Process.Signal(tc.signal); err != nil {
					t.Fatal(err)
				}
				done := make(chan struct{})
				go func() {
					_ = cmd.Wait()
					close(done)
				}()
				select {
				case <-done:
				case <-time.After(5 * time.Second):
					_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
					t.Fatal("The program outlived the signal.")
				}
				if code := cmd.ProcessState.ExitCode(); code != tc.exit {
					t.Errorf("The supervisor ended with %d, want %d.", code, tc.exit)
				}
				if _, err := os.Stat(marker); (err == nil) != tc.marker {
					t.Errorf("The child's trap ran: %v, want %v.", err == nil, tc.marker)
				}
				for deadline := time.Now().Add(5 * time.Second); syscall.Kill(-cmd.Process.Pid, 0) == nil; time.Sleep(50 * time.Millisecond) {
					if time.Now().After(deadline) {
						_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
						t.Fatal("The program's group outlived the signal.")
					}
				}
			})
		}
	}
}

func TestSuperviseStreams(t *testing.T) {
	for _, sh := range shells(t) {
		cmd := exec.Command(sh, "-c", supervise, "sh", "/bin/sh", "-c", `wc -c; echo complaint >&2; exit 3`)
		cmd.Stdin = strings.NewReader("twelve bytes")
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		if strings.TrimSpace(stdout.String()) != "12" || stderr.String() != "complaint\n" || cmd.ProcessState.ExitCode() != 3 {
			t.Errorf("In %s the program read %q, complained %q, and ended %d; want 12, complaint, 3.", sh, stdout.String(), stderr.String(), cmd.ProcessState.ExitCode())
		}
	}
}
