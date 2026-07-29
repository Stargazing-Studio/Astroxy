//go:build !dist

// Fallback web package used when the `dist` build tag is absent, so the project
// builds before the frontend has been compiled. It serves a single index page
// instructing the operator to run `make web` (or `cd web && npm ci && npm run build`).
package web

import (
	"io/fs"
	"testing/fstest"
)

const rebuildMessage = `<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><title>ProxyPool</title></head>
<body style="font-family:sans-serif;padding:2rem">
<h1>Frontend not built</h1>
<p>Run <code>make web</code> (or <code>cd web &amp;&amp; npm ci &amp;&amp; npm run build</code>) then rebuild the server.</p>
</body></html>
`

// FS returns a tiny in-memory filesystem serving the rebuild notice.
func FS() fs.FS {
	return fstest.MapFS{
		"index.html": &fstest.MapFile{Data: []byte(rebuildMessage)},
	}
}
