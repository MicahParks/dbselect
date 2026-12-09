package kerberos

import (
	"cmp"
	"errors"
	"os"
	"regexp"

	"github.com/jcmturner/gokrb5/v8/config"

	"github.com/MicahParks/dbselect/internal/homedir"
)

// systemConfig is the krb5.conf read where neither the settings nor KRB5_CONFIG name one.
var systemConfig = "/etc/krb5.conf"

// canonicalizeFallback is MIT's dns_canonicalize_hostname = fallback (krb5 1.18), which RHEL 9's and Fedora's
// own krb5.conf set and gokrb5 refuses as no boolean.
var canonicalizeFallback = regexp.MustCompile(`(?mi)^(\s*dns_canonicalize_hostname\s*=\s*)fallback\b`)

// lookupKDC is a krb5.conf's dns_lookup_kdc, which MIT takes as true where it is unset and gokrb5 as false.
var lookupKDC = regexp.MustCompile(`(?mi)^\s*dns_lookup_kdc\s*=`)

// fileConfig is the krb5.conf at path, else KRB5_CONFIG's, else the system's, read as MIT reads it: a realm that
// names no KDC finds one in DNS unless dns_lookup_kdc says false, gokrb5 never canonicalizes a host, so fallback is
// read as false, and a directive it skips, such as a realm's v4_ settings, leaves the rest of the file read.
func fileConfig(path string) (*config.Config, error) {
	path = cmp.Or(path, os.Getenv("KRB5_CONFIG"), systemConfig)
	b, err := os.ReadFile(homedir.Expand(path))
	if err != nil {
		return nil, failed("the configuration at %s: %w", path, err)
	}
	cfg, err := config.NewFromString(canonicalizeFallback.ReplaceAllString(string(b), "${1}false"))
	var skipped config.UnsupportedDirective
	if err != nil && !errors.As(err, &skipped) {
		return nil, failed("the configuration at %s: %w", path, err)
	}
	if !lookupKDC.Match(b) {
		cfg.LibDefaults.DNSLookupKDC = true
	}
	return cfg, nil
}
