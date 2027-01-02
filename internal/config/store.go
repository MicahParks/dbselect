package config

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Store is the config file's one reader and writer, and the config the server runs on.
type Store struct {
	path string
	// build is this build's version, empty in a build that carries none, which reads every file and leaves its
	// version as it is.
	build   string
	started Config

	// waiting is a wait for the file's lock that no save stands behind any more.
	waiting atomic.Bool

	mu       sync.Mutex
	cfg      Config
	watchers []func(Config)
}

// Open reads the file named by explicitPath, else by EnvPath, else DefaultPath, for build, this build's version. A
// file named by the first two must exist; the default path may be absent, and is then written by the first Update.
// A file a later dbSelect used is refused: only a later build knows what its keys mean.
func Open(explicitPath, build string) (*Store, error) {
	path, required := explicitPath, true
	if path == "" {
		path = os.Getenv(EnvPath)
	}
	if path == "" {
		path, required = DefaultPath(), false
	}
	if path == "" {
		return opened("", build, Default()), nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if !required && errors.Is(err, os.ErrNotExist) {
			return opened(path, build, Default()), nil
		}
		return nil, fmt.Errorf("failed to read config file %q: %w", path, err)
	}
	if v := laterThan(data, build); v != "" {
		return nil, &LaterError{Version: v, Build: build, Path: path, Previous: previousFor(path, build)}
	}
	cfg, err := parse(data)
	if err != nil {
		return nil, fmt.Errorf("invalid config file %q: %w", path, err)
	}
	return opened(path, build, cfg), nil
}

func opened(path, build string, cfg Config) *Store {
	s := New(path, stamped(cfg, build))
	s.build = build
	return s
}

// stamped is cfg as build uses it, which is never a later one's.
func stamped(cfg Config, build string) Config {
	if build != "" {
		cfg.Version = build
	}
	return cfg
}

// New is a Store that starts on cfg and writes path.
func New(path string, cfg Config) *Store {
	return &Store{path: path, started: cfg, cfg: cfg}
}

// Path is the config file, empty when the machine gives it no place.
func (s *Store) Path() string {
	return s.path
}

// Started is the config the app started on, which its start-only settings still follow.
func (s *Store) Started() Config {
	return s.started
}

// Config is the config now. Its Connections, Charts, Dashboards, SavedQueries, Snippets, SnippetsOff, DatabaseLists, and ToolPaths belong to the Store:
// copy before changing one.
func (s *Store) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

// RestartRequired reports a saved setting the running server has not taken up.
func (s *Store) RestartRequired() bool {
	return s.Config().startOnly() != s.started.startOnly()
}

func (s *Store) GroupOrWorldReadable() bool {
	info, err := os.Stat(s.path)
	return err == nil && info.Mode().Perm()&0o077 != 0
}

// Update changes the config and writes the file. It reads the file again first, so a change made by hand since is
// kept, and a file that no longer parses is an error rather than overwritten. change is called again where the file
// changed meanwhile. An error from change is returned as it is; a config the rules refuse is ErrInvalid. The MCP server
// turned on gets its token here.
func (s *Store) Update(change func(*Config) error) (Config, error) {
	next, watchers, err := s.update(change)
	if err != nil {
		return Config{}, err
	}
	for _, watch := range watchers {
		watch(next)
	}
	return next, nil
}

// Stamp writes this build's version into the file when it names an earlier one or none, at the app's start, so an
// earlier build refuses the file from then on. A file not yet written takes it at the first save.
func (s *Store) Stamp() error {
	if s.build == "" || s.path == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the config file: %w", err)
	}
	if fileVersion(data) == s.build {
		return nil
	}
	_, err = s.Update(func(*Config) error { return nil })
	return err
}

// Watch calls f with the config after each save, outside the Store's lock.
func (s *Store) Watch(f func(Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.watchers = append(s.watchers, f)
}

func (s *Store) update(change func(*Config) error) (Config, []func(Config), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.path == "" {
		return Config{}, nil, errors.New("there is no config file to write: set " + EnvPath)
	}
	began := time.Now()
	defer s.hold()()
	for {
		next, err := s.changed(change, time.Since(began) < heldFor)
		if errors.Is(err, errMoved) {
			continue
		}
		if err != nil {
			return Config{}, nil, err
		}
		s.cfg = next
		return next, slices.Clone(s.watchers), nil
	}
}

// changed writes the file as change has it, and returns the config it then holds. It is errMoved where careful and the
// file is not the one that was read by then.
func (s *Store) changed(change func(*Config) error, careful bool) (Config, error) {
	data, err := fileAt(s.path)
	if err != nil {
		return Config{}, fmt.Errorf("read the config file: %w", err)
	}
	old, err := s.read(data)
	if err != nil {
		return Config{}, err
	}
	next := stamped(old, s.build)
	next.Connections = slices.Clone(old.Connections)
	next.Charts = slices.Clone(old.Charts)
	next.Dashboards = slices.Clone(old.Dashboards)
	next.SavedQueries = slices.Clone(old.SavedQueries)
	next.DatabaseLists = slices.Clone(old.DatabaseLists)
	next.Snippets = slices.Clone(old.Snippets)
	next.SnippetsOff = slices.Clone(old.SnippetsOff)
	next.ToolPaths = maps.Clone(old.ToolPaths)
	if err := change(&next); err != nil {
		return Config{}, err
	}
	if next.MCPEnabled && next.MCPToken == "" {
		next.MCPToken = NewMCPToken()
	}
	if err := next.validate(); err != nil {
		return Config{}, Invalid(err)
	}
	if err := s.keepPrevious(); err != nil {
		return Config{}, err
	}
	still := unmoved(s.path, data)
	if !careful {
		still = nil
	}
	return next, s.write(next, still)
}

// read is the config that data is, or the one held where there is no file.
func (s *Store) read(data []byte) (Config, error) {
	if data == nil {
		return s.cfg, nil
	}
	if v := laterThan(data, s.build); v != "" {
		return Config{}, fmt.Errorf("the config file was used by dbSelect %s since this one started, and this is %s: make the change in %s or later", v, s.build, v)
	}
	cfg, err := parse(data)
	if err != nil {
		return Config{}, fmt.Errorf("the config file was changed by hand and is no longer valid: %v", err)
	}
	return cfg, nil
}

// write replaces the file in one rename, readable by its owner alone, through a link to wherever it really is. still is
// replaceFile's.
func (s *Store) write(cfg Config, still func() error) error {
	data, err := sparse(cfg)
	if err != nil {
		return err
	}
	return replaceFile(s.path, data, still)
}

// throughLinks is where path is, past any link.
func throughLinks(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

// replaceFile writes data over the file at path. still, where there is one, is asked last whether it may.
func replaceFile(path string, data []byte, still func() error) error {
	path = throughLinks(path)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create the config file's directory: %w", err)
	}
	sweepLeftovers(dir)
	tmp, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("write the config file: %w", err)
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write the config file: %w", err)
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("write the config file: %w", err)
	}
	if still != nil {
		if err := still(); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write the config file: %w", err)
	}
	return nil
}
