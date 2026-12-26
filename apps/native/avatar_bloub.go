package main

import (
	"context"
	"sync"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/internal/apitypes"
	"github.com/vaayne/dex/internal/bloub"
)

type bloubCacheKey struct {
	spec bloub.Spec
	px   int
}

var (
	bloubPNGMu    sync.RWMutex
	bloubPNGCache = make(map[bloubCacheKey][]byte)

	uploadAvatarMu    sync.RWMutex
	uploadAvatarCache = make(map[string][]byte)
	uploadAvatarBusy  = make(map[string]bool)
)

// bloubPNG renders a 2x Retina Bloub PNG for the given Bot identity and caches
// it in memory keyed by resolved Spec and pixel size.
func bloubPNG(botID, name, avatar string, size core.Points) []byte {
	spec := bloub.Resolve(botID, name, avatar)
	px := max(int(size)*2, 16)
	key := bloubCacheKey{spec: spec, px: px}

	bloubPNGMu.RLock()
	if cached, ok := bloubPNGCache[key]; ok {
		bloubPNGMu.RUnlock()
		return cached
	}
	bloubPNGMu.RUnlock()

	pngBytes, err := bloub.RenderPNG(spec, px)
	if err != nil {
		return nil
	}

	bloubPNGMu.Lock()
	bloubPNGCache[key] = pngBytes
	bloubPNGMu.Unlock()
	return pngBytes
}

func cachedUploadedAvatar(botID string) ([]byte, bool) {
	uploadAvatarMu.RLock()
	defer uploadAvatarMu.RUnlock()
	data, ok := uploadAvatarCache[botID]
	return data, ok
}

func ensureUploadedAvatar(ctx context.Context, cx *core.Scope, client *workspaceClient, botID string, onLoaded func()) {
	if client == nil || botID == "" {
		return
	}
	uploadAvatarMu.Lock()
	if _, ok := uploadAvatarCache[botID]; ok || uploadAvatarBusy[botID] {
		uploadAvatarMu.Unlock()
		return
	}
	uploadAvatarBusy[botID] = true
	uploadAvatarMu.Unlock()

	go func() {
		data, _, err := client.GetBotAvatarImage(ctx, botID, "")
		uploadAvatarMu.Lock()
		delete(uploadAvatarBusy, botID)
		if err == nil && len(data) > 0 {
			uploadAvatarCache[botID] = data
		}
		uploadAvatarMu.Unlock()

		if err == nil && len(data) > 0 && onLoaded != nil {
			postCurrent(ctx, cx, onLoaded)
		}
	}()
}

// bloubAvatarView renders a Bot's 2x Retina Bloub avatar (or uploaded avatar
// image loaded asynchronously with Bloub fallback while loading or on error).
func bloubAvatarView(
	appCtx context.Context,
	cx *core.Scope,
	bot apitypes.Bot,
	size core.Points,
	uploadTick func() int,
	client *workspaceClient,
	onUploadLoaded func(),
) core.Node {
	sizes := shellSizes(cx)
	id := botIDValue(bot)
	avatar := botAvatarValue(bot)

	if avatar == bloub.AvatarUpload {
		ensureUploadedAvatar(appCtx, cx, client, id, onUploadLoaded)
	}

	return core.Image{
		SourceFunc: func() core.ImageSource {
			if avatar == bloub.AvatarUpload {
				if uploadTick != nil {
					_ = uploadTick()
				}
				if data, ok := cachedUploadedAvatar(id); ok && len(data) > 0 {
					return core.ImageSource{Data: data, Size: core.Size{Width: size, Height: size}}
				}
			}
			png := bloubPNG(id, bot.Name, avatar, size)
			return core.ImageSource{Data: png, Size: core.Size{Width: size, Height: size}}
		},
		ResizeMode:     core.Cover,
		ElementsHidden: true,
		Style: core.Style{
			Width:        core.Pt(size),
			Height:       core.Pt(size),
			CornerRadius: sizes.RadiusRow,
			FlexShrink:   core.NoShrink,
		},
	}
}
