// Package webdist holds the built web client (Vite writes into dist/).
package webdist

import "embed"

//go:embed all:dist
var FS embed.FS
