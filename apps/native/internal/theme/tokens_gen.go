// Code generated from apps/web/theme/tokens.json by mise run generate theme; DO NOT EDIT.

package theme

import "github.com/nsgo-dev/nsgo/core"

type Sizes struct {
	TitleLg        core.Points
	Title          core.Points
	Body           core.Points
	Prose          core.Points
	Detail         core.Points
	Section        core.Points
	Caption        core.Points
	Micro          core.Points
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
		Prose:          15,
		Detail:         13,
		Section:        14,
		Caption:        12,
		Micro:          11,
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
		Prose:          17,
		Detail:         15,
		Section:        13,
		Caption:        12,
		Micro:          11,
		WeightTitle:    700,
		WeightName:     600,
		RadiusRow:      12,
		RadiusField:    12,
		RadiusGroup:    20,
		RadiusPill:     999,
		RowMin:         52,
		Target:         44,
		Avatar:         40,
		FieldHeight:    40,
		HeaderIcon:     21,
		SeparatorAlpha: 0.12,
	}
}

// Colors holds the Dex color roles consumed by the native UI, in sRGB.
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
		Sidebar:            0xf2f0e7,
		Background:         0xeae6db,
		Foreground:         0x3b352b,
		Card:               0xfaf9f2,
		Popover:            0xfdfdfc,
		Accent:             0xeae6db,
		SidebarAccent:      0xfeebe7,
		Border:             0xd8d0bf,
		Input:              0xcbc0aa,
		MutedForeground:    0x71624b,
		Primary:            0xd13415,
		PrimaryForeground:  0xfdfdfc,
		Ring:               0xd13415,
		Red:                0xcb1d63,
		Orange:             0x4f3422,
		Green:              0x1d3b31,
		GreenSolid:         0x29a383,
		OrangeSolid:        0xffc53d,
		RedSolid:           0xe93d82,
		Overlay:            0x000000,
		OverlayAlpha:       0.3,
		OverlaySoft:        0x000000,
		OverlaySoftAlpha:   0.05,
		BlueSolid:          0x0090ff,
		OverlayStrong:      0x000000,
		OverlayStrongAlpha: 0.4,
		PrimaryHover:       0x5c271f,
		PrimaryPressed:     0x5c271f,
	}
}

func Dark() Colors {
	return Colors{
		Sidebar:            0x121211,
		Background:         0x1b1a17,
		Foreground:         0xe8e2d9,
		Card:               0x24231f,
		Popover:            0x2d2b26,
		Accent:             0x2d2b26,
		SidebarAccent:      0x391714,
		Border:             0x444039,
		Input:              0x544f46,
		MutedForeground:    0xcbb99f,
		Primary:            0xec6142,
		PrimaryForeground:  0x121211,
		Ring:               0xec6142,
		Red:                0xff92ad,
		Orange:             0xffca16,
		Green:              0x1fd8a4,
		GreenSolid:         0x29a383,
		OrangeSolid:        0xffc53d,
		RedSolid:           0xe93d82,
		Overlay:            0x000000,
		OverlayAlpha:       0.3,
		OverlaySoft:        0xffffff,
		OverlaySoftAlpha:   0.05,
		BlueSolid:          0x0090ff,
		OverlayStrong:      0x000000,
		OverlayStrongAlpha: 0.4,
		PrimaryHover:       0xff977d,
		PrimaryPressed:     0xe54d2e,
	}
}
