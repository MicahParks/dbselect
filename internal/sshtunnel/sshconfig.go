package sshtunnel

import (
	"cmp"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/kevinburke/ssh_config"
)

// maxHops is the most SSH servers a route may pass through, the database's own included: a ProxyJump that names
// itself, or two that name each other, end here.
const maxHops = 8

// Params describe an SSH server to tunnel a database connection through.
type Params struct {
	// Host is a host name, IP, or a Host alias defined in an SSH client
	// configuration file.
	Host string
	// Port is the SSH server port. Zero defers to the alias, then 22.
	Port uint32
	// User is the SSH login user. Empty defers to the alias, then the user
	// running this process.
	User string
	// Jump is the hops before Host, first first, each [user@]host[:port] or a Host alias, as ssh -J takes them;
	// empty takes Host's ProxyJump or ProxyCommand.
	Jump []string
	// Key signs every hop in with a private key alone, in place of the agent.
	Key *Key
	// Password signs every hop in with a password alone, in place of the agent. At most one of Key and Password.
	Password *Password
}

// Key is a private key file and the passphrase it is encrypted with, empty for one that is not.
type Key struct {
	Path       string
	Passphrase string
}

// Password is what every hop signs in with by the password method and keyboard-interactive.
type Password struct {
	Secret string
}

// Target is one hop of a route after SSH client configuration lookup, with every value resolved to what a login
// to it will actually use.
type Target struct {
	// Alias is the name the user asked for, kept for error messages.
	Alias string
	// Addr is the "host:port" the SSH connection is made to.
	Addr string
	// User is the SSH login user.
	User string
	// ProxyCommand is run in place of a TCP dial to Addr, its standard input and output the transport. Only a
	// route's first hop has one.
	ProxyCommand []string
	// KnownHostsFiles are the known_hosts files to verify against, most
	// significant first.
	KnownHostsFiles []string
	// Key, when set, is the one key offered; AgentSocket and IdentityFiles are then empty.
	Key *Key
	// Password, when set, is the one sign-in offered; AgentSocket and IdentityFiles are then empty.
	Password *Password
	// AgentSocket is the agent whose keys are offered first; empty is none.
	AgentSocket string
	// IdentityFiles are the key files offered after the agent's keys, each only when it needs no passphrase.
	IdentityFiles []string
}

// resolver reads SSH client configuration for host lookups. A zero resolver
// answers every lookup with the empty string, which makes Resolve fall back to
// its defaults.
type resolver struct {
	files []*ssh_config.Config
	// key, password, and agent are the sign-in every hop of the route shares.
	key      *Key
	password *Password
	agent    string
}

// userConfigPath is the current user's SSH client configuration file.
func userConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

// newResolver reads the given SSH client configuration files in order.
// Missing files are skipped; unreadable or malformed ones are an error.
func newResolver(paths ...string) (*resolver, error) {
	r := new(resolver)
	for _, path := range paths {
		if path == "" {
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("failed to open ssh config %q: %w", path, err)
		}
		cfg, err := ssh_config.Decode(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("failed to parse ssh config %q: %w", path, err)
		}
		r.files = append(r.files, cfg)
	}
	return r, nil
}

// get returns the first value for key among the configuration files matching
// alias, or the empty string when no file sets it.
func (r *resolver) get(alias, key string) string {
	if r == nil {
		return ""
	}
	for _, cfg := range r.files {
		value, err := cfg.Get(alias, key)
		if err == nil && value != "" {
			return value
		}
	}
	return ""
}

// getAll returns every value for key among the configuration files matching alias, in order.
func (r *resolver) getAll(alias, key string) []string {
	var values []string
	for _, cfg := range r.files {
		all, err := cfg.GetAll(alias, key)
		if err != nil {
			continue
		}
		for _, value := range all {
			if value != "" {
				values = append(values, value)
			}
		}
	}
	return values
}

// set reports a ProxyJump or ProxyCommand value that names something, not none.
func set(value string) bool {
	return value != "" && !strings.EqualFold(value, "none")
}

// Resolve applies SSH client configuration to params, filling in anything the caller left unset: the route of
// hops, first first, the last the SSH server the database is dialed from. Each host is looked up as a Host alias;
// when no file matches it, it is used verbatim.
func Resolve(params Params) ([]Target, error) {
	return resolveWith(params, userConfigPath(), systemConfigPath())
}

// resolveWith is Resolve against an explicit set of configuration files, for
// tests.
func resolveWith(params Params, configPaths ...string) ([]Target, error) {
	if params.Host == "" {
		return nil, errors.New("an ssh host is required")
	}
	r, err := newResolver(configPaths...)
	if err != nil {
		return nil, err
	}
	switch {
	case params.Key != nil && params.Password != nil:
		return nil, errors.New("an ssh tunnel signs in with a key file or a password, not both")
	case params.Key != nil:
		if params.Key.Path == "" {
			return nil, errors.New("an ssh key file's path is required")
		}
		r.key = params.Key
	case params.Password != nil:
		r.password = params.Password
	default:
		r.agent = agentSocket(r.get(params.Host, "IdentityAgent"))
	}
	return r.reach(hop{alias: params.Host, port: params.Port, user: params.User}, params.Jump, 1)
}

// hop is a host as it was asked for, before configuration lookup: an alias, and a port and user that override
// the alias's when set.
type hop struct {
	alias string
	port  uint32
	user  string
}

