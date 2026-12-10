// Package web holds the built web UI. Run "npm run build" in web/ before a release build.
package web

import "embed"

// Dist is the output of the Vite build.
//
//go:embed all:dist
var Dist embed.FS
