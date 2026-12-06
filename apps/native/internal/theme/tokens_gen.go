// Code generated from apps/web/theme/dex-teapot.json by mise run generate:theme; DO NOT EDIT.

package theme

// Colors holds the Teapot roles consumed by the native UI, in sRGB.
type Colors struct {
	Background        uint32
	Foreground        uint32
	Card              uint32
	Popover           uint32
	Accent            uint32
	Border            uint32
	Input             uint32
	MutedForeground   uint32
	Primary           uint32
	PrimaryForeground uint32
	Ring              uint32
	Red               uint32
	Orange            uint32
	Green             uint32
	PrimaryHover      uint32
	PrimaryPressed    uint32
}

func Light() Colors {
	return Colors{
		Background:        0xfcfaf6,
		Foreground:        0x2d2823,
		Card:              0xffffff,
		Popover:           0xffffff,
		Accent:            0xeee7db,
		Border:            0xe5e1d9,
		Input:             0xe5e1d9,
		MutedForeground:   0x6e6860,
		Primary:           0xaa4124,
		PrimaryForeground: 0xfffbf4,
		Ring:              0xaa4124,
		Red:               0xc4242a,
		Orange:            0xb45309,
		Green:             0x2e7d32,
		PrimaryHover:      0x9c3619,
		PrimaryPressed:    0x8c2c10,
	}
}

func Dark() Colors {
	return Colors{
		Background:        0x1a1814,
		Foreground:        0xebe7e0,
		Card:              0x24211d,
		Popover:           0x24211d,
		Accent:            0x352f28,
		Border:            0x383530,
		Input:             0x383530,
		MutedForeground:   0xaaa49a,
		Primary:           0xed8366,
		PrimaryForeground: 0x150a07,
		Ring:              0xed8366,
		Red:               0xe5566f,
		Orange:            0xe0a25a,
		Green:             0x3fc07a,
		PrimaryHover:      0xf89276,
		PrimaryPressed:    0xe07559,
	}
}
