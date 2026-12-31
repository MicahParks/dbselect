package toolconn

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/config"
)

// maxEntries bounds how much of a tool's directory is looked through, and how many files of one tool are read.
const maxEntries = 500

// Places is where the tools keep their files for one user of one machine.
type Places struct {
	Home string
	OS   string
	Env  func(string) string
}

// ThisMachine is the places of whoever runs dbSelect.
func ThisMachine() (Places, error) {
	home, err := os.UserHomeDir()
	return Places{Home: home, OS: runtime.GOOS, Env: os.Getenv}, err
}

// Found is one file of a tool's connections.
type Found struct {
	Path string
	Result
	// Err is why the file was not read. It names none of the file's values.
	Err error
}

// Look reads the files the tools keep, in the order of config.ImportTools, and DataGrip's and DBeaver's one for each
// project. A credentials file is opened only with passwords.
func (p Places) Look(passwords bool) []Found {
	var out []Found
	for _, tool := range config.ImportTools {
		seen := map[string]bool{}
		for _, at := range p.files(tool) {
			found := Found{Path: at, Result: Result{Tool: tool}}
			var files Files
			if files, found.Err = p.read(tool, at, passwords); found.Err == nil {
				found.Result, found.Err = Read(files)
			}
			// Each version of DataGrip has a copy of the last one's data sources, by the same ids.
			found.Connections = slices.DeleteFunc(found.Connections, func(c Connection) bool {
				again := c.uuid != "" && seen[c.uuid]
				seen[c.uuid] = true
				return again
			})
			if tool == config.ImportDataGrip && found.Err == nil && len(found.Connections) == 0 && len(out) > 0 && out[len(out)-1].Tool == tool {
				continue
			}
			out = append(out, found)
		}
	}
	return out
}

// Usual is where a tool's files are looked for, for a person to read.
func (p Places) Usual(tool string) []string {
	var out []string
	for _, dir := range p.dirs(tool) {
		switch tool {
		case config.ImportAzureDataStudio:
			out = append(out, filepath.Join(dir, "settings.json"))
		case config.ImportDataGrip:
			out = append(out, dir)
		case config.ImportDBeaver:
			out = append(out, filepath.Join(dir, "workspace6"))
		case config.ImportTablePlus:
			out = append(out, filepath.Join(dir, "Connections.plist"))
		}
	}
	return out
}

// Short is a path with the home directory as ~.
func (p Places) Short(path string) string {
	if rest, ok := strings.CutPrefix(path, p.Home+string(filepath.Separator)); ok && p.Home != "" {
		return "~" + string(filepath.Separator) + rest
	}
	return path
}

// configs are the directories programs keep their settings in. dbSelect's own may be a Flatpak's, so the usual one
// is always among them.
func (p Places) configs() []string {
	switch p.OS {
	case "windows":
		return []string{p.or("APPDATA", "AppData", "Roaming")}
	case "darwin":
		return []string{filepath.Join(p.Home, "Library", "Application Support")}
	}
	dirs := []string{filepath.Join(p.Home, ".config")}
	for _, name := range []string{"HOST_XDG_CONFIG_HOME", "XDG_CONFIG_HOME"} {
		if dir := p.Env(name); filepath.IsAbs(dir) && !slices.Contains(dirs, filepath.Clean(dir)) {
			dirs = append(dirs, filepath.Clean(dir))
		}
	}
	return dirs
}

func (p Places) or(env string, under ...string) string {
	if dir := p.Env(env); dir != "" {
		return dir
	}
	return filepath.Join(append([]string{p.Home}, under...)...)
}

func (p Places) dirs(tool string) []string {
	var out []string
	switch tool {
	case config.ImportAzureDataStudio:
		for _, dir := range p.configs() {
			out = append(out, filepath.Join(dir, "azuredatastudio", "User"), filepath.Join(dir, "azuredatastudio-insiders", "User"))
		}
	case config.ImportDataGrip:
		for _, dir := range p.configs() {
			out = append(out, filepath.Join(dir, "JetBrains"))
		}
		if p.OS == "linux" {
			out = append(out, filepath.Join(p.Home, ".var", "app", "com.jetbrains.DataGrip", "config", "JetBrains"))
		}
	case config.ImportDBeaver:
		if dir := p.Env("DBEAVER_DATA"); filepath.IsAbs(dir) {
			out = append(out, filepath.Clean(dir))
		}
		switch p.OS {
		case "windows":
			out = append(out, filepath.Join(p.or("APPDATA", "AppData", "Roaming"), "DBeaverData"))
		case "darwin":
			out = append(out, filepath.Join(p.Home, "Library", "DBeaverData"))
		default:
			for _, share := range []string{
				filepath.Join(p.Home, ".local", "share"),
				filepath.Join(p.Home, ".var", "app", "io.dbeaver.DBeaverCommunity", "data"),
				filepath.Join(p.Home, "snap", "dbeaver-ce", "current", ".local", "share"),
			} {
				out = append(out, filepath.Join(share, "DBeaverData"))
			}
		}
	case config.ImportTablePlus:
		switch p.OS {
		case "windows":
			out = append(out, filepath.Join(p.or("LOCALAPPDATA", "AppData", "Local"), "com.tinyapp.TablePlus", "Data"))
		case "darwin":
			for _, name := range []string{"com.tinyapp.TablePlus", "com.tinyapp.TablePlus-setapp"} {
				out = append(out, filepath.Join(p.Home, "Library", "Application Support", name, "Data"))
			}
		}
	}
	return out
}

