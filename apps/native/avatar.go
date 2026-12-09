package main

import (
	"cmp"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/web"
)

func botAvatar(id, name string, size core.Points) core.Node {
	if data := web.BotAvatar(id, name); len(data) > 0 {
		return core.Image{
			Source: core.ImageSource{Data: data, Size: core.Size{Width: size, Height: size}}, ResizeMode: core.Cover,
			Style:          core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: 6, Overflow: core.Hidden, FlexShrink: core.NoShrink},
			ElementsHidden: true,
		}
	}
	return ui.Avatar{Name: cmp.Or(name, id), Size: size}
}
