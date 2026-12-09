// Package webui embeds the production build of the web frontend. The dist directory is populated by `just build`;
// a checkout without it still compiles and serves an explanatory error page.
package webui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var dist embed.FS

func FS() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}
