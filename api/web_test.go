package main

import (
	"testing"
	"testing/fstest"
)

func TestHubWeb(t *testing.T) {
	app := hub{}.serve(fstest.MapFS{
		"index.html":           {Data: []byte("Hub")},
		"sw.js":                {Data: []byte("worker")},
		"manifest.webmanifest": {Data: []byte("{}")},
		"assets/app.js":        {Data: []byte("app")},
		"api/missing":          {Data: []byte("private")},
	})
	for _, tc := range []struct {
		method, path string
		status       int
		cache, body  string
	}{
		{"GET", "/", 200, "no-cache", "Hub"},
		{"HEAD", "/", 200, "no-cache", ""},
		{"POST", "/", 405, "", "Method Not Allowed\n"},
		{"GET", "/sw.js", 200, "no-cache", "worker"},
		{"GET", "/manifest.webmanifest", 200, "no-cache", "{}"},
		{"GET", "/assets/app.js", 200, "public, max-age=31536000, immutable", "app"},
		{"GET", "/healthz", 204, "no-store", ""},
		{"GET", "/api/missing", 404, "no-store", "404 page not found\n"},
		{"POST", "/api/me", 405, "no-store", "Method Not Allowed\n"},
		{"GET", "/assets/", 404, "", "404 page not found\n"},
		{"GET", "/.env", 404, "", "404 page not found\n"},
	} {
		w := perform(app, tc.method, tc.path, "", nil)
		h := w.Header()
		if tc.path == "/manifest.webmanifest" && h.Get("Content-Type") != "application/manifest+json" {
			t.Errorf("manifest type: %q", h.Get("Content-Type"))
		}
		if w.Code != tc.status || h.Get("Cache-Control") != tc.cache || w.Body.String() != tc.body {
			t.Errorf("%s %s: %d %q %q", tc.method, tc.path, w.Code, h.Get("Cache-Control"), w.Body.String())
		}
		if h.Get("Content-Security-Policy") != contentPolicy || h.Get("Referrer-Policy") != "no-referrer" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s %s: incomplete response headers", tc.method, tc.path)
		}
	}
}
