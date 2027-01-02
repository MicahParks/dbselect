package config

import (
	"context"
	"errors"
	"fmt"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/secret"
)

// PasswordStoreKeyring is the passwordStore of an entry whose secret the keyring keeps, under the entry's name:
// its password, or its whole URL when it has one. Without the key the secret is in the file.
const PasswordStoreKeyring = "keyring"

// SecretError is why an entry's secret could not be read from the keyring or from its command, or saved to the
// keyring, in words for the customer.
type SecretError struct {
	Name string
	// AILogin marks the secret of the entry's AI login.
	AILogin bool
	// SSH names the secret of the entry's SSH tunnel it is, "SSH key passphrase" or "SSH password"; empty is
	// another.
	SSH string
	// Saving marks a secret on its way to the keyring.
	Saving bool
	// Command marks a secret its password command was to print.
	Command bool
	Err     error
}

func (e *SecretError) Error() string {
	of := fmt.Sprintf("%q", e.Name)
	what := "password"
	switch {
	case e.AILogin:
		of = "the AI login of " + of
	case e.SSH != "":
		what = e.SSH
	}
	switch {
	case e.Command:
		return fmt.Sprintf("the %s of %s was not read from its command: %v", what, of, e.Err)
	case e.Saving:
		return fmt.Sprintf("the %s of %s was not saved to the system keyring: %v", what, of, e.Err)
	case errors.Is(e.Err, secret.ErrNotFound):
		return fmt.Sprintf("the system keyring has no %s for %s: edit the connection and enter it again", what, of)
	}
	return fmt.Sprintf("the %s of %s was not read from the system keyring: %v", what, of, e.Err)
}

// NotSaved is err, which kept the secret the keyring files under name from being saved.
func NotSaved(name string, err error) *SecretError {
	owner := secret.Owner(name)
	e := &SecretError{Name: owner, AILogin: name == secret.AILogin(owner), Saving: true, Err: err}
	switch name {
	case secret.SSHPassphrase(owner):
		e.SSH = sshSecret{}.what()
	case secret.SSHPassword(owner):
		e.SSH = sshSecret{password: true}.what()
	}
	return e
}

func (e *SecretError) Unwrap() error {
	return e.Err
}

var (
	errOtherURL   = errors.New("the URL it holds is not this connection's. Edit the connection and enter its URL again")
	errPrintedURL = errors.New("the URL it printed is not this connection's: with its password taken out, it must be the URL the connection is saved with")
)

// inFile reports a secret the entry itself carries: a password, or a URL that holds one.
func (c Connection) inFile() bool {
	if c.Password != "" {
		return true
	}
	if c.URL == "" {
		return false
	}
	redacted, err := engine.RedactURL(c.URL)
	return err != nil || redacted != c.URL
}

// Stashed splits an entry bound for the keyring, its own secret, its AI login's, or its SSH tunnel's: the entry as
// the file keeps it, and each secret the keyring keeps, by its name there. A secret bound for the file, and a store
// with no secret to keep, is the file's as it is.
func (c Connection) Stashed() (Connection, map[string]string, error) {
	puts := map[string]string{}
	if s, ok := c.sshSecret(); ok && s.keyring() {
		if s.value == "" {
			s.store = ""
		} else {
			puts[s.name(c.Name)] = s.value
			s.value = ""
		}
		c = c.withSSHSecret(s)
	}
	if l := c.MCPLogin; l != nil && l.PasswordStore == PasswordStoreKeyring {
		login := *l
		if login.Password == "" {
			login.PasswordStore = ""
		} else {
			puts[secret.AILogin(c.Name)] = login.Password
			login.Password = ""
		}
		c.MCPLogin = &login
	}
	if c.PasswordStore != PasswordStoreKeyring {
		return c, puts, nil
	}
	if !c.inFile() {
		c.PasswordStore = ""
		return c, puts, nil
	}
	if c.URL == "" {
		puts[c.Name] = c.Password
		c.Password = ""
		return c, puts, nil
	}
	redacted, err := engine.RedactURL(c.URL)
	if err != nil {
		return Connection{}, nil, err
	}
	puts[c.Name] = c.URL
	c.URL = redacted
	return c, puts, nil
}

// ToKeyring is the entry with each secret it keeps in the file bound for the keyring: its own, its AI login's,
// and its SSH tunnel's. A command stays where it is.
func (c Connection) ToKeyring() Connection {
	if c.PasswordStore == "" && c.PasswordCommand == nil {
		c.PasswordStore = PasswordStoreKeyring
	}
	if s, ok := c.sshSecret(); ok && s.store == "" && s.command == nil {
		s.store = PasswordStoreKeyring
		c = c.withSSHSecret(s)
	}
	if l := c.MCPLogin; l != nil && l.PasswordStore == "" && l.PasswordCommand == nil {
		login := *l
		login.PasswordStore = PasswordStoreKeyring
		c.MCPLogin = &login
	}
	return c
}

