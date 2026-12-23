// Package webhook embeds the signed Webhook plugin package.
package webhook

import _ "embed"

//go:embed plugin.json
var Manifest []byte

//go:embed dist/index.js
var Script []byte

//go:embed src/index.ts
var Source []byte
