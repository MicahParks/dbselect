package enginetest

import (
	"log/slog"
	"testing"

	"github.com/MicahParks/dbselect/internal/sshtest"
	"github.com/MicahParks/dbselect/internal/sshtunnel"
)

// Tunnel starts an SSH server for the test and points the process's SSH settings at it (sshtest.Server.Use): the
// tunnels a driver dials through, the settings that name the server, and the server, which counts what it forwards.
func Tunnel(t *testing.T) (*sshtunnel.Tunnels, *sshtunnel.Params, *sshtest.Server) {
	t.Helper()
	server := sshtest.NewServer(t)
	host, port := server.Use(t)
	return sshtunnel.NewTunnels(slog.New(slog.DiscardHandler)), &sshtunnel.Params{Host: host, Port: port, User: "dbselect"}, server
}
