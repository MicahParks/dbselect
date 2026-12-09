package report

import (
	"os"
	"regexp"
)

var productVersion = regexp.MustCompile(`<key>ProductVersion</key>\s*<string>([^<]+)</string>`)

// osVersion is "macOS" and the version SystemVersion.plist names: "macOS 15.2".
func osVersion() string {
	data, err := os.ReadFile("/System/Library/CoreServices/SystemVersion.plist")
	if err != nil {
		return "macOS"
	}
	if m := productVersion.FindSubmatch(data); m != nil {
		return "macOS " + string(m[1])
	}
	return "macOS"
}
