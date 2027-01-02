// Package nativetool finds a database's own command-line tools on this machine and runs them, for a dump and a
// restore: on the PATH the app was started with, then in each OS's usual install directories, or at a path the
// settings name. In a Flatpak sandbox the machine is the sandbox's host. Nothing is downloaded: a missing tool says
// how to get it.
package nativetool

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/crash"
	"github.com/MicahParks/dbselect/internal/hostcmd"
)

// tool is one of the tools a dump or a restore runs.
type tool struct {
	name string
	// versionArgs make it print its version, which may end in an error once printed: gbak's.
	versionArgs []string
	// get is how to get it, ending the sentence "… isn't installed: ".
	get string
	// verb is what it does to a server, for a version that does not fit: "can't dump".
	verb string
}

const (
	getPostgres  = "install PostgreSQL's client tools (Postgres.app or Homebrew's libpq on macOS, the postgresql-client package on Linux, the PostgreSQL installer's Command Line Tools on Windows), or name it by its full path in Settings, under Database tools"
	getMySQL     = "install MySQL's client programs (Homebrew's mysql-client on macOS, the mysql-client package on Linux, MySQL Shell's or the MySQL Server installer's on Windows), or name it by its full path in Settings, under Database tools"
	getMariaDB   = "install MariaDB's client programs (Homebrew's mariadb on macOS, the mariadb-client package on Linux, the MariaDB installer on Windows), or name it by its full path in Settings, under Database tools"
	getSQLite    = "install the sqlite3 shell (it comes with macOS; the sqlite3 package on Linux; sqlite-tools from sqlite.org on Windows), or name it by its full path in Settings, under Database tools"
	getSQLServer = "install Microsoft's SqlPackage (dotnet tool install -g microsoft.sqlpackage, or its zip from learn.microsoft.com), or name it by its full path in Settings, under Database tools"
	getOracle    = "install Oracle Instant Client's Tools package beside its Basic package, or name it by its full path in Settings, under Database tools"
	getMongoDB   = "install the MongoDB Database Tools (Homebrew's mongodb-database-tools on macOS, the mongodb-database-tools package on Linux, MongoDB's installer on Windows), or name it by its full path in Settings, under Database tools"
	getFirebird  = "install Firebird's client tools, which its server's installer carries, or name it by its full path in Settings, under Database tools"
)

var tools = []tool{
	{name: "pg_dump", versionArgs: []string{"--version"}, get: getPostgres, verb: "can't dump"},
	{name: "pg_restore", versionArgs: []string{"--version"}, get: getPostgres, verb: "can't restore to"},
	{name: "psql", versionArgs: []string{"--version"}, get: getPostgres, verb: "can't restore to"},
	{name: "mysqldump", versionArgs: []string{"--version"}, get: getMySQL, verb: "can't dump"},
	{name: "mysql", versionArgs: []string{"--version"}, get: getMySQL, verb: "can't restore to"},
	{name: "mariadb-dump", versionArgs: []string{"--version"}, get: getMariaDB, verb: "can't dump"},
	{name: "mariadb", versionArgs: []string{"--version"}, get: getMariaDB, verb: "can't restore to"},
	{name: "sqlite3", versionArgs: []string{"--version"}, get: getSQLite},
	{name: "sqlpackage", versionArgs: []string{"/version"}, get: getSQLServer},
	{name: "expdp", versionArgs: []string{"help=y"}, get: getOracle},
	{name: "impdp", versionArgs: []string{"help=y"}, get: getOracle},
	{name: "mongodump", versionArgs: []string{"--version"}, get: getMongoDB},
	{name: "mongorestore", versionArgs: []string{"--version"}, get: getMongoDB},
	{name: "gbak", versionArgs: []string{"-z"}, get: getFirebird, verb: "can't back up"},
}

// alternates serve in a tool's place: MariaDB's mysqldump and mysql, the names of its tools before 10.5.
var alternates = map[string]string{"mariadb-dump": "mysqldump", "mariadb": "mysql"}

// Names are every tool a dump or a restore may run, for the settings page.
func Names() []string {
	names := make([]string, len(tools))
	for i, t := range tools {
		names[i] = t.name
	}
	return names
}

// Known reports a tool a dump or a restore may run.
func Known(name string) bool {
	_, ok := lookup(name)
	return ok
}

