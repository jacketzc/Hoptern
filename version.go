// Package hoptern provides the product version to all build targets.
package hoptern

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var version string

func Version() string { return strings.TrimSpace(version) }
