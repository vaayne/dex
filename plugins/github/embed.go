package github

import _ "embed"

// Manifest and Script identify the previous ZIP package for migration.
var (
	//go:embed plugin.json
	Manifest []byte
	//go:embed dist/index.js
	Script []byte
)

//go:embed src/index.ts
var Source []byte
