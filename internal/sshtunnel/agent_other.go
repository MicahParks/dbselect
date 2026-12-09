//go:build !windows

package sshtunnel

import "net"

// defaultAgent is none: an agent on Linux and macOS is named by SSH_AUTH_SOCK.
const defaultAgent = ""

// systemConfigPath is the system-wide SSH client configuration file.
func systemConfigPath() string {
	return "/etc/ssh/ssh_config"
}

func dialAgent(socket string) (net.Conn, error) {
	return net.Dial("unix", socket)
}
