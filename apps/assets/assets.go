package assets

import "embed"

// DexTrayPNG is the alpha-only teapot from dex.png at 2× menu bar scale.
//
//go:embed dex-tray.png
var DexTrayPNG []byte

// BrandAssets contains the embedded Dex brand images.
//
//go:embed dex-avatar.png
var BrandAssets embed.FS
