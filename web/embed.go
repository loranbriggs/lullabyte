// Package web holds the kiosk UI, embedded into the binary.
package web

import "embed"

// FS contains index.html, app.js and style.css.
//
//go:embed index.html app.js style.css
var FS embed.FS