// Outgrown is the names in the keyring that old kept a secret under and entry, which replaces it, does not: a
// rename, or a secret moved out of the keyring. Deleting old is an entry with no name.
func Outgrown(old, entry Connection) []string {
	var names []string
	if old.PasswordStore == PasswordStoreKeyring && (old.Name != entry.Name || entry.PasswordStore != PasswordStoreKeyring) {
		names = append(names, old.Name)
	}
	if old.MCPLogin.keyring() && (old.Name != entry.Name || !entry.MCPLogin.keyring()) {
		names = append(names, secret.AILogin(old.Name))
	}
	if s, ok := old.sshSecret(); ok && s.keyring() && s.name(old.Name) != entry.sshKeyringName() {
		names = append(names, s.name(old.Name))
	}
	return names
}

func (l *Login) keyring() bool {
	return l != nil && l.PasswordStore == PasswordStoreKeyring
}

// sshSecret is the secret an entry's SSH tunnel signs in with, its key file's passphrase or its password, as a
// secret is kept: in the file as value, in the keyring by store, or printed by command.
type sshSecret struct {
	value   string
	store   string
	command []string
	// password marks the tunnel's password, else its key file's passphrase.
	password bool
}

func (s sshSecret) keyring() bool {
	return s.store == PasswordStoreKeyring
}

// name is what the keyring keeps it under for the entry called owner.
func (s sshSecret) name(owner string) string {
	if s.password {
		return secret.SSHPassword(owner)
	}
	return secret.SSHPassphrase(owner)
}

// what is the secret as a SecretError words it.
func (s sshSecret) what() string {
	if s.password {
		return "SSH password"
	}
	return "SSH key passphrase"
}

// sshSecret is the secret the entry's SSH tunnel signs in with; ok is false with no key file and no password.
func (c Connection) sshSecret() (sshSecret, bool) {
	switch {
	case c.SSH == nil:
	case c.SSH.Password != nil:
		p := c.SSH.Password
		return sshSecret{value: p.Password, store: p.PasswordStore, command: p.PasswordCommand, password: true}, true
	case c.SSH.KeyFile != nil:
		k := c.SSH.KeyFile
		return sshSecret{value: k.Passphrase, store: k.PassphraseStore, command: k.PassphraseCommand}, true
	}
	return sshSecret{}, false
}

// sshKeyringName is the name the keyring keeps the entry's SSH tunnel's secret under, empty where it keeps none.
func (c Connection) sshKeyringName() string {
	if s, ok := c.sshSecret(); ok && s.keyring() {
		return s.name(c.Name)
	}
	return ""
}

// withSSHSecret is the entry with s as its SSH tunnel's secret, its SSH settings copied so the caller's entry keeps
// its own.
func (c Connection) withSSHSecret(s sshSecret) Connection {
	tunnel := *c.SSH
	if s.password {
		tunnel.Password = &SSHPassword{Password: s.value, PasswordStore: s.store, PasswordCommand: s.command}
	} else {
		key := *tunnel.KeyFile
		key.Passphrase, key.PassphraseStore, key.PassphraseCommand = s.value, s.store, s.command
		tunnel.KeyFile = &key
	}
	c.SSH = &tunnel
	return c
}

// sshSigned is the entry carrying its SSH tunnel's secret: the keyring's, or, with run, its command's output,
// which runs until ctx ends. Without run a command is left as written.
func (c Connection) sshSigned(ctx context.Context, secrets secret.Store, run bool) (Connection, error) {
	s, ok := c.sshSecret()
	var value string
	var err error
	switch {
	case ok && s.keyring():
		if value, err = secrets.Get(ctx, s.name(c.Name)); err != nil {
			return Connection{}, &SecretError{Name: c.Name, SSH: s.what(), Err: err}
		}
	case ok && run && len(s.command) > 0:
		if value, err = secret.Command(ctx, s.command); err != nil {
			return Connection{}, &SecretError{Name: c.Name, SSH: s.what(), Command: true, Err: err}
		}
	default:
		return c, nil
	}
	s.value = value
	return c.withSSHSecret(s), nil
}

