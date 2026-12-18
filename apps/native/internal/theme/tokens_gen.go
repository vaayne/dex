// Code generated from apps/web/theme/dex-teapot.json by mise run generate theme; DO NOT EDIT.

package theme

import "github.com/nsgo-dev/nsgo/core"

type Sizes struct {
	TitleLg        core.Points
	Title          core.Points
	Body           core.Points
	Detail         core.Points
	Section        core.Points
	Caption        core.Points
	WeightTitle    core.FontWeight
	WeightName     core.FontWeight
	RadiusRow      core.Points
	RadiusField    core.Points
	RadiusGroup    core.Points
	RadiusPill     core.Points
	RowMin         core.Points
	Target         core.Points
	Avatar         core.Points
	FieldHeight    core.Points
	HeaderIcon     core.Points
	SeparatorAlpha float32
}

func Pointer() Sizes {
	return Sizes{
		TitleLg:        24,
		Title:          18,
		Body:           14,
		Detail:         14,
		Section:        14,
		Caption:        12,
		WeightTitle:    560,
		WeightName:     600,
		RadiusRow:      6,
		RadiusField:    6,
		RadiusGroup:    16,
		RadiusPill:     999,
		RowMin:         44,
		Target:         32,
		Avatar:         20,
		FieldHeight:    32,
		HeaderIcon:     15,
		SeparatorAlpha: 1,
	}
}

func Touch() Sizes {
	return Sizes{
		TitleLg:        34,
		Title:          20,
		Body:           17,
		Detail:         15,
		Section:        13,
		Caption:        12,
		WeightTitle:    700,
		WeightName:     600,
		RadiusRow:      12,
		RadiusField:    12,
		RadiusGroup:    14,
		RadiusPill:     999,
		RowMin:         52,
		Target:         44,
		Avatar:         40,
		FieldHeight:    40,
		HeaderIcon:     21,
		SeparatorAlpha: 0.12,
	}
}

// Colors holds the Teapot roles consumed by the native UI, in sRGB.
type Colors struct {
	Sidebar            uint32
	Background         uint32
	Foreground         uint32
	Card               uint32
	Popover            uint32
	Accent             uint32
	SidebarAccent      uint32
	Border             uint32
	Input              uint32
	MutedForeground    uint32
	Primary            uint32
	PrimaryForeground  uint32
	Ring               uint32
	Red                uint32
	Orange             uint32
	Green              uint32
	GreenSolid         uint32
	OrangeSolid        uint32
	RedSolid           uint32
	Overlay            uint32
	OverlayAlpha       float32
	OverlaySoft        uint32
	OverlaySoftAlpha   float32
	BlueSolid          uint32
	OverlayStrong      uint32
	OverlayStrongAlpha float32
	PrimaryHover       uint32
	PrimaryPressed     uint32
}

func Light() Colors {
	return Colors{
		Sidebar:            0xf9f9f9,
		Background:         0xe8e8e8,
		Foreground:         0x202020,
		Card:               0xfcfcfc,
		Popover:            0xfcfcfc,
		Accent:             0xf0f0f0,
		SidebarAccent:      0xe8e8e8,
		Border:             0xd9d9d9,
		Input:              0xcecece,
		MutedForeground:    0x646464,
		Primary:            0x202020,
		PrimaryForeground:  0xfcfcfc,
		Ring:               0x202020,
		Red:                0xce2c31,
		Orange:             0xab6400,
		Green:              0x218358,
		GreenSolid:         0x30a46c,
		OrangeSolid:        0xffc53d,
		RedSolid:           0xe5484d,
		Overlay:            0x000000,
		OverlayAlpha:       0.3,
		OverlaySoft:        0x000000,
		OverlaySoftAlpha:   0.05,
		BlueSolid:          0x0090ff,
		OverlayStrong:      0x000000,
		OverlayStrongAlpha: 0.4,
		PrimaryHover:       0x646464,
		PrimaryPressed:     0x1d1d1d,
	}
}

func Dark() Colors {
	return Colors{
		Sidebar:            0x111111,
		Background:         0x222222,
		Foreground:         0xeeeeee,
		Card:               0x2a2a2a,
		Popover:            0x313131,
		Accent:             0x313131,
		SidebarAccent:      0x313131,
		Border:             0x3a3a3a,
		Input:              0x484848,
		MutedForeground:    0xb4b4b4,
		Primary:            0xeeeeee,
		PrimaryForeground:  0x111111,
		Ring:               0xeeeeee,
		Red:                0xff9592,
		Orange:             0xffca16,
		Green:              0x3dd68c,
		GreenSolid:         0x30a46c,
		OrangeSolid:        0xffc53d,
		RedSolid:           0xe5484d,
		Overlay:            0x000000,
		OverlayAlpha:       0.3,
		OverlaySoft:        0xffffff,
		OverlaySoftAlpha:   0.05,
		BlueSolid:          0x0090ff,
		OverlayStrong:      0x000000,
		OverlayStrongAlpha: 0.4,
		PrimaryHover:       0xeeeeee,
		PrimaryPressed:     0x7b7b7b,
	}
}
