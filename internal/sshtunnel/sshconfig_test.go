package sshtunnel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// resolveOne resolves params to a route of one hop and returns it.
func resolveOne(params Params, configPaths ...string) (Target, error) {
	route, err := resolveWith(params, configPaths...)
	if err != nil {
		return Target{}, err
	}
	if len(route) != 1 {
		return Target{}, fmt.Errorf("route has %d hops, want 1", len(route))
	}
	return route[0], nil
}

// writeSSHConfig writes contents to a temporary SSH client config file.
func writeSSHConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("Failed to write the test ssh config: %v", err)
	}
	return path
}

func TestResolveUsesAlias(t *testing.T) {
	path := writeSSHConfig(t, `
Host bastion-prod
	HostName 10.0.0.5
	Port 2222
	User deploy
`)
	target, err := resolveOne(Params{Host: "bastion-prod"}, path)
	if err != nil {
		t.Fatalf("Failed to resolve: %v", err)
	}
	if target.Addr != "10.0.0.5:2222" {
		t.Errorf("Addr = %q, want 10.0.0.5:2222.", target.Addr)
	}
	if target.User != "deploy" {
		t.Errorf("User = %q, want deploy.", target.User)
	}
	if target.Alias != "bastion-prod" {
		t.Errorf("Alias = %q, want bastion-prod.", target.Alias)
	}
}

func TestResolveExplicitParamsWin(t *testing.T) {
	path := writeSSHConfig(t, `
Host bastion
	HostName 10.0.0.5
	Port 2222
	User deploy
`)
	target, err := resolveOne(Params{Host: "bastion", Port: 2022, User: "micah"}, path)
	if err != nil {
		t.Fatalf("Failed to resolve: %v", err)
	}
	// HostName still comes from the alias, since the caller named the alias.
	if target.Addr != "10.0.0.5:2022" {
		t.Errorf("Addr = %q, want 10.0.0.5:2022.", target.Addr)
	}
	if target.User != "micah" {
		t.Errorf("User = %q, want micah.", target.User)
	}
}

func TestResolveUnknownHostIsUsedVerbatim(t *testing.T) {
	path := writeSSHConfig(t, "Host other\n\tHostName 10.0.0.5\n")
	target, err := resolveOne(Params{Host: "bastion.example.com", User: "micah"}, path)
	if err != nil {
		t.Fatalf("Failed to resolve: %v", err)
	}
	if target.Addr != "bastion.example.com:22" {
		t.Errorf("Addr = %q, want bastion.example.com:22.", target.Addr)
	}
}

func TestResolveMissingConfigFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	target, err := resolveOne(Params{Host: "db-bastion", User: "micah"}, missing)
	if err != nil {
		t.Fatalf("Failed to resolve without a config file: %v", err)
	}
	if target.Addr != "db-bastion:22" {
		t.Errorf("Addr = %q, want db-bastion:22.", target.Addr)
	}
}

func TestResolveFirstFileWins(t *testing.T) {
	user := writeSSHConfig(t, "Host bastion\n\tPort 2222\n")
	system := writeSSHConfig(t, "Host bastion\n\tPort 2022\n\tUser fallback\n")
	target, err := resolveOne(Params{Host: "bastion"}, user, system)
	if err != nil {
		t.Fatalf("Failed to resolve: %v", err)
	}
	if target.Addr != "bastion:2222" {
		t.Errorf("Addr = %q, want the user file's bastion:2222.", target.Addr)
	}
	if target.User != "fallback" {
		t.Errorf("User = %q, want the system file's fallback.", target.User)
	}
}

func TestResolveRequiresHost(t *testing.T) {
	if _, err := resolveWith(Params{}); err == nil {
		t.Fatal("Resolved params with no host.")
	}
}

func TestResolveBadPort(t *testing.T) {
	path := writeSSHConfig(t, "Host bastion\n\tPort http\n")
	if _, err := resolveWith(Params{Host: "bastion", User: "micah"}, path); err == nil {
		t.Fatal("Resolved a host whose Port is not a number.")
	}
}

