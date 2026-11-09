package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// SPAHandler serves exported pages and assets, with a root fallback for SPA routes.
func SPAHandler(assets fs.FS) http.Handler {
	fsrv := http.FileServer(http.FS(assets))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if _, err := fs.Stat(assets, name); err == nil {
			fsrv.ServeHTTP(w, r)
			return
		}
		// Windows exports can retain separators inside Next's segment filenames.
		dir, file := path.Split(name)
		if strings.HasPrefix(file, "__next.") && strings.HasSuffix(file, ".txt") {
			stem := strings.TrimSuffix(strings.TrimPrefix(file, "__next."), ".txt")
			candidate := dir + "__next." + strings.ReplaceAll(stem, ".", "/") + ".txt"
			if _, err := fs.Stat(assets, candidate); err == nil {
				r2 := r.Clone(r.Context())
				r2.URL.Path = "/" + candidate
				fsrv.ServeHTTP(w, r2)
				return
			}
		}
		if !strings.Contains(path.Base(name), ".") {
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			fsrv.ServeHTTP(w, r2)
			return
		}
		fsrv.ServeHTTP(w, r)
	})
}
