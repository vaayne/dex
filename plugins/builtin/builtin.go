// Package builtin lists the plugins that ship with Dex.
package builtin

import (
	"github.com/recally-io/dex/internal/pluginhost"
	"github.com/recally-io/dex/plugins/github"
	"github.com/recally-io/dex/plugins/webhook"
)

// Packages returns the JS packages that the Owner can install.
func Packages() []pluginhost.Builtin {
	return []pluginhost.Builtin{{Manifest: webhook.Manifest, Script: webhook.Script}, {Manifest: github.Manifest, Script: github.Script}}
}
