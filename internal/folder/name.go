package folder

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// The folder's own folders, one for each of what it keeps, and the extension of the files dbSelect reads in it.
const (
	queriesDir    = "queries"
	chartsDir     = "charts"
	dashboardsDir = "dashboards"
	queryExt      = ".sql"
	jsonExt       = ".json"
)

const (
	maxDepth   = 8
	maxStem    = 60
	maxSegment = 100
)

// illegal are the characters a file's name cannot hold on every system.
const illegal = `<>:"/\|?*`

// reserved are the names Windows keeps for its devices, with an extension or without.
var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|com[0-9¹²³]|lpt[0-9¹²³])$`)

// stemOf is the file's name dbSelect gives a query, a chart, or a dashboard, without the extension: its letters and
// digits in lower case, a hyphen between words, legal on every system.
func stemOf(name, noun string) (string, error) {
	var out strings.Builder
	gap := false
	for _, r := range strings.ToLower(norm.NFC.String(name)) {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) {
			gap = out.Len() > 0
			continue
		}
		if gap {
			out.WriteByte('-')
			gap = false
		}
		out.WriteRune(r)
	}
	stem := out.String()
	if runes := []rune(stem); len(runes) > maxStem {
		stem = string(runes[:maxStem])
		if at := strings.LastIndexByte(stem, '-'); at > 0 {
			stem = stem[:at]
		}
	}
	switch {
	case stem == "":
		return "", refuse(ErrInvalid, "Give it a letter or a digit: its file is named by them.")
	case reserved.MatchString(stem):
		stem += "-" + noun
	}
	return stem, nil
}

// unportable is why a system cannot hold a file or a folder of that name, or empty where each can.
func unportable(segment string) string {
	stem, _, _ := strings.Cut(segment, ".")
	switch {
	case strings.ContainsAny(segment, illegal):
		return "a file's name cannot hold any of " + strings.Join(strings.Split(illegal, ""), " ") + " on Windows"
	case strings.ContainsFunc(segment, unicode.IsControl):
		return "a file's name cannot hold a control character on Windows"
	case strings.HasSuffix(segment, ".") || strings.HasSuffix(segment, " "):
		return "a file's name cannot end in a dot or a space on Windows"
	case reserved.MatchString(stem):
		return fmt.Sprintf("Windows keeps the name %s for a device", stem)
	}
	return ""
}

// folded is a path as a system that ignores case, and how an accent is written, sees it.
func folded(p string) string {
	return strings.ToLower(norm.NFC.String(p))
}

// subfolderOf is a subfolder as it was typed, cleaned: empty for the top. Its name must be legal on every system.
func subfolderOf(typed string) (string, error) {
	var out []string
	for segment := range strings.SplitSeq(typed, "/") {
		segment = strings.TrimSpace(segment)
		why := unportable(segment)
		switch {
		case segment == "":
			continue
		case strings.HasPrefix(segment, "."):
			return "", refuse(ErrInvalid, "The subfolder %q begins with a dot, and dbSelect reads no such folder.", segment)
		case why != "":
			return "", refuse(ErrInvalid, "The subfolder %q cannot be made: %s.", segment, why)
		case len(segment) > maxSegment:
			return "", refuse(ErrInvalid, "The subfolder's name is longer than %d bytes.", maxSegment)
		}
		out = append(out, segment)
	}
	if len(out) >= maxDepth {
		return "", refuse(ErrInvalid, "dbSelect reads folders %d deep at most.", maxDepth)
	}
	return strings.Join(out, "/"), nil
}

// inside reports a path of the folder that dbSelect reads: a file of ext under dir, with no hidden part. Nothing else
// is ever opened, whoever names it.
func inside(p, dir, ext string) bool {
	parts := strings.Split(p, "/")
	return path.Clean(p) == p && len(parts) > 1 && parts[0] == dir && len(parts) <= maxDepth+1 && path.Ext(p) == ext &&
		!strings.ContainsAny(p, "\\\x00") &&
		!slices.ContainsFunc(parts, func(part string) bool { return part == "" || strings.HasPrefix(part, ".") })
}

func stemOfPath(p string) string {
	return strings.TrimSuffix(path.Base(p), path.Ext(p))
}

// chartName is a chart as a dashboard's tile names it: its path under charts, without the extension.
func chartName(id string) string {
	return strings.TrimSuffix(strings.TrimPrefix(id, chartsDir+"/"), jsonExt)
}

func chartID(name string) string {
	return chartsDir + "/" + name + jsonExt
}
