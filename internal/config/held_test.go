package config

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// savesIn names the config file that this test's own processes save connections to, and savesAs each of them.
const (
	savesIn = "DBSELECT_TEST_SAVES_IN"
	savesAs = "DBSELECT_TEST_SAVES_AS"
)

const savesEach = 20

func named(name string) func(*Config) error {
	return func(c *Config) error {
		c.Connections = append(c.Connections, Connection{Name: name, URL: "postgres://localhost/" + name})
		return nil
	}
}

// saver is a process of its own that runs this test with the file to save to.
func saver(t *testing.T, path, as string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), savesIn+"="+path, savesAs+"="+as)
	said := &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = said, said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return cmd, said
}

func TestProcessesSaveAtOnce(t *testing.T) {
	if path := os.Getenv(savesIn); path != "" {
		s, err := Open(path, "1.3.0")
		if err != nil {
			t.Fatal(err)
		}
		for i := range savesEach {
			if _, err := s.Update(named(fmt.Sprintf("%s-%d", os.Getenv(savesAs), i))); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"version": "1.2.0"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const processes = 4
	type process struct {
		cmd  *exec.Cmd
		said *bytes.Buffer
	}
	var all []process
	for i := range processes {
		cmd, said := saver(t, path, fmt.Sprint("p", i))
		all = append(all, process{cmd, said})
	}
	for _, p := range all {
		if err := p.cmd.Wait(); err != nil {
			t.Errorf("%v: %s", err, p.said)
		}
	}
	s, err := Open(path, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if kept := len(s.Config().Connections); kept != processes*savesEach {
		t.Errorf("%d of %d saved connections are in the file", kept, processes*savesEach)
	}
}

// TestSaveOverAnother saves while a process that holds nothing, an earlier version or an editor, writes the file.
func TestSaveOverAnother(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]string{"a file": `{"version": "1.3.0"}`, "no file yet": ""} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if file != "" {
				if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			s, other := New(path, Default()), New(path, Default())
			times := 0
			cfg, err := s.Update(func(c *Config) error {
				if times++; times == 1 {
					next := *c
					next.Connections = []Connection{{Name: "theirs", URL: "postgres://localhost/theirs"}}
					if err := other.write(next, nil); err != nil {
						return err
					}
				}
				return named("ours")(c)
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, theirs := cfg.Connection("theirs"); !theirs || len(cfg.Connections) != 2 {
				t.Errorf("the config holds %d connections, the other's: %t", len(cfg.Connections), theirs)
			}
			if kept := readFile(t, path); !strings.Contains(kept, "theirs") || !strings.Contains(kept, "ours") {
				t.Errorf("the file is %s", kept)
			}
		})
	}
}

// TestLockLeftBehind saves beside a lock that no save will end: each goes on, and waits no longer than it says.
func TestLockLeftBehind(t *testing.T) {
	if path := os.Getenv(savesIn); path != "" {
		New(path, Default()).hold()
		fmt.Println("held")
		time.Sleep(time.Minute)
	}
	t.Parallel()
	for name, test := range map[string]struct {
		leave  func(t *testing.T, path, lock string)
		within time.Duration
	}{
		"a process that was killed": {within: heldFor / 2, leave: func(t *testing.T, path, _ string) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestLockLeftBehind$")
			cmd.Env = append(os.Environ(), savesIn+"="+path)
			said, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			if line, err := bufio.NewReader(said).ReadString('\n'); err != nil || line != "held\n" {
				t.Errorf("the other process says %q, %v", line, err)
			}
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}},
		"a process that keeps it": {within: heldFor + time.Second, leave: func(t *testing.T, path, _ string) {
			t.Cleanup(New(path, Default()).hold())
		}},
		"a folder that takes no lock": {within: heldFor / 2, leave: func(t *testing.T, _, lock string) {
			if err := os.Mkdir(lock, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "config.json")
			test.leave(t, path, filepath.Join(filepath.Dir(path), ".config.json.lock"))
			began := time.Now()
			if _, err := New(path, Default()).Update(named("ours")); err != nil {
				t.Fatal(err)
			}
			if took := time.Since(began); took > test.within {
				t.Errorf("it took %s", took)
			}
			if kept := readFile(t, path); !strings.Contains(kept, "ours") {
				t.Errorf("the file is %s", kept)
			}
		})
	}
}
