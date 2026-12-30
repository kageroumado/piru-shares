// Package web holds the viewer: the static page that opens a share link in a browser, embedded
// in the binary so that every share server serves the page that goes with it.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:static
var static embed.FS

// Static is the viewer's files: index.html, and assets/ with everything it loads.
func Static() fs.FS {
	sub, err := fs.Sub(static, "static")
	if err != nil {
		panic(err) // the embedded tree always holds static/
	}
	return sub
}