func lookup(name string) (tool, bool) {
	i := slices.IndexFunc(tools, func(t tool) bool { return t.name == name })
	if i < 0 {
		return tool{}, false
	}
	return tools[i], true
}

// Found is one copy of a tool on this machine.
type Found struct {
	Name string
	Path string
	// Version is the version it reports, empty where it reports none.
	Version string
	// Overridden reports a path the settings name in place of the search.
	Overridden bool
	// Problem is why it cannot run: a path the settings name that is not a program.
	Problem string
	// Warning is what it does that the server refuses, which a run goes ahead with.
	Warning string
	// banner is the line its version is on: MariaDB's tools name MariaDB there.
	banner string
}

// Locator finds tools: at the path the settings name, else on PATH, then in the usual install directories.
type Locator struct {
	// Path is a PATH value; empty for a Flatpak sandbox's host, whose own is read.
	Path string
	// Dirs are glob patterns of the usual install directories, searched after Path.
	Dirs []string
	// Overrides name a tool by its full path in place of the search: Settings.tool_paths.
	Overrides map[string]string
	// Host is where tools are found and run: this machine, or a Flatpak sandbox's host.
	Host hostcmd.Host
	// exe is a program file's extension: Windows'.
	exe string
}

// System is the locator of this machine's tools, or, in a Flatpak sandbox, its host's: the PATH the app was
// started with, or the host session's, and this OS's usual install directories.
func System(overrides map[string]string) Locator {
	l := Locator{Dirs: usualDirs(runtime.GOOS, os.Getenv), Overrides: overrides, Host: hostcmd.Detect()}
	if !l.Host.Sandboxed() {
		l.Path = os.Getenv("PATH")
	}
	if runtime.GOOS == "windows" {
		l.exe = ".exe"
	}
	return l
}

// Find is every copy of the tool name found, each with its version, the newest first, PATH's before the usual
// directories' where two report one version. A path the settings name is the one copy. err is a failure to look.
func (l Locator) Find(ctx context.Context, name string) ([]Found, error) {
	if path := l.Overrides[name]; path != "" {
		f := Found{Name: name, Path: path, Overridden: true}
		file, problem, err := l.runnable(ctx, path)
		if err != nil {
			return nil, err
		}
		if problem != "" {
			f.Problem = fmt.Sprintf("%s's path in Settings, under Database tools, %s", name, problem)
		} else {
			f.Version, f.banner = l.version(ctx, name, file)
		}
		return []Found{f}, nil
	}
	lookups, err := l.lookups(ctx, name+l.exe)
	if err != nil {
		return nil, err
	}
	matched, err := l.Host.Files(ctx, lookups)
	if err != nil {
		return nil, err
	}
	var files []hostcmd.File
	seen := make(map[string]bool)
	for i, matches := range matched {
		if lookups[i].Glob {
			// The newest version's directory first: postgresql@17 before postgresql@16.
			slices.SortStableFunc(matches, func(a, b hostcmd.File) int {
				return compareVersions(versionIn(filepath.Dir(b.Path)), versionIn(filepath.Dir(a.Path)))
			})
		}
		for _, f := range matches {
			if !executable(f) || seen[f.Real] {
				continue
			}
			seen[f.Real] = true
			files = append(files, f)
		}
	}
	found := make([]Found, len(files))
	var wg crash.WaitGroup
	for i, file := range files {
		wg.Go(func() {
			found[i] = Found{Name: name, Path: file.Path}
			found[i].Version, found[i].banner = l.version(ctx, name, file)
		})
	}
	wg.Wait()
	slices.SortStableFunc(found, func(a, b Found) int { return compareVersions(b.Version, a.Version) })
	return found, nil
}

// lookups are where file is looked for: in each of PATH's directories, then in the usual directories.
func (l Locator) lookups(ctx context.Context, file string) ([]hostcmd.Lookup, error) {
	path := l.Path
	if path == "" && l.Host.Sandboxed() {
		var err error
		if path, err = l.Host.Getenv(ctx, "PATH"); err != nil {
			return nil, err
		}
	}
	var lookups []hostcmd.Lookup
	for _, dir := range filepath.SplitList(path) {
		if dir != "" {
			lookups = append(lookups, hostcmd.Lookup{Path: filepath.Join(dir, file)})
		}
	}
	for _, pattern := range l.Dirs {
		lookups = append(lookups, hostcmd.Lookup{Path: filepath.Join(pattern, file), Glob: true})
	}
	return lookups, nil
}

