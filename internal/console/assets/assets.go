// Package assets embeds the built console frontend (CN-070).
//
// The build output lives in dist/ and is produced by Vite from web/console.
// Only dist/.gitkeep is committed: the built files are artifacts, and a
// repository that carries them ends up reviewing minified diffs.
//
// That creates the problem CN-071 and CN-072 are about, from both sides:
//
//   - go:embed needs the directory to exist at compile time, or the whole
//     module stops building for anyone who never touches the console. The
//     committed .gitkeep is what keeps `go build ./...` and `go test ./...`
//     working with no Node toolchain present.
//   - The cheapest way to build is now the way that produces a binary serving
//     nothing. So an unbuilt console says so, in the page and in the startup
//     log, and the release check refuses to ship it (see release_test.go).
package assets

import (
	"embed"
	"io/fs"
	"net/http"
)

// dist holds the built frontend. `all:` so hashed asset names and dotfiles are
// included rather than skipped by the default embed rules.
//
//go:embed all:dist
var dist embed.FS

// FS returns the built frontend rooted at dist/, or false when no build is
// embedded.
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

// Built reports whether a real frontend build is embedded in this binary.
// A release must not ship a binary where this is false (CN-072).
func Built() bool {
	_, ok := FS()
	return ok
}

// PlaceholderPage is what an unbuilt console serves. It says what is missing
// and how to fix it, because the failure otherwise looks like a broken
// deployment rather than a missing build step.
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
<p>The build writes into <code>internal/console/assets/dist</code>, which is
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
