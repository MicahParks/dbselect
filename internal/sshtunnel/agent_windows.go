package sshtunnel

import (
	"net"
	"os"
	"path/filepath"

	"github.com/Microsoft/go-winio"
)

// defaultAgent is the pipe Windows' OpenSSH agent and 1Password's listen on, neither setting SSH_AUTH_SOCK.
const defaultAgent = `\\.\pipe\openssh-ssh-agent`

// systemConfigPath is Windows OpenSSH's system-wide SSH client configuration file.
func systemConfigPath() string {
	return filepath.Join(os.Getenv("ProgramData"), "ssh", "ssh_config")
}

func dialAgent(socket string) (net.Conn, error) {
	if name, ok := pipeName(socket); ok {
		return winio.DialPipe(name, nil)
	}
	return net.Dial("unix", socket)
}
