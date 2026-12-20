// Package web holds the browser UI, built into the binary.
package web

import (
	"embed"
	"io/fs"
)

//go:embed static
var files embed.FS

func FS() fs.FS {
	sub, _ := fs.Sub(files, "static")
	return sub
}
