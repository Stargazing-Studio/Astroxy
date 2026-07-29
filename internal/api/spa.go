package api

import (
	"io/fs"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

// SPAHandler returns an http.Handler that serves the embedded SPA. Asset
// requests (files with an extension) are served directly; everything else
// falls back to index.html so the Vue history-mode router can take over.
func SPAHandler(assets fs.FS) http.Handler {
	fsrv := http.FileServer(http.FS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// SPA fallback: paths without a file extension serve index.html.
		if !strings.Contains(r.URL.Path, ".") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			fsrv.ServeHTTP(w, r2)
			return
		}
		fsrv.ServeHTTP(w, r)
	})
}

// MountSPA mounts the SPA handler on the given router for the non-/api paths.
func MountSPA(r chi.Router, assets fs.FS) {
	r.NotFound(SPAHandler(assets).ServeHTTP)
	r.MethodNotAllowed(SPAHandler(assets).ServeHTTP)
}
