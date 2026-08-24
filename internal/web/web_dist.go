//go:build dist

// Package web embeds the compiled Next.js frontend so the single Go binary
// serves the SPA without external assets.
//
// Building the frontend writes its output to web/dist (the Next.js out
// directory, via `next build` with `output: 'export'`). The Makefile `web`
// target then mirrors web/dist into internal/web/dist so the embed directive
// below can pick it up. This file is selected with the `dist` build tag;
// without it the fallback file (web_nodist.go) serves a placeholder so
// `go build ./...` works even before the frontend is built.
//
// Build the frontend with:  make web
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:dist
var distFiles embed.FS

// FS returns the embedded SPA filesystem rooted at the dist directory.
func FS() fs.FS {
	sub, err := fs.Sub(distFiles, "dist")
	if err != nil {
		// Should never happen for a compile-time embed; fall back to root.
		return distFiles
	}
	return sub
}
