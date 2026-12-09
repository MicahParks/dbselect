package sshtunnel

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// HostKeyError reports that an SSH server's host key was not accepted. It
// carries the presented key's fingerprint so the user can compare it against
// the server and record it deliberately.
type HostKeyError struct {
	// Host is the "host:port" that was dialed.
	Host string
	// KeyType is the presented key's algorithm, e.g. "ssh-ed25519".
	KeyType string
	// Fingerprint is the presented key's SHA256 fingerprint.
	Fingerprint string
	// Files are the known_hosts files that were consulted.
	Files []string
	// Mismatch reports that the host is known but presented a different key of
	// the same type, which may mean the connection is being intercepted.
	Mismatch bool
	// Unrecorded reports that the host is known by a different key algorithm
	// only, so the presented key was never recorded rather than changed.
	Unrecorded bool
}

// Error implements error.
func (e *HostKeyError) Error() string {
	switch {
	case e.Mismatch:
		return fmt.Sprintf(
			"ssh host key for %s has changed: the server presented %s %s, "+
				"which does not match the key recorded in %s; "+
				"this may mean the connection is being intercepted, or that the server was rebuilt",
			e.Host, e.KeyType, e.Fingerprint, strings.Join(e.Files, ", "))
	case e.Unrecorded:
		return fmt.Sprintf(
			"ssh host key for %s is not in %s: the server presented %s %s, but only other key types are recorded; "+
				"record this one with: ssh-keyscan -t %s %s >> %s",
			e.Host, strings.Join(e.Files, ", "), e.KeyType, e.Fingerprint,
			e.KeyType, hostOnly(e.Host), firstOr(e.Files, "~/.ssh/known_hosts"))
	default:
		return fmt.Sprintf(
			"ssh host key for %s is not in %s: the server presented %s %s; "+
				"verify it against the server, then record it with: ssh-keyscan -H %s >> %s",
			e.Host, strings.Join(e.Files, ", "), e.KeyType, e.Fingerprint,
			hostOnly(e.Host), firstOr(e.Files, "~/.ssh/known_hosts"))
	}
}

// knownHostsFiles resolves the known_hosts files to consult given a
// UserKnownHostsFile value from SSH client configuration.
func knownHostsFiles(configValue string) []string {
	if configValue != "" {
		var files []string
		for _, field := range strings.Fields(configValue) {
			field = strings.Trim(field, `"`)
			if strings.EqualFold(field, "none") {
				continue
			}
			files = append(files, expandHome(os.ExpandEnv(field)))
		}
		if len(files) > 0 {
			return files
		}
	}
	var files []string
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"))
	}
	return append(files, "/etc/ssh/ssh_known_hosts")
}

// hostKeys is a strict host key verifier over known_hosts files.
type hostKeys struct {
	known ssh.HostKeyCallback
	files []string
}

// newHostKeys reads the given known_hosts files. Files that do not exist are skipped; at least one must remain.
func newHostKeys(files []string) (*hostKeys, error) {
	var existing []string
	for _, file := range files {
		if _, err := os.Stat(file); err == nil {
			existing = append(existing, file)
		}
	}
	if len(existing) == 0 {
		return nil, fmt.Errorf(
			"no known_hosts file to verify the ssh host key against, looked for %s; "+
				"connect once with ssh, or record the key with ssh-keyscan",
			strings.Join(files, ", "))
	}
	known, err := knownhosts.New(existing...)
	if err != nil {
		return nil, fmt.Errorf("failed to read known_hosts: %w", err)
	}
	return &hostKeys{known: known, files: existing}, nil
}

// check is the ssh.HostKeyCallback: a key known_hosts does not hold for hostname is a *HostKeyError.
func (h *hostKeys) check(hostname string, remote net.Addr, key ssh.PublicKey) error {
	err := h.known(hostname, remote, key)
	if err == nil {
		return nil
	}
	var keyErr *knownhosts.KeyError
	if !errors.As(err, &keyErr) {
		return err
	}
	hostErr := &HostKeyError{
		Host:        hostname,
		KeyType:     key.Type(),
		Fingerprint: ssh.FingerprintSHA256(key),
		Files:       h.files,
	}
	// An empty Want means the host is entirely unknown. Otherwise the host
	// is recorded, and it matters whether any recorded key uses the same
	// algorithm: if none do, the presented key was never recorded rather
	// than changed, which is not a sign of interception.
	for _, want := range keyErr.Want {
		if want.Key.Type() == key.Type() {
			hostErr.Mismatch = true
			break
		}
	}
	hostErr.Unrecorded = len(keyErr.Want) > 0 && !hostErr.Mismatch
	return hostErr
}

// algorithms are the host key algorithms a login asks hostname's server for, in ssh's order: certificates, then
// those of the keys known_hosts records for it, then the rest. A server holding several host keys then presents a
// recorded one, where the library's own order, ECDSA's first, would have it present one ssh never recorded. Nil,
// with none recorded, is the library's own.
func (h *hostKeys) algorithms(hostname string, remote net.Addr) []string {
	var keyErr *knownhosts.KeyError
	if !errors.As(h.known(hostname, remote, probeKey{}), &keyErr) || len(keyErr.Want) == 0 {
		return nil
	}
	recorded := make(map[string]bool)
	for _, want := range keyErr.Want {
		switch kind := want.Key.Type(); kind {
		case ssh.KeyAlgoRSA:
			recorded[ssh.KeyAlgoRSASHA256], recorded[ssh.KeyAlgoRSASHA512], recorded[ssh.KeyAlgoRSA] = true, true, true
		default:
			recorded[kind] = true
		}
	}
	var certificates, known, rest []string
	for _, algorithm := range slices.Concat(ssh.SupportedAlgorithms().HostKeys, ssh.InsecureAlgorithms().HostKeys) {
		switch {
		case strings.Contains(algorithm, "-cert-v01@"):
			certificates = append(certificates, algorithm)
		case recorded[algorithm]:
			known = append(known, algorithm)
		default:
			rest = append(rest, algorithm)
		}
	}
	return slices.Concat(certificates, known, rest)
}

// probeKey is a host key no known_hosts holds, so checking it lists the keys recorded for a host.
type probeKey struct{}

func (probeKey) Type() string    { return "dbselect-probe" }
func (probeKey) Marshal() []byte { return []byte("dbselect-probe") }
func (probeKey) Verify([]byte, *ssh.Signature) error {
	return errors.New("a probe key verifies nothing")
}

// hostOnly strips the port from a "host:port" address.
func hostOnly(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

// firstOr returns the first element of values, or fallback when empty.
func firstOr(values []string, fallback string) string {
	if len(values) == 0 {
		return fallback
	}
	return values[0]
}
