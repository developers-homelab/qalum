package console

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	phttp "github.com/pangolin-framework/pangolin/transport/http"

	"github.com/developers-homelab/qalum/internal/server/transport/console/assets"
)

// PagePath is where the console SPA lives on the Control Host (CN-070).
const PagePath = "/console/"

// SPAHandler serves the embedded Vue 3 console frontend via panGOlin's
// transport/http.SPAHandler wrapped with Qalum's CN-074 CSP/security headers
// and CN-071 placeholder fallback when unbuilt.
type SPAHandler struct {
	files fs.FS
	inner *phttp.SPAHandler
}

// NewSPAHandler constructs the SPA handler from the embedded dist/ bundle.
func NewSPAHandler() *SPAHandler {
	files, ok := assets.FS()
	if !ok {
		return &SPAHandler{}
	}
	inner, err := phttp.NewSPAHandler(phttp.SPAConfig{
		FS:                    files,
		IndexFile:             "index.html",
		ImmutablePrefixes:     []string{"/assets/"},
		ImmutableCacheControl: "public, max-age=31536000, immutable",
		StaticCacheControl:    "no-cache",
		IndexCacheControl:     "no-cache",
	})
	if err != nil {
		return &SPAHandler{}
	}
	return &SPAHandler{files: files, inner: inner}
}

// Built reports whether a built frontend is embedded in this binary (CN-072).
func (h *SPAHandler) Built() bool { return h.inner != nil }

func (h *SPAHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", http.MethodGet)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusMethodNotAllowed)
		_, _ = w.Write([]byte(`{"error":"bad_request","code":405,"message":"method not allowed"}` + "\n"))
		return
	}
	setSPASecurityHeaders(w)
	if h.inner == nil {
		assets.ServePlaceholder(w)
		return
	}

	stripped := strings.TrimPrefix(r.URL.Path, PagePath)
	if r.URL.Path == "/console" {
		stripped = ""
	}
	cleanRel := path.Clean("/" + stripped)[1:]
	if cleanRel != "" && cleanRel != "." && isAssetRequest(cleanRel) {
		if _, err := fs.Stat(h.files, cleanRel); err != nil {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found","code":404}` + "\n"))
			return
		}
	}

	r2 := r.Clone(r.Context())
	u := *r.URL
	u.Path = "/" + cleanRel
	r2.URL = &u
	h.inner.ServeHTTP(w, r2)
}

func setSPASecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy",
		"default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; "+
			"font-src 'self'; connect-src 'self'; form-action 'none'; "+
			"frame-ancestors 'none'; base-uri 'none'")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
}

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
