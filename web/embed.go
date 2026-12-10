// Package web embeds the built web UI (web/dist, produced by `make web`).
// Without a build the directory holds only .gitkeep and the daemon serves a
// placeholder page.
package web

import "embed"

// Dist is the Vite build output.
//
//go:embed all:dist
var Dist embed.FS