// files are the tool's files of connections that exist.
func (p Places) files(tool string) []string {
	var out []string
	add := func(path string) {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && len(out) < maxEntries && !slices.Contains(out, path) {
			out = append(out, path)
		}
	}
	for _, dir := range p.dirs(tool) {
		switch tool {
		case config.ImportAzureDataStudio:
			add(filepath.Join(dir, "settings.json"))
			for _, profile := range entries(filepath.Join(dir, "profiles")) {
				add(filepath.Join(dir, "profiles", profile, "settings.json"))
			}
		case config.ImportDataGrip:
			for _, version := range dataGripVersions(dir) {
				add(filepath.Join(dir, version, "options", "dataSources.xml"))
				for _, project := range entries(filepath.Join(dir, version, "projects")) {
					add(filepath.Join(dir, version, "projects", project, ".idea", "dataSources.xml"))
				}
			}
		case config.ImportDBeaver:
			for _, project := range entries(filepath.Join(dir, "workspace6")) {
				own := filepath.Join(dir, "workspace6", project, ".dbeaver")
				for _, file := range entries(own) {
					if strings.HasPrefix(file, "data-sources") && strings.HasSuffix(file, ".json") {
						add(filepath.Join(own, file))
					}
				}
			}
		case config.ImportTablePlus:
			add(filepath.Join(dir, "Connections.plist"))
		}
	}
	if tool == config.ImportDataGrip {
		projects := filepath.Join(p.Home, "DataGripProjects")
		for _, project := range entries(projects) {
			add(filepath.Join(projects, project, ".idea", "dataSources.xml"))
		}
	}
	return out
}

// entries are the names in a directory, none where it cannot be read.
func entries(dir string) []string {
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(list))
	for _, entry := range list[:min(len(list), maxEntries)] {
		names = append(names, entry.Name())
	}
	return names
}

// dataGripVersions are the directories DataGrip keeps a version's settings in, the newest first.
func dataGripVersions(dir string) []string {
	versions := slices.DeleteFunc(entries(dir), func(name string) bool { return !strings.HasPrefix(name, "DataGrip") })
	number := func(name string) []int {
		var out []int
		for part := range strings.SplitSeq(strings.TrimPrefix(name, "DataGrip"), ".") {
			n, _ := strconv.Atoi(part)
			out = append(out, n)
		}
		return out
	}
	slices.SortStableFunc(versions, func(a, b string) int { return slices.Compare(number(b), number(a)) })
	return versions
}

// read reads a tool's file and those beside it that it needs.
func (p Places) read(tool, path string, passwords bool) (Files, error) {
	f := Files{Tool: tool, Passwords: passwords}
	var err error
	if f.Main, err = readFile(path); err != nil {
		return Files{}, err
	}
	dir := filepath.Dir(path)
	switch tool {
	case config.ImportDataGrip:
		if filepath.Base(dir) == ".idea" {
			f.Project = filepath.ToSlash(filepath.Dir(dir))
		}
		f.Local, _ = readFile(filepath.Join(dir, "dataSources.local.xml"))
		for _, base := range p.dirs(tool) {
			for _, version := range dataGripVersions(base) {
				if hosts, err := readFile(filepath.Join(base, version, "options", "sshConfigs.xml")); err == nil {
					// The newest version's word on a host is the last one read, which is the one kept.
					f.SSH = append([][]byte{hosts}, f.SSH...)
				}
			}
		}
		if hosts, err := readFile(filepath.Join(dir, "sshConfigs.xml")); err == nil {
			f.SSH = append(f.SSH, hosts)
		}
	case config.ImportDBeaver:
		f.Settings, _ = readFile(filepath.Join(dir, "project-settings.json"))
		if passwords {
			beside := "credentials-config" + strings.TrimPrefix(filepath.Base(path), "data-sources")
			var err error
			if f.Credentials, err = readFile(filepath.Join(dir, beside)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				// Not nothing, so that the reader says none was read.
				f.Credentials = []byte{0}
			}
		}
	case config.ImportTablePlus:
		f.Groups, _ = readFile(filepath.Join(dir, "ConnectionGroups.plist"))
	}
	return f, nil
}

// readFile reads a regular file of a size a tool's own is, its error without the path, which is shown beside it.
func readFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, bare(err)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("it is not a file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, bare(err)
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFile+1))
	if err != nil {
		return nil, bare(err)
	}
	if len(data) > maxFile {
		return nil, errSize
	}
	return data, nil
}

func bare(err error) error {
	if path, ok := errors.AsType[*fs.PathError](err); ok {
		return path.Err
	}
	return err
}
