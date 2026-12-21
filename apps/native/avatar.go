package main

import (
	"cmp"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/web"
	"github.com/recally-io/dex/internal/api"
)

func botAvatar(id, name string, size core.Points) core.Node {
	return botAvatarFor(id, name, "", nil, size)
}

func botAvatarFor(id, name, avatar string, uploaded []byte, size core.Points) core.Node {
	if data := web.BotAvatarFor(id, name, avatar, uploaded); len(data) > 0 {
		return core.Image{
			Source: core.ImageSource{Data: data, Size: core.Size{Width: size, Height: size}}, ResizeMode: core.Cover,
			Style:          core.Style{Width: core.Pt(size), Height: core.Pt(size), CornerRadius: 6, Overflow: core.Hidden, FlexShrink: core.NoShrink},
			ElementsHidden: true,
		}
	}
	return ui.Avatar{Name: cmp.Or(name, id), Size: size}
}

// sessionStatusGlyph is the status symbol of a Session row, mirroring Web SessionStatusGlyph:
// a rotating arc while Running, a static warning ring while it Needs you, a blue dot for
// Unread, a red corner dot for Failed, and a muted clock for Recent. Session rows do not repeat
// the Bot avatar; the glyph box is exactly as wide as the Bot avatar in Bots rows, so session
// titles align with Bot names. Bot identity stays in the accessible label (and a low-emphasis
// subtitle for duplicate titles). size is the column width: 20pt on pointer platforms, the
// touch Avatar (40pt) on touch, 24pt in the rail; the drawn graphic takes four fifths of it.
func sessionStatusGlyph(cx *core.Scope, size core.Points, ring, dot string, dim bool) core.Node {
	graphic := min(core.Points(18), max(core.Points(12), size*4/5))
	dotSize := core.Points(8)
	failedDot := core.Points(6)
	border := core.Points(2)
	var children []core.Node
	switch {
	case ring == "needs":
		children = append(children, core.View{
			Style: core.Style{Width: core.Pt(graphic), Height: core.Pt(graphic), Borders: core.All(border), CornerRadius: graphic / 2, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: cx.Palette().Colors["warningSolid"]}
			},
		})
	case ring == "running":
		children = append(children, sessionStatusIcon(cx, api.SessionActivityStateRunning, graphic))
	case dim:
		children = append(children, ui.Icon(lucide.Clock, graphic, ui.ColorsOf(cx).Muted))
	case dot == "unread":
		children = append(children, core.View{
			Style: core.Style{Width: core.Pt(dotSize), Height: core.Pt(dotSize), CornerRadius: dotSize / 2, FlexShrink: core.NoShrink},
			StyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Colors["blueSolid"]}
			},
		})
	}
	if dot == "failed" {
		children = append(children, core.View{
			Style: core.Style{Position: core.Absolute, Right: core.Pt(max(core.Points(0), (size-graphic)/2-1)), Bottom: core.Pt(max(core.Points(0), (size-graphic)/2-1)), Width: core.Pt(failedDot), Height: core.Pt(failedDot), CornerRadius: failedDot / 2},
			StyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Colors["dangerSolid"]}
			},
		})
	}
	return core.View{
		Style:    core.Style{Width: core.Pt(size), Height: core.Pt(size), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, FlexShrink: core.NoShrink},
		Children: children,
	}
}

// botAvatarNode is the avatar of a Bot from the workspace store: a chosen mascot
// or an uploaded image when the Bot has one, and the default otherwise. It
// re-renders when the Bot list or a fetched uploaded image changes.
func (s *workspaceShell) botAvatarNode(botID string, size core.Points) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		name, avatar := botID, ""
		var uploaded []byte
		if s.store != nil {
			if s.navigation != nil {
				for _, bot := range s.model().Bots {
					if bot.ID == botID {
						name, avatar = cmp.Or(bot.Name, botID), bot.Avatar
						break
					}
				}
			}
			if s.store.avatarImages != nil {
				uploaded = s.store.avatarImages.Get()[botID]
			}
		}
		return botAvatarFor(botID, name, avatar, uploaded, size)
	})

}