// parseHop reads a jump host as ssh -J and ProxyJump write one: [user@]host[:port], or the same as an ssh:// URL.
func parseHop(spec string) (hop, error) {
	value := strings.TrimSpace(spec)
	value = strings.TrimPrefix(value, "ssh://")
	var h hop
	if at := strings.LastIndex(value, "@"); at >= 0 {
		h.user, value = value[:at], value[at+1:]
	}
	host := value
	if strings.HasPrefix(value, "[") || strings.Count(value, ":") == 1 {
		if splitHost, port, err := net.SplitHostPort(value); err == nil {
			parsed, err := strconv.ParseUint(port, 10, 16)
			if err != nil || parsed == 0 {
				return hop{}, fmt.Errorf("failed to parse the port of jump host %q", spec)
			}
			host, h.port = splitHost, uint32(parsed)
		} else {
			host = strings.Trim(value, "[]")
		}
	}
	if host == "" {
		return hop{}, fmt.Errorf("jump host %q names no host", spec)
	}
	h.alias = host
	return h, nil
}

// reach is the route that ends at h: through jump when given, else through h's own ProxyJump, else by h's own
// ProxyCommand, else straight to it. The first hop of a jump list is reached as its own configuration says; the
// others through the hop before them, as ssh -J reaches them.
func (r *resolver) reach(h hop, jump []string, depth int) ([]Target, error) {
	if depth > maxHops {
		return nil, fmt.Errorf("the ssh route to %q passes through more than %d hosts, or its ProxyJump names a loop", h.alias, maxHops)
	}
	target, err := r.target(h)
	if err != nil {
		return nil, err
	}
	if len(jump) == 0 {
		if value := r.get(h.alias, "ProxyJump"); set(value) {
			jump = strings.Split(value, ",")
		} else if value := r.get(h.alias, "ProxyCommand"); set(value) {
			command, err := proxyCommand(value, target, h.alias)
			if err != nil {
				return nil, err
			}
			target.ProxyCommand = command
			return []Target{target}, nil
		}
	}
	if len(jump) == 0 {
		return []Target{target}, nil
	}
	first, err := parseHop(jump[0])
	if err != nil {
		return nil, err
	}
	route, err := r.reach(first, nil, depth+1)
	if err != nil {
		return nil, err
	}
	for _, spec := range jump[1:] {
		next, err := parseHop(spec)
		if err != nil {
			return nil, err
		}
		t, err := r.target(next)
		if err != nil {
			return nil, err
		}
		route = append(route, t)
	}
	route = append(route, target)
	if len(route) > maxHops {
		return nil, fmt.Errorf("the ssh route to %q passes through more than %d hosts, or its ProxyJump names a loop", h.alias, maxHops)
	}
	return route, nil
}

// target resolves one hop's address, user, known_hosts files, and sign-in.
func (r *resolver) target(h hop) (Target, error) {
	alias := h.alias
	host := r.get(alias, "HostName")
	if host == "" {
		host = alias
	}

	port := h.port
	if port == 0 {
		if value := r.get(alias, "Port"); value != "" {
			parsed, err := strconv.ParseUint(value, 10, 16)
			if err != nil {
				return Target{}, fmt.Errorf("failed to parse Port for ssh host %q: %w", alias, err)
			}
			port = uint32(parsed)
		}
	}
	if port == 0 {
		port = 22
	}

	user := h.user
	if user == "" {
		user = r.get(alias, "User")
	}
	if user == "" {
		user = localUser()
	}
	if user == "" {
		return Target{}, fmt.Errorf("no ssh user for host %q and none could be determined from the environment", alias)
	}

	t := Target{
		Alias:           alias,
		Addr:            net.JoinHostPort(host, strconv.FormatUint(uint64(port), 10)),
		User:            user,
		KnownHostsFiles: knownHostsFiles(r.get(alias, "UserKnownHostsFile")),
		Key:             r.key,
		Password:        r.password,
	}
	if r.key != nil || r.password != nil {
		return t, nil
	}
	t.AgentSocket = r.agent
	files, err := r.identityFiles(alias, tokens{host: host, port: port, user: user, alias: alias})
	if err != nil {
		return Target{}, err
	}
	t.IdentityFiles = files
	return t, nil
}

// identityFiles are the key files ssh would offer for alias: its IdentityFile values, else ssh's defaults.
func (r *resolver) identityFiles(alias string, tk tokens) ([]string, error) {
	values := r.getAll(alias, "IdentityFile")
	if len(values) == 0 {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, nil
		}
		var files []string
		for _, name := range defaultIdentityFiles {
			files = append(files, filepath.Join(home, ".ssh", name))
		}
		return files, nil
	}
	var files []string
	for _, value := range values {
		value = strings.Trim(value, `"`)
		if strings.EqualFold(value, "none") {
			continue
		}
		expanded, err := tk.expand(value)
		if err != nil {
			return nil, fmt.Errorf("failed to read IdentityFile %q of ssh host %q: %w", value, alias, err)
		}
		files = append(files, expandHome(expanded))
	}
	return files, nil
}

// defaultIdentityFiles are the key files ssh tries when no IdentityFile is set, those it can sign with unaided.
var defaultIdentityFiles = []string{"id_rsa", "id_ecdsa", "id_ed25519"}

// localUser is the account running this process.
func localUser() string {
	return cmp.Or(os.Getenv("USER"), os.Getenv("USERNAME"))
}

// expandHome replaces a leading ~ with the current user's home directory.
func expandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~"))
}
