// Package web holds the built web UI. Run "npm run build" in web/ before a local build.
// A release commit holds dist, so a module download has the UI.
package web

import "embed"

// Dist is the output of the Vite build.
//
//go:embed all:dist
var Dist embed.FS
