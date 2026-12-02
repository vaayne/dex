package github

import _ "embed"

// Manifest and Script are the built-in JS GitHub package.
var (
	//go:embed plugin.json
	Manifest []byte
	//go:embed dist/index.js
	Script []byte
)
