package assets

import "embed"

//go:embed brand/*.svg icons/*.svg
var Files embed.FS
