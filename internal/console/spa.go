package console

import (
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/developers-homelab/qalum/internal/console/assets"
)

// spa.go serves the console page (CN-070, CN-073, CN-074). The API is a
// separate handler on a separate prefix; this one only serves files and the
// index.

// PagePath is where the console page lives on the Control Host.
const PagePath = "/console/"

// SPAHandler serves the embedded frontend with history fallback.
type SPAHandler struct {
	// Files is the built frontend. Nil serves the placeholder page, which is
	// what an unbuilt binary does (CN-071).
	Files fs.FS
}

// NewSPAHandler builds the page handler from the embedded assets.
func NewSPAHandler() *SPAHandler {
	files, ok := assets.FS()
	if !ok {
		return &SPAHandler{}
	}
	return &SPAHandler{Files: files}
}

// Built reports whether this handler has a real frontend to serve.
func (h *SPAHandler) Built() bool { return h.Files != nil }

func (h *SPAHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", http.MethodGet)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte(`{"error":"bad_request","code":405,"message":"method not allowed"}` + "\n"))
		return
	}
	h.setHeaders(w)
	if h.Files == nil {
		assets.ServePlaceholder(w)
		return
	}

	name := strings.TrimPrefix(r.URL.Path, PagePath)
	name = path.Clean("/" + name)[1:] // strip traversal, drop the leading slash
	if name == "" || name == "." {
		h.serveIndex(w, r)
		return
	}

	f, err := h.Files.Open(name)
	if err != nil {
		// CN-073: an unknown page path is the app, not a 404 -- a deep link
		// must survive a reload. An unknown *asset* path is still a 404,
		// because returning HTML where a script was requested produces a
		// syntax error in the console instead of a missing file.
		if isAssetRequest(name) {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found","code":404}` + "\n"))
			return
		}
		h.serveIndex(w, r)
		return
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil || stat.IsDir() {
		h.serveIndex(w, r)
		return
	}
	// Vite emits content-hashed names for everything under assets/, so those
	// are immutable; index.html is not and must never be cached, or a deploy
	// leaves browsers on the previous app.
	if strings.HasPrefix(name, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, stat.Name(), stat.ModTime(), f.(io.ReadSeeker))
}

func (h *SPAHandler) serveIndex(w http.ResponseWriter, r *http.Request) {
	index, err := fs.ReadFile(h.Files, "index.html")
	if err != nil {
		assets.ServePlaceholder(w)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// The index names the current hashed bundle, so it is the one file that
	// must always be revalidated.
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(index)
}

// setHeaders applies CN-074. The policy allows no inline script and no remote
// origin: the build emits linked modules and a linked stylesheet, and the API
// it talks to is same-origin, so nothing here needs an exception. connect-src
// is 'self' for the same reason -- a console that can reach another host is a
// console that can be made to send a session somewhere else.
func (h *SPAHandler) setHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"font-src 'self'; connect-src 'self'; form-action 'none'; "+
			"frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

// isAssetRequest reports whether a path names a file the app expects to exist,
// rather than a route inside the app.
func isAssetRequest(name string) bool {
	if strings.HasPrefix(name, "assets/") {
		return true
	}
	switch path.Ext(name) {
	case ".js", ".mjs", ".css", ".map", ".png", ".webp", ".svg", ".ico", ".webmanifest", ".woff", ".woff2", ".json":
		return true
	}
	return false
}
