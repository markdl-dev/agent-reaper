package dashboard

import "embed"

// assets holds every template and the stylesheet; nothing is loaded from disk
// or another origin at run time (FR-050).
//
//go:embed templates/*.html static/*.css
var assets embed.FS