func TestAgentSocket(t *testing.T) {
	tests := map[string]struct {
		env           string
		identityAgent string
		want          string
	}{
		"unset uses the environment":          {env: "/run/agent.sock", want: "/run/agent.sock"},
		"named variable uses the environment": {env: "/run/agent.sock", identityAgent: "SSH_AUTH_SOCK", want: "/run/agent.sock"},
		"explicit path":                       {env: "/run/agent.sock", identityAgent: "/tmp/other.sock", want: "/tmp/other.sock"},
		"quoted path":                         {env: "/run/agent.sock", identityAgent: `"/tmp/other.sock"`, want: "/tmp/other.sock"},
		"a pipe":                              {identityAgent: `\\.\pipe\openssh-ssh-agent`, want: `\\.\pipe\openssh-ssh-agent`},
		"neither is the platform's agent":     {want: defaultAgent},
		"an empty variable is the platform's": {identityAgent: "SSH_AUTH_SOCK", want: defaultAgent},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Setenv("SSH_AUTH_SOCK", tc.env)
			if got := agentSocket(tc.identityAgent); got != tc.want {
				t.Errorf("Socket = %q, want %q.", got, tc.want)
			}
		})
	}
}

func TestPipeName(t *testing.T) {
	tests := map[string]struct {
		socket string
		want   string
		ok     bool
	}{
		"backslashes":      {socket: `\\.\pipe\openssh-ssh-agent`, want: `\\.\pipe\openssh-ssh-agent`, ok: true},
		"forward slashes":  {socket: "//./pipe/openssh-ssh-agent", want: `\\.\pipe\openssh-ssh-agent`, ok: true},
		"another case":     {socket: `\\.\PIPE\openssh-ssh-agent`, want: `\\.\PIPE\openssh-ssh-agent`, ok: true},
		"a Unix socket":    {socket: "/run/agent.sock"},
		"a pipe with none": {socket: `\\.\pipe\`},
		"a Windows path":   {socket: `C:\Users\me\agent.sock`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := pipeName(tc.socket)
			if got != tc.want || ok != tc.ok {
				t.Errorf("pipeName(%q) = %q, %t, want %q, %t.", tc.socket, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestAgentSocketNoneIsNone(t *testing.T) {
	if got := agentSocket("none"); got != "" {
		t.Fatalf("Socket = %q, want none.", got)
	}
}

func TestKnownHostsFilesFromConfig(t *testing.T) {
	files := knownHostsFiles("/tmp/a_known_hosts /tmp/b_known_hosts")
	want := []string{"/tmp/a_known_hosts", "/tmp/b_known_hosts"}
	if len(files) != len(want) {
		t.Fatalf("Files = %v, want %v.", files, want)
	}
	for i := range want {
		if files[i] != want[i] {
			t.Errorf("Files[%d] = %q, want %q.", i, files[i], want[i])
		}
	}
}

func TestKnownHostsFilesDefault(t *testing.T) {
	t.Setenv("HOME", "/home/example")
	files := knownHostsFiles("")
	if len(files) == 0 || files[0] != "/home/example/.ssh/known_hosts" {
		t.Fatalf("Files = %v, want the user's known_hosts first.", files)
	}
}

func TestKnownHostsFilesNoneFallsBackToDefaults(t *testing.T) {
	t.Setenv("HOME", "/home/example")
	files := knownHostsFiles("none")
	if len(files) == 0 || files[0] != "/home/example/.ssh/known_hosts" {
		t.Fatalf("Files = %v, want the defaults when the only entry is none.", files)
	}
}

func TestHostKeysNeedAFile(t *testing.T) {
	_, err := newHostKeys([]string{filepath.Join(t.TempDir(), "known_hosts")})
	if err == nil {
		t.Fatal("Built a host key callback with no known_hosts file.")
	}
	if !strings.Contains(err.Error(), "known_hosts") {
		t.Errorf("Error = %q, want it to mention known_hosts.", err)
	}
}
