// Package builtin lists the plugins that ship with Dex.
package builtin

import (
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/plugins/github"
	"github.com/vaayne/dex/plugins/rss"
	"github.com/vaayne/dex/plugins/webhook"
)

// Packages returns the JS packages that the Owner can install.
func Packages() []pluginhost.Builtin {
	return []pluginhost.Builtin{
		{Manifest: webhook.Manifest, Script: webhook.Script, Source: webhook.Source},
		{Manifest: github.Manifest, Script: github.Script, Source: github.Source},
		{Manifest: rss.Manifest, Script: rss.Script, Source: rss.Source},
	}
}
