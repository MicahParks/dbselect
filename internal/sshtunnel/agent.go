package sshtunnel

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ErrNoKey reports that no key could sign in: no key file was named, the agent was unreachable or held none, and
// no IdentityFile could be read without a passphrase.
var ErrNoKey = errors.New("no ssh key to sign in with: add one to your ssh agent with ssh-add, or choose a key file")

// ErrPrompt reports a server whose keyboard-interactive sign-in asked for more than the password.
var ErrPrompt = errors.New("the ssh server asked for more than the password, such as a one-time code, which dbSelect does not answer")

// ErrKeyFile reports a key file that could not be read: missing, not a private key, or its passphrase missing or
// wrong.
var ErrKeyFile = errors.New("failed to read the ssh key file")

// agentSocket determines the agent socket to use given an IdentityAgent value
// from SSH client configuration. With neither naming one, it is the platform's
// own agent, Windows' named pipe; an empty result means none.
func agentSocket(identityAgent string) string {
	value := strings.Trim(identityAgent, `"`)
	switch {
	case strings.EqualFold(value, "none"):
		return ""
	case value == "", value == "SSH_AUTH_SOCK", value == "$SSH_AUTH_SOCK":
		if socket := os.Getenv("SSH_AUTH_SOCK"); socket != "" {
			return socket
		}
		return defaultAgent
	default:
		return expandHome(os.ExpandEnv(value))
	}
}

// pipeName reports whether socket names a Windows named pipe, as
// \\.\pipe\name or //./pipe/name, and gives it in the first form.
func pipeName(socket string) (string, bool) {
	name := strings.ReplaceAll(socket, "/", `\`)
	const prefix = `\\.\pipe\`
	if len(name) <= len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) {
		return "", false
	}
	return name, true
}

// signIn is the auth methods a target's login offers, and what to close once the login ends: a key file alone, a
// password alone, else the agent's keys and then the identity files that need no passphrase.
func signIn(t Target) ([]ssh.AuthMethod, io.Closer, error) {
	if t.Key != nil {
		signer, err := readKey(t.Key.Path, t.Key.Passphrase)
		if err != nil {
			return nil, nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nopCloser{}, nil
	}
	if t.Password != nil {
		return []ssh.AuthMethod{ssh.Password(t.Password.Secret), ssh.KeyboardInteractive(answer(t.Password.Secret))}, nopCloser{}, nil
	}

	var signers []ssh.Signer
	var why []string
	var closer io.Closer = nopCloser{}
	agentSigners, conn, err := agentKeys(t.AgentSocket)
	if err != nil {
		why = append(why, err.Error())
	} else {
		signers = append(signers, agentSigners...)
		closer = conn
	}
	var encrypted []string
	for _, path := range t.IdentityFiles {
		signer, err := readKey(path, "")
		var missing *ssh.PassphraseMissingError
		switch {
		case err == nil:
			signers = append(signers, signer)
		case errors.As(err, &missing):
			encrypted = append(encrypted, path)
		}
	}
	if len(signers) == 0 {
		if len(encrypted) > 0 {
			why = append(why, fmt.Sprintf("%s needs a passphrase, so ssh-add it or choose it as the key file", strings.Join(encrypted, ", ")))
		}
		if len(why) == 0 {
			return nil, nil, ErrNoKey
		}
		return nil, nil, fmt.Errorf("%w (%s)", ErrNoKey, strings.Join(why, "; "))
	}
	return []ssh.AuthMethod{ssh.PublicKeys(signers...)}, closer, nil
}

// answer answers keyboard-interactive with the password: each prompt of the first round that asks, its typing
// hidden, takes it, and a round of no prompts nothing. A prompt that shows its typing, or a round after the
// password was given, is ErrPrompt: a one-time code or a second factor.
func answer(password string) ssh.KeyboardInteractiveChallenge {
	given := false
	return func(_, _ string, questions []string, echos []bool) ([]string, error) {
		if len(questions) == 0 {
			return nil, nil
		}
		if given || slices.Contains(echos, true) {
			return nil, fmt.Errorf("%w (it asked %q)", ErrPrompt, strings.Join(questions, " "))
		}
		given = true
		answers := make([]string, len(questions))
		for i := range answers {
			answers[i] = password
		}
		return answers, nil
	}
}

// agentKeys connects to the agent at socket and lists the signers it holds.
func agentKeys(socket string) ([]ssh.Signer, net.Conn, error) {
	if socket == "" {
		return nil, nil, errors.New("no ssh agent is set: SSH_AUTH_SOCK is empty")
	}
	conn, err := dialAgent(socket)
	if err != nil {
		return nil, nil, fmt.Errorf("the ssh agent at %q did not answer: %w", socket, err)
	}
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		conn.Close()
		return nil, nil, fmt.Errorf("the ssh agent at %q listed no keys: %w", socket, err)
	}
	if len(signers) == 0 {
		conn.Close()
		return nil, nil, fmt.Errorf("the ssh agent at %q holds no keys", socket)
	}
	return signers, conn, nil
}

// readKey reads a private key file, decrypting it with passphrase when it is encrypted. An encrypted key read
// with no passphrase is an *ssh.PassphraseMissingError, wrapped.
func readKey(path, passphrase string) (ssh.Signer, error) {
	pem, err := os.ReadFile(expandHome(path))
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", ErrKeyFile, path, err)
	}
	signer, err := ssh.ParsePrivateKey(pem)
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		if passphrase == "" {
			return nil, fmt.Errorf("%w %q: it is encrypted, and no passphrase was given: %w", ErrKeyFile, path, err)
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase(pem, []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("%w %q: the passphrase did not decrypt it: %w", ErrKeyFile, path, err)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", ErrKeyFile, path, err)
	}
	return signer, nil
}

type nopCloser struct{}

func (nopCloser) Close() error { return nil }
