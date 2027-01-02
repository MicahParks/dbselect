package update

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/hostcmd"
)

// Method is how this install is updated: by the package manager that put it there, told by the files that manager
// leaves, else from the download page.
func Method() dbselectv1.UpdateMethod {
	exe, err := os.Executable()
	if err != nil {
		exe = ""
	}
	scoop := ""
	if runtime.GOOS == "windows" {
		if root := scoopRoot(os.Getenv, os.ReadFile); root != "" {
			scoop = filepath.Join(root, "apps", "dbselect")
		}
	}
	return method(runtime.GOOS, hostcmd.Detect().AppID != "", exe, scoop, func(path string) bool {
		_, err := os.Stat(path)
		return err == nil
	}, os.ReadFile)
}

// turnedOff is the line that turns a repository off, in apt's .sources file or in dnf's .repo.
var turnedOff = regexp.MustCompile(`(?im)^enabled[ \t]*[:=][ \t]*(no|0|false|off)[ \t]*\r?$`)

// method is Method on what it reads. A Windows install is the NSIS installer's whether Scoop ran it or not, so Scoop's
// own folder for the app, scoop, tells the two apart, as a cask's Caskroom folder does on macOS. A .deb or .rpm
// installs under /opt/dbSelect and adds its repository's file, without which its manager would offer no update, as with
// one turned off: an upgrade of Ubuntu turns off every repository but its own.
func method(goos string, flatpak bool, exe, scoop string, exists func(string) bool, readFile func(string) ([]byte, error)) dbselectv1.UpdateMethod {
	serves := func(path string) bool {
		repository, err := readFile(path)
		return err == nil && !turnedOff.Match(repository)
	}
	switch {
	case goos == "windows":
		if scoop != "" && exists(scoop) {
			return dbselectv1.UpdateMethod_UPDATE_METHOD_SCOOP
		}
	case flatpak:
		return dbselectv1.UpdateMethod_UPDATE_METHOD_FLATPAK
	case goos == "darwin":
		if exists("/opt/homebrew/Caskroom/dbselect") || exists("/usr/local/Caskroom/dbselect") {
			return dbselectv1.UpdateMethod_UPDATE_METHOD_HOMEBREW
		}
	case goos == "linux" && strings.HasPrefix(exe, "/opt/dbSelect/"):
		if serves("/etc/apt/sources.list.d/dbselect.sources") {
			return dbselectv1.UpdateMethod_UPDATE_METHOD_APT
		}
		if serves("/etc/yum.repos.d/dbselect.repo") {
			return dbselectv1.UpdateMethod_UPDATE_METHOD_DNF
		}
	}
	return dbselectv1.UpdateMethod_UPDATE_METHOD_DOWNLOAD
}

// scoopRoot is the folder a user's Scoop installs into, found as Scoop finds it: the SCOOP variable, else root_path in
// Scoop's config file, else the scoop folder in the user's profile.
func scoopRoot(getenv func(string) string, readFile func(string) ([]byte, error)) string {
	if root := getenv("SCOOP"); root != "" {
		return root
	}
	profile := getenv("USERPROFILE")
	configHome := getenv("XDG_CONFIG_HOME")
	if configHome == "" && profile != "" {
		configHome = filepath.Join(profile, ".config")
	}
	if configHome != "" {
		if b, err := readFile(filepath.Join(configHome, "scoop", "config.json")); err == nil {
			var config struct {
				RootPath string `json:"root_path"`
			}
			if json.Unmarshal(b, &config) == nil && config.RootPath != "" {
				return config.RootPath
			}
		}
	}
	if profile == "" {
		return ""
	}
	return filepath.Join(profile, "scoop")
}
