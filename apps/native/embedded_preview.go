package main

import (
	"context"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/internal/webview"
)

// embeddedPreview owns one trusted transcript slot and its pending read.
type embeddedPreview struct {
	controller    *webview.HostController
	slot          string
	sequence      uint64
	id            string
	version       int
	frame         webview.PreviewRect
	clip          *webview.PreviewRect
	covered       bool
	nativeCovered bool
	cancel        context.CancelFunc
}

func (p *embeddedPreview) reset() {
	if p.slot == "" {
		return
	}
	p.cancel()
	p.slot = ""
	p.controller.Preview(webview.PreviewUpdate{Reset: true})
}

func (p *embeddedPreview) send(body []byte) {
	if p.slot == "" {
		return
	}
	clip := p.clip
	if p.covered || p.nativeCovered {
		clip = nil
	}
	p.controller.Preview(webview.PreviewUpdate{Frame: p.frame, Clip: clip, Body: body})
}

func (p *embeddedPreview) update(cx *core.Scope, client *workspaceClient, msg hostMessage) {
	index, err := strconv.ParseUint(msg.Slot, 10, 53)
	if err != nil || index == 0 || !validArtifactVersion(msg.ArtifactID, msg.Version) {
		return
	}
	if p.slot == msg.Slot {
		if p.id == msg.ArtifactID && p.version == msg.Version {
			p.frame, p.clip = msg.Frame, msg.Clip
			p.send(nil)
		}
		return
	}
	if index <= p.sequence {
		return
	}
	p.reset()
	p.sequence = index
	p.slot, p.id, p.version = msg.Slot, msg.ArtifactID, msg.Version
	p.frame, p.clip = msg.Frame, msg.Clip
	ctx, cancel := context.WithCancel(cx.Context())
	p.cancel = cancel
	go func() {
		body, err := client.readHTMLPreview(ctx, msg.ArtifactID, msg.Version)
		cx.Post(func() {
			if ctx.Err() != nil || p.slot != msg.Slot {
				return
			}
			if err != nil || len(body) == 0 {
				p.controller.Send("dex-native-html-preview-failed", msg.Slot)
				return
			}
			p.send(body)
		})
	}()
}
