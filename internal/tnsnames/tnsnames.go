// Package tnsnames reads Oracle's tnsnames.ora: its aliases and the connect descriptor each names.
package tnsnames

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/MicahParks/dbselect/internal/homedir"
)

// File is the name Oracle's clients read in a TNS_ADMIN directory.
const File = "tnsnames.ora"

// maxDepth bounds IFILE's nesting, which a file naming itself would otherwise make endless.
const maxDepth = 8

// ErrNoDir is a TNS alias with no directory to read its tnsnames.ora from.
var ErrNoDir = errors.New("no directory holds a tnsnames.ora: name it, name a wallet whose directory holds one, or set TNS_ADMIN")

// Alias is one entry of a tnsnames.ora.
type Alias struct {
	Name string
	// Descriptor is the entry's connect descriptor, on one line.
	Descriptor string
	// Host and Port are the descriptor's first address.
	Host string
	Port uint16
	// Service is the descriptor's SERVICE_NAME, else its SID.
	Service string
	// TLS reports an address of the descriptor's that is TCPS.
	TLS bool
}

var (
	addressRe = regexp.MustCompile(`(?i)\(\s*ADDRESS\s*=((?:\s*\([^()]*\))+)\s*\)`)
	hostRe    = regexp.MustCompile(`(?i)\(\s*HOST\s*=\s*([^()\s]+)\s*\)`)
	portRe    = regexp.MustCompile(`(?i)\(\s*PORT\s*=\s*([0-9]+)\s*\)`)
	tcpsRe    = regexp.MustCompile(`(?i)\(\s*PROTOCOL\s*=\s*TCPS\s*\)`)
	serviceRe = regexp.MustCompile(`(?i)\(\s*SERVICE_NAME\s*=\s*([^()\s]+)\s*\)`)
	sidRe     = regexp.MustCompile(`(?i)\(\s*SID\s*=\s*([^()\s]+)\s*\)`)
)

// Dir is the directory a tnsnames.ora is read from: tnsAdmin, else the wallet's, else TNS_ADMIN's.
func Dir(tnsAdmin, wallet string) (string, error) {
	for _, dir := range []string{tnsAdmin, wallet, os.Getenv("TNS_ADMIN")} {
		if dir = strings.TrimSpace(dir); dir != "" {
			return homedir.Expand(dir), nil
		}
	}
	return "", ErrNoDir
}

// Read is the aliases of dir's tnsnames.ora and of the files its IFILE entries name, in their order, and the path
// read. An alias named twice is the first.
func Read(dir string) (string, []Alias, error) {
	path := filepath.Join(dir, File)
	r := reader{seen: map[string]bool{}}
	if err := r.read(path, 0); err != nil {
		return path, nil, err
	}
	return path, r.aliases, nil
}

// Find is the alias of aliases named name, matched without regard to case, as Oracle's clients match it.
func Find(aliases []Alias, name string) (Alias, bool) {
	for _, a := range aliases {
		if strings.EqualFold(a.Name, name) {
			return a, true
		}
	}
	return Alias{}, false
}

// Lookup is the alias named name in dir's tnsnames.ora.
func Lookup(dir, name string) (Alias, error) {
	path, aliases, err := Read(dir)
	if err != nil {
		return Alias{}, err
	}
	a, ok := Find(aliases, name)
	if !ok {
		return Alias{}, fmt.Errorf("%s names no alias %q", path, name)
	}
	return a, nil
}

// WithService is a descriptor that names service in place of its own SERVICE_NAME or SID.
func WithService(descriptor, service string) string {
	named := "(SERVICE_NAME=" + service + ")"
	if serviceRe.MatchString(descriptor) {
		return serviceRe.ReplaceAllLiteralString(descriptor, named)
	}
	return sidRe.ReplaceAllLiteralString(descriptor, named)
}

type reader struct {
	aliases []Alias
	seen    map[string]bool
}