// executable reports a file that is a program to run.
func executable(f hostcmd.File) bool {
	return !f.Mode.IsDir() && (runtime.GOOS == "windows" || f.Mode&0o111 != 0)
}

// runnable is the program at path, or why it is not one to run.
func (l Locator) runnable(ctx context.Context, path string) (hostcmd.File, string, error) {
	if !filepath.IsAbs(path) {
		return hostcmd.File{}, path + ", is not a full path", nil
	}
	found, err := l.Host.Files(ctx, []hostcmd.Lookup{{Path: path}})
	if err != nil {
		return hostcmd.File{}, "", err
	}
	if len(found[0]) == 0 {
		return hostcmd.File{}, path + ", was not found", nil
	}
	f := found[0][0]
	switch {
	case f.Mode.IsDir():
		return f, path + ", is a directory, not a program", nil
	case !executable(f):
		return f, path + ", is not executable", nil
	}
	return f, "", nil
}

// Pick is the newest copy of name, or of its alternate, that fits a server of the engine at its version, a
// restore's copy of the server's own major over a newer one, with what the server refuses of it; else the problem
// of the best that does not fit.
func (l Locator) Pick(ctx context.Context, name string, e dbselectv1.Engine, server string) (Found, error) {
	t, ok := lookup(name)
	if !ok {
		return Found{}, fmt.Errorf("%s is not a tool dbSelect runs", name)
	}
	found, err := l.Find(ctx, name)
	if alt, ok := alternates[name]; ok && l.Overrides[name] == "" && err == nil {
		var more []Found
		more, err = l.Find(ctx, alt)
		found = append(found, more...)
	}
	if err != nil {
		return Found{Name: name}, &Missing{Tool: name, Problem: fmt.Sprintf("dbSelect could not look for %s: %v", name, err)}
	}
	var fitting []Found
	var problems []string
	for _, f := range found {
		if problem := cmp.Or(f.Problem, fits(t, f, e, server)); problem != "" {
			problems = append(problems, problem)
		} else {
			fitting = append(fitting, f)
		}
	}
	if len(fitting) > 0 {
		f := fitting[0]
		if matched[name] {
			if i := slices.IndexFunc(fitting, func(f Found) bool { return major(f.Version) == major(server) }); i >= 0 {
				f = fitting[i]
			}
		}
		f.Warning = warning(t, f, e, server)
		return f, nil
	}
	if len(problems) > 0 {
		return Found{Name: name}, &Missing{Tool: name, Problem: problems[0]}
	}
	return Found{Name: name}, &Missing{Tool: name, Problem: name + " isn't installed: " + t.get}
}

// matched are the tools whose copy of the server's own major version is taken over a newer one: a restore's.
var matched = map[string]bool{"pg_restore": true, "psql": true}

// timeoutSince is the first major of pg_restore and psql that sets transaction_timeout, which an older server does
// not have.
const timeoutSince = 17

// warning is what f does that a server of the engine at its version refuses, empty where it does nothing such.
func warning(t tool, f Found, e dbselectv1.Engine, server string) string {
	have, want := major(f.Version), major(server)
	if !matched[t.name] || e != dbselectv1.Engine_ENGINE_POSTGRESQL || want == 0 || want >= timeoutSince || have < timeoutSince {
		return ""
	}
	return fmt.Sprintf("%s %s sets transaction_timeout, which a PostgreSQL %d server refuses: with All or nothing on, the restore fails there, and without it that error is reported and the rest is restored. %s",
		t.name, f.Version, want, strings.Replace(t.get, "install ", fmt.Sprintf("Install version %d of ", want), 1))
}

// Missing is a tool not found, or found only where it cannot serve: Problem says which, and how to get one that
// can.
type Missing struct {
	Tool    string
	Problem string
}

func (m *Missing) Error() string { return m.Problem }

