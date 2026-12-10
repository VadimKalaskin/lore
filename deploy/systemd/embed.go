// Package systemd embeds the systemd user unit templates installed by
// `lore install systemd`.
package systemd

import "embed"

// FS holds the *.tmpl unit templates (text/template; values are escaped by
// the exec, env and path functions provided by internal/install).
//
//go:embed *.tmpl
var FS embed.FS
