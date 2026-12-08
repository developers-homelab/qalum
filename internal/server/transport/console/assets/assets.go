// Package assets embeds the built Vue 3 console frontend (CN-070).
//
// The build output lives in dist/ and is produced by Vite from web/console.
// Only dist/.gitkeep is committed so `go build ./...` and `go test ./...`
// work without a Node toolchain while CN-071/CN-072 surface an unbuilt binary.
package assets

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed all:dist
var dist embed.FS

// FS returns the built frontend rooted at dist/, or false when no build is embedded.
func FS() (fs.FS, bool) {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		return nil, false
	}
	if _, err := fs.Stat(sub, "index.html"); err != nil {
		return nil, false
	}
	return sub, true
}

// Built reports whether a real frontend build is embedded in this binary (CN-072).
func Built() bool {
	_, ok := FS()
	return ok
}

// PlaceholderPage is served when the console frontend has not been built (CN-071).
const PlaceholderPage = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>QALUM console — not built</title>
</head>
<body>
<h1>The console frontend is not built into this binary</h1>
<p>The API is running: this is only the page. Build the frontend and rebuild
the server:</p>
<pre>cd web/console &amp;&amp; npm ci &amp;&amp; npm run build
go build ./cmd/qalum-server</pre>
<p>The build writes into <code>internal/server/transport/console/assets/dist</code>, which is
embedded at compile time.</p>
</body>
</html>
`

// ServePlaceholder writes the placeholder page.
func ServePlaceholder(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(PlaceholderPage))
}