// fits is why f cannot serve a server of the engine at its version, empty where it can.
func fits(t tool, f Found, e dbselectv1.Engine, server string) string {
	mariaDB := strings.Contains(f.banner, "MariaDB")
	switch t.name {
	case "mariadb-dump", "mariadb":
		if !mariaDB {
			return fmt.Sprintf("%s at %s is MySQL's, which MariaDB's server does not take: %s", filepath.Base(f.Path), f.Path, getMariaDB)
		}
		return ""
	case "mysqldump", "mysql":
		if e == dbselectv1.Engine_ENGINE_MYSQL && mariaDB {
			return fmt.Sprintf("%s at %s is MariaDB's, which MySQL's server does not take: %s", filepath.Base(f.Path), f.Path, getMySQL)
		}
	}
	if t.verb == "" {
		return ""
	}
	have, want := major(f.Version), major(server)
	if have == 0 || want == 0 || have >= want {
		return ""
	}
	return fmt.Sprintf("%s %s %s a %s %s server: %s", t.name, f.Version, t.verb, engineNames[e], anyNumber.FindString(server), strings.Replace(t.get, "install ", fmt.Sprintf("install version %d or later of ", want), 1))
}

// engineNames name the engines whose servers a tool's version must keep up with.
var engineNames = map[dbselectv1.Engine]string{
	dbselectv1.Engine_ENGINE_POSTGRESQL: "PostgreSQL",
	dbselectv1.Engine_ENGINE_MYSQL:      "MySQL",
	dbselectv1.Engine_ENGINE_FIREBIRD:   "Firebird",
}

var (
	numbered = regexp.MustCompile(`\d+(\.\d+)+`)
	// distributed is the server release a client names beside its own version: MySQL 5.7's "Distrib 5.7.44" and
	// MariaDB's "Distrib 10.6.28-MariaDB" or "from 11.8.9-MariaDB".
	distributed = regexp.MustCompile(`(?:Distrib (\d+(?:\.\d+)+))|(?:(\d+(?:\.\d+)+)-MariaDB)`)
)

// versionTimeout bounds a tool's report of its version, which a tool that hangs would never end.
const versionTimeout = 30 * time.Second

type versionKey struct {
	path string
	size int64
	mod  time.Time
}

type versionValue struct{ version, banner string }

// versions remembers what each program file reported, until it changes.
var versions sync.Map

// version is the version the program file reports, and the line it is on.
func (l Locator) version(ctx context.Context, name string, file hostcmd.File) (string, string) {
	key := versionKey{path: file.Path, size: file.Size, mod: file.ModTime}
	if v, ok := versions.Load(key); ok {
		return v.(versionValue).version, v.(versionValue).banner
	}
	t, _ := lookup(name)
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	cmd, err := l.Host.Command(ctx, file.Path, t.versionArgs, hostcmd.Env{Drop: stripped})
	if err != nil {
		return "", ""
	}
	cmd.WaitDelay = time.Second
	out, _ := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return "", ""
	}
	v := parseVersion(string(out))
	versions.Store(key, v)
	return v.version, v.banner
}

// parseVersion reads the first version in a tool's report, the release a client names over its own version.
func parseVersion(out string) versionValue {
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if m := distributed.FindStringSubmatch(line); m != nil {
			return versionValue{version: m[1] + m[2], banner: line}
		}
		if v := numbered.FindString(line); v != "" {
			return versionValue{version: v, banner: line}
		}
	}
	return versionValue{}
}

// versionIn is the version a directory's name holds: postgresql@17's, PostgreSQL\16's.
func versionIn(dir string) string {
	return anyNumber.FindString(filepath.Base(dir))
}

// anyNumber is a version of one number or more.
var anyNumber = regexp.MustCompile(`\d+(\.\d+)*`)

// numbers are a version's numbers, none where it has none.
func numbers(v string) []int {
	var out []int
	for _, part := range strings.Split(anyNumber.FindString(v), ".") {
		n, err := strconv.Atoi(part)
		if err != nil {
			return out
		}
		out = append(out, n)
	}
	return out
}

// compareVersions orders two versions by their numbers in turn; one with none is the oldest.
func compareVersions(a, b string) int {
	return slices.Compare(numbers(a), numbers(b))
}

// major is a version's first number, zero where it has none.
func major(v string) int {
	if n := numbers(v); len(n) > 0 {
		return n[0]
	}
	return 0
}
