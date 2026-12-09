// Command capabilities writes the docs' capability table from the engines' declarations: `just gen` runs it
// to write docs/capabilities.json.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/MicahParks/dbselect/internal/engine"
	"github.com/MicahParks/dbselect/internal/engine/drivers"
)

func main() {
	ctx := context.Background()
	l := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) != 2 {
		l.ErrorContext(ctx, "usage: capabilities <path of capabilities.json>")
		os.Exit(2)
	}
	path := os.Args[1]
	data, err := tableJSON()
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	if err == nil {
		err = os.WriteFile(path, data, 0o644)
	}
	if err != nil {
		l.ErrorContext(ctx, "writing the capability table failed",
			"path", path,
			"error", err,
		)
		os.Exit(1)
	}
}

// tableJSON is the table as the file holds it, indented, with a name's quotes and brackets as typed.
func tableJSON() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(engine.Table(drivers.All(nil).Traits())); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
