package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
)

func TestSPAServesExportedPagesAndSegmentPayloads(t *testing.T) {
	assets := fstest.MapFS{
		"index.html":                                   {Data: []byte("login")},
		"settings/index.html":                          {Data: []byte("settings page")},
		"settings/index.txt":                           {Data: []byte("route payload")},
		"settings/__next._tree.txt":                    {Data: []byte("tree payload")},
		"settings/__next.!group/settings/__PAGE__.txt": {Data: []byte("windows segment payload")},
		"settings/__next.!group.settings.txt":          {Data: []byte("linux segment payload")},
	}
	h := SPAHandler(assets)
	for _, tc := range []struct {
		path, body string
		status     int
	}{
		{"/", "login", 200},
		{"/settings/", "settings page", 200},
		{"/settings/index.txt", "route payload", 200},
		{"/settings/__next._tree.txt", "tree payload", 200},
		{"/settings/__next.!group.settings.__PAGE__.txt", "windows segment payload", 200},
		{"/settings/__next.!group.settings.txt", "linux segment payload", 200},
		{"/unknown-route", "login", 200},
		{"/missing.js", "404 page not found\n", 404},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			assert.Equal(t, tc.status, w.Code)
			assert.Equal(t, tc.body, w.Body.String())
		})
	}
}
