package main

import (
	"context"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
)

type navBloubCacheKey struct {
	canonical string
	px        int
}

type navUploadAvatarEntry struct {
	data []byte
	etag string
}

var (
	navBloubMu    sync.RWMutex
	navBloubCache = map[navBloubCacheKey][]byte{}

	navUploadMu    sync.RWMutex
	navUploadCache = map[string]navUploadAvatarEntry{}
	navUploadBusy  = map[string]bool{}
)

func navBloubPNG(b api.Bot, size core.Points) []byte {
	spec := bot.ResolveBloubAvatar(b.ID, b.Name, b.Avatar)
	px := max(int(size)*2, 16)
	key := navBloubCacheKey{canonical: spec.Canonical, px: px}

	navBloubMu.RLock()
	if cached, ok := navBloubCache[key]; ok {
		navBloubMu.RUnlock()
		return cached
	}
	navBloubMu.RUnlock()

	data, err := bot.RenderBloubPNG(spec, px)
	if err != nil || len(data) == 0 {
		return nil
	}
	navBloubMu.Lock()
	navBloubCache[key] = data
	navBloubMu.Unlock()
	return data
}

func navUploadKey(target, botID string) string {
	return target + "\x00" + botID
}

func navBotAvatar(ctx context.Context, cx *core.Scope, target string, client *workspaceClient, b api.Bot, size core.Points, tick *core.Signal[uint64]) core.Node {
	fallback := navBloubPNG(b, size)
	source := func() core.ImageSource {
		if b.Avatar == bot.AvatarUpload && client != nil {
			if tick != nil {
				_ = tick.Get()
			}
			key := navUploadKey(target, b.ID)
			navUploadMu.RLock()
			entry, ok := navUploadCache[key]
			busy := navUploadBusy[key]
			navUploadMu.RUnlock()
			if !ok && !busy {
				navUploadMu.Lock()
				if !navUploadBusy[key] {
					navUploadBusy[key] = true
					navUploadMu.Unlock()
					go func(etag string) {
						data, nextETag, err := client.GetBotAvatarImage(ctx, b.ID, etag)
						navUploadMu.Lock()
						delete(navUploadBusy, key)
						if err == nil && len(data) > 0 {
							navUploadCache[key] = navUploadAvatarEntry{data: data, etag: nextETag}
						}
						navUploadMu.Unlock()
						if err == nil && len(data) > 0 && tick != nil {
							cx.Post(func() {
								if ctx.Err() == nil {
									tick.Set(tick.GetUntracked() + 1)
								}
							})
						}
					}(entry.etag)
				} else {
					navUploadMu.Unlock()
				}
			}
			if ok && len(entry.data) > 0 {
				return core.ImageSource{Data: entry.data, Size: core.Size{Width: size, Height: size}}
			}
		}
		if len(fallback) > 0 {
			return core.ImageSource{Data: fallback, Size: core.Size{Width: size, Height: size}}
		}
		return core.ImageSource{}
	}
	return core.Image{
		SourceFunc:     source,
		ResizeMode:     core.Cover,
		ElementsHidden: true,
		Style: core.Style{
			Width:        core.Pt(size),
			Height:       core.Pt(size),
			CornerRadius: size / 2,
			FlexShrink:   core.NoShrink,
		},
	}
}