// Kept is the entry carrying the secrets dbSelect keeps for it, its AI login, and its SSH tunnel, in the file or in
// the keyring, as a form edits it and an export with secrets writes it. A command is left as written and is not
// run.
func (c Connection) Kept(ctx context.Context, secrets secret.Store) (Connection, error) {
	c, err := c.sshSigned(ctx, secrets, false)
	if err != nil {
		return Connection{}, err
	}
	if c.MCPLogin.keyring() {
		value, err := secrets.Get(ctx, secret.AILogin(c.Name))
		if err != nil {
			return Connection{}, &SecretError{Name: c.Name, AILogin: true, Err: err}
		}
		login := *c.MCPLogin
		login.Password = value
		c.MCPLogin = &login
	}
	return c.kept(ctx, secrets)
}

// kept is the entry carrying its own secret, the AI login's left as the file has it.
func (c Connection) kept(ctx context.Context, secrets secret.Store) (Connection, error) {
	if c.PasswordStore != PasswordStoreKeyring {
		return c, nil
	}
	value, err := secrets.Get(ctx, c.secretName())
	if err != nil {
		return Connection{}, &SecretError{Name: c.Name, AILogin: c.aiLogin, Err: err}
	}
	return c.carrying(value, &SecretError{Name: c.Name, AILogin: c.aiLogin, Err: errOtherURL})
}

// secretName is the name the keyring keeps the entry's own secret under.
func (c Connection) secretName() string {
	if c.aiLogin {
		return secret.AILogin(c.Name)
	}
	return c.Name
}

// ForAI is the entry as an AI client's calls open it: signed in by its AI login, where it has one, in place of
// its own sign-in, Kerberos and a DynamoDB profile included.
func (c Connection) ForAI() Connection {
	l := c.MCPLogin
	if l == nil {
		return c
	}
	c.Username, c.Password, c.PasswordStore, c.PasswordCommand = l.Username, l.Password, l.PasswordStore, l.PasswordCommand
	c.Kerberos = nil
	if c.AWS != nil {
		aws := *c.AWS
		aws.Profile = ""
		c.AWS = &aws
	}
	c.MCPLogin = nil
	c.aiLogin = true
	return c
}

// Resolved is the entry carrying its own secret and its SSH tunnel's, as a driver opens it: the one dbSelect keeps,
// or the first line its command prints, which runs until ctx ends.
func (c Connection) Resolved(ctx context.Context, secrets secret.Store) (Connection, error) {
	c, err := c.sshSigned(ctx, secrets, true)
	if err != nil {
		return Connection{}, err
	}
	if len(c.PasswordCommand) == 0 {
		return c.kept(ctx, secrets)
	}
	value, err := secret.Command(ctx, c.PasswordCommand)
	if err != nil {
		return Connection{}, &SecretError{Name: c.Name, AILogin: c.aiLogin, Command: true, Err: err}
	}
	return c.carrying(value, &SecretError{Name: c.Name, AILogin: c.aiLogin, Command: true, Err: errPrintedURL})
}

// AsksSecret reports a secret of the entry's own, or its SSH tunnel's, that Resolved asks the keyring or a command
// for: either may ask the customer.
func (c Connection) AsksSecret() bool {
	asks := func(store string, command []string) bool { return store == PasswordStoreKeyring || len(command) > 0 }
	if asks(c.PasswordStore, c.PasswordCommand) {
		return true
	}
	if c.SSH == nil {
		return false
	}
	key, password := c.SSH.KeyFile, c.SSH.Password
	return key != nil && asks(key.PassphraseStore, key.PassphraseCommand) ||
		password != nil && asks(password.PasswordStore, password.PasswordCommand)
}

// carrying is the entry with value as its secret: its password, or its whole URL, which redacted must be the
// URL the file keeps, or other is why not.
func (c Connection) carrying(value string, other *SecretError) (Connection, error) {
	if c.URL == "" {
		c.Password = value
		return c, nil
	}
	if !keptAs(value, c.URL) {
		return Connection{}, other
	}
	c.URL = value
	return c, nil
}

// keptAs reports whether the file keeps whole, a URL with its secrets, as kept. Before 1.3.0 a MongoDB URL's
// parameters joined by ; were left out beside another secret, and the entry still has it so.
func keptAs(whole, kept string) bool {
	if redacted, err := engine.RedactURL(whole); err != nil || redacted == kept {
		return err == nil
	}
	earlier, err := engine.RedactURLAsEarlier(whole)
	if err != nil {
		return false
	}
	earlier, err = engine.RedactURL(earlier)
	return err == nil && earlier == kept
}

// FilePasswords counts the secrets in the file: the saved connections' own, their AI logins', and their SSH
// tunnels', a key's passphrase or a password.
func (c Config) FilePasswords() int {
	n := 0
	for _, conn := range c.Connections {
		if conn.inFile() {
			n++
		}
		if conn.MCPLogin != nil && conn.MCPLogin.Password != "" {
			n++
		}
		if s, ok := conn.sshSecret(); ok && s.value != "" {
			n++
		}
	}
	return n
}
