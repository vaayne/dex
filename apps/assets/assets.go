package assets

import "embed"

// BotAvatars contains the built-in Bot avatar images.
//
//go:embed bots/*.webp dex-avatar.png
var BotAvatars embed.FS
