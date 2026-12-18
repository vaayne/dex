package main

import (
	"cmp"

	"github.com/nsgo-dev/nsgo/core"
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

// Session state drawn on the Bot avatar, mirroring Web BotAvatarStatus: a rotating accent arc
// while Running, a static warning ring while it Needs you, and a corner dot for Unread (blue)
// or Failed (red). Recent avatars are dimmed. At most a ring plus a dot.
func (s *workspaceShell) botAvatarStatus(cx *core.Scope, id, name string, size core.Points, ring, dot string, dim bool) core.Node {
	avatar := s.botAvatarNode(id, size)
	if dim {
		avatar = core.View{StyleFunc: func() core.Style { return core.Style{Opacity: core.Alpha(0.55)} }, Children: []core.Node{avatar}}
	}
	children := []core.Node{avatar}
	switch ring {
	case "needs":
		children = append(children, core.View{
			Style: core.Style{Position: core.Absolute, Top: core.Pt(-2), Left: core.Pt(-2), Width: core.Pt(size + 4), Height: core.Pt(size + 4), Borders: core.All(2), CornerRadius: 8},
			StyleFunc: func() core.Style {
				return core.Style{BorderColor: cx.Palette().Colors["warningSolid"]}
			},
		})
	case "running":
		children = append(children, core.View{
			Style:    core.Style{Position: core.Absolute, Top: core.Pt(-3), Left: core.Pt(-3)},
			Children: []core.Node{sessionStatusIcon(cx, api.SessionActivityStateRunning, size+6)},
		})
	}
	if dot != "" {
		colorName := "blueSolid"
		if dot == "failed" {
			colorName = "dangerSolid"
		}
		children = append(children, core.View{
			Style: core.Style{Position: core.Absolute, Right: core.Pt(-2), Bottom: core.Pt(-2), Width: core.Pt(8), Height: core.Pt(8), CornerRadius: 4},
			StyleFunc: func() core.Style {
				return core.Style{Background: cx.Palette().Colors[colorName]}
			},
		})
	}
	return core.View{Style: core.Style{Width: core.Pt(size), Height: core.Pt(size), FlexShrink: core.NoShrink}, Children: children}
}

// botAvatarNode is the avatar of a Bot from the workspace store: a chosen mascot
// or an uploaded image when the Bot has one, and the default otherwise. It
// re-renders when the Bot list or a fetched uploaded image changes.
func (s *workspaceShell) botAvatarNode(botID string, size core.Points) core.Node {
	return core.Dynamic(func(*core.Scope) core.Node {
		name, avatar := botID, ""
		var uploaded []byte
		if s.store != nil {
			if s.store.bots != nil {
				for _, bot := range s.store.bots.Get() {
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
