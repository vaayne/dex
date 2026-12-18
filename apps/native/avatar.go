package main

import (
	"cmp"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/web"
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
