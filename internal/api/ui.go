package api

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

const placeholder = `<!doctype html><meta charset="utf-8"><title>Lore</title>` +
	`<p>Lore daemon is running (MCP at <code>/mcp</code>, REST at <code>/api/v1</code>). ` +
	`The web UI is not built into this binary: run <code>make build</code>.</p>`

// uiHandler serves the embedded single-page app. Unknown paths get
// index.html so client-side routes survive a reload; hashed assets are
// cached for good, index.html never.
func uiHandler(dist fs.FS) http.Handler {
	root, err := fs.Sub(dist, "dist")
	if err != nil {
		root = dist
	}
	index, err := fs.ReadFile(root, "index.html")
	files := http.FileServerFS(root)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if err != nil {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(placeholder))
			return
		}
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name != "" && name != "index.html" {
			if st, statErr := fs.Stat(root, name); statErr == nil && !st.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(index)
	})
}
