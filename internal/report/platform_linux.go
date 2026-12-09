package report

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// osVersion is the distribution's name and version from os-release: "Ubuntu 24.04", "Fedora Linux 41".
func osVersion() string {
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		if v := osRelease(path); v != "" {
			return v
		}
	}
	return "Linux"
}

func osRelease(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	fields := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			continue
		}
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		}
		fields[key] = strings.Trim(value, `"'`)
	}
	name := fields["NAME"]
	if name == "" {
		return fields["PRETTY_NAME"]
	}
	return strings.TrimSpace(name + " " + fields["VERSION_ID"])
}
