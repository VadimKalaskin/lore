// Package launchd embeds the launchd agent templates installed by
// `lore install launchd`.
package launchd

import "embed"

// FS holds the *.plist.tmpl templates (text/template, values XML-escaped).
//
//go:embed *.plist.tmpl
var FS embed.FS
