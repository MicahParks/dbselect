package config

import (
	"encoding/json"
	"fmt"

	"golang.org/x/mod/semver"
)

// keyVersion is the dbSelect that last used the file. It never goes down: a build reads no file a later one wrote,
// since only a later build knows what that file's keys mean, and a file is migrated forward alone.
const keyVersion = "version"

// fileVersion is the version a file names, read alone, before the keys a later build may have written.
func fileVersion(data []byte) string {
	var head struct {
		Version any `json:"version"`
	}
	_ = json.Unmarshal(data, &head)
	v, _ := head.Version.(string)
	return v
}

// laterThan is the version a file names when it is later than build, empty otherwise. A build without a version
// reads every file.
func laterThan(data []byte, build string) string {
	v := fileVersion(data)
	if !semver.IsValid("v"+build) || !semver.IsValid("v"+v) || semver.Compare("v"+v, "v"+build) <= 0 {
		return ""
	}
	return v
}

func validateVersion(v string) error {
	if v != "" && !semver.IsValid("v"+v) {
		return fmt.Errorf("version %q is not a dbSelect version, such as 1.0.0: dbSelect writes it", v)
	}
	return nil
}
