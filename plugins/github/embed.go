package github

import _ "embed"

// Manifest and Script are the built-in JS GitHub package. The Go adapter in this package is
// the legacy integration, which a later change removes.
var (
	//go:embed plugin.json
	Manifest []byte
	//go:embed dist/index.js
	Script []byte
)