func (r *reader) read(path string, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%s: IFILE nests more than %d deep", path, maxDepth)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	entries, err := parse(string(data))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, e := range entries {
		if len(e.names) == 1 && strings.EqualFold(e.names[0], "IFILE") {
			included := strings.Trim(e.value, `"'`)
			if !filepath.IsAbs(included) {
				included = filepath.Join(filepath.Dir(path), included)
			}
			if err := r.read(included, depth+1); err != nil {
				return err
			}
			continue
		}
		if !strings.HasPrefix(e.value, "(") {
			continue
		}
		for _, name := range e.names {
			key := strings.ToUpper(name)
			if r.seen[key] {
				continue
			}
			r.seen[key] = true
			r.aliases = append(r.aliases, Parse(name, e.value))
		}
	}
	return nil
}

// Parse is the alias name for descriptor, with its first address and its service as the descriptor names them.
func Parse(name, descriptor string) Alias {
	a := Alias{Name: name, Descriptor: descriptor, Port: 1521, TLS: tcpsRe.MatchString(descriptor)}
	if address := addressRe.FindString(descriptor); address != "" {
		if m := hostRe.FindStringSubmatch(address); m != nil {
			a.Host = m[1]
		}
		if m := portRe.FindStringSubmatch(address); m != nil {
			if port, err := strconv.ParseUint(m[1], 10, 16); err == nil {
				a.Port = uint16(port)
			}
		}
	}
	if m := serviceRe.FindStringSubmatch(descriptor); m != nil {
		a.Service = m[1]
	} else if m := sidRe.FindStringSubmatch(descriptor); m != nil {
		a.Service = m[1]
	}
	return a
}

type entry struct {
	names []string
	value string
}

// parse reads Oracle Net's syntax: `name[, name] = value`, the value a parenthesized list over any number of lines
// or a word to the end of its line, and # beginning a comment to the end of its line.
func parse(text string) ([]entry, error) {
	var entries []entry
	i := 0
	skip := func() {
		for i < len(text) {
			switch {
			case text[i] == '#':
				for i < len(text) && text[i] != '\n' {
					i++
				}
			case strings.IndexByte(" \t\r\n", text[i]) >= 0:
				i++
			default:
				return
			}
		}
	}
	for {
		skip()
		if i >= len(text) {
			return entries, nil
		}
		eq := strings.IndexByte(text[i:], '=')
		if eq < 0 {
			return nil, fmt.Errorf("%q has no value", firstLine(text[i:]))
		}
		var names []string
		for n := range strings.SplitSeq(text[i:i+eq], ",") {
			if n = strings.TrimSpace(n); n != "" {
				names = append(names, n)
			}
		}
		if len(names) == 0 || strings.ContainsAny(text[i:i+eq], "()\n") {
			return nil, fmt.Errorf("%q is not an alias", firstLine(text[i:]))
		}
		i += eq + 1
		skip()
		if i >= len(text) {
			return nil, fmt.Errorf("%s has no value", names[0])
		}
		if text[i] != '(' {
			end := strings.IndexAny(text[i:], "#\n")
			if end < 0 {
				end = len(text) - i
			}
			entries = append(entries, entry{names: names, value: strings.TrimSpace(text[i : i+end])})
			i += end
			continue
		}
		depth, quoted := 0, false
		var b strings.Builder
		for ; i < len(text); i++ {
			c := text[i]
			switch {
			case quoted:
				quoted = c != '"'
			case c == '"':
				quoted = true
			case c == '#':
				for i < len(text) && text[i] != '\n' {
					i++
				}
				continue
			case c == '(':
				depth++
			case c == ')':
				depth--
			}
			if c == '\r' || c == '\n' || c == '\t' {
				c = ' '
			}
			b.WriteByte(c)
			if depth == 0 {
				i++
				break
			}
		}
		if depth != 0 {
			return nil, fmt.Errorf("%s: a parenthesis is not closed", names[0])
		}
		entries = append(entries, entry{names: names, value: collapse(b.String())})
	}
}

// collapse is s with each run of spaces made one.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}
