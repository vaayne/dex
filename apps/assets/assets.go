package assets

import "embed"

// BrandAssets contains the embedded Dex brand images.
//
//go:embed dex-avatar.png
var BrandAssets embed.FS
