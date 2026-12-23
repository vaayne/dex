package rss

import _ "embed"

// Manifest and Script are the built-in RSS and Atom package.
var (
	//go:embed plugin.json
	Manifest []byte
	//go:embed dist/index.js
	Script []byte
)
