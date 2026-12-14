// Command changelog reads CHANGELOG.md for a release: `check <version> <YYYY-MM-DD>` refuses a release without its
// notes, `json` prints every release's notes as a protojson release manifest for the site to sign, and `appstream`
// prints the Flatpak metainfo's releases element, and `github <version>` prints that version's GitHub Release.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/MicahParks/dbselect/internal/changelog"
)

func main() {
	ctx := context.Background()
	l := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(os.Args[1:], os.Stdout); err != nil {
		l.ErrorContext(ctx, "changelog",
			"error", err,
		)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: changelog check <version> <YYYY-MM-DD> | json | appstream | github <version>")
	}
	b, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		return err
	}
	entries, err := changelog.Parse(b)
	if err != nil {
		return err
	}
	switch {
	case args[0] == "check" && len(args) == 3:
		return changelog.Check(entries, args[1], args[2])
	case args[0] == "json" && len(args) == 1:
		out, err := protojson.MarshalOptions{Multiline: true}.Marshal(changelog.Manifest(entries))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(stdout, string(out))
		return err
	case args[0] == "appstream" && len(args) == 1:
		_, err := fmt.Fprintln(stdout, changelog.AppStream(entries))
		return err
	case args[0] == "github" && len(args) == 2:
		body, err := changelog.GitHub(entries, args[1])
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(stdout, body)
		return err
	}
	return errors.New("usage: changelog check <version> <YYYY-MM-DD> | json | appstream | github <version>")
}
