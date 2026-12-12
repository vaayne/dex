//go:build darwin && !tvos && !watchos

package webview

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"uuid"

	"github.com/ebitengine/purego/objc"
)

const (
	maxArtifactPermits      = 64
	artifactTransferTimeout = 15 * time.Second
	artifactPermitLifetime  = 10 * time.Second
)

type applePreviewStage uint8

const (
	previewFetching applePreviewStage = iota
	previewReady
	previewNavigating
	previewResponded
)

type applePreviewPermit struct {
	url      string
	instance string
	stage    applePreviewStage
	cancel   context.CancelFunc
	expiry   *time.Timer
	body     []byte
	task     objc.ID
}

type appleInlinePreviews struct {
	download ArtifactDownload
	permits  map[string]*applePreviewPermit
	route    *atomic.Pointer[artifactPreviewRoute] // The latest grant from the shell.
	grant    *artifactPreviewRoute                 // The grant received by this Apple view.
}

func (p *appleInlinePreviews) isVisible() bool {
	return p != nil && p.route != nil && p.grant != nil && p.grant.href != "" && p.route.Load() == p.grant
}

func (w *dexAppleWebView) workspaceURL() string {
	return dexGoString(w.view.Send(dexSel("URL")).Send(dexSel("absoluteString")))
}

func (w *dexAppleWebView) artifactRouteMatches() bool {
	if !w.previews.isVisible() {
		return false
	}
	origin, url := dexParseOrigin(w.workspaceURL())
	return origin == w.origin && url != nil && url.RequestURI() == w.previews.grant.href
}

func (w *dexAppleWebView) setArtifactPreviewRoute(grant *artifactPreviewRoute) {
	p := w.previews
	if p == nil || p.grant == grant {
		return
	}
	previous := p.grant
	p.clear()
	p.grant = grant
	if origin, _ := dexParseOrigin(w.workspaceURL()); previous == nil || previous.href == "" || origin != w.origin {
		return
	}
	// Notify the trusted SPA first so it can synchronously unmount its
	// frames. If it no longer listens, navigate any remaining Artifact
	// iframe to an empty page without detaching a React-owned DOM node.
	const revoke = `(() => {
		window.dispatchEvent(new CustomEvent('dex-native-artifact-visibility', {detail: false}));
		for (const frame of document.querySelectorAll('iframe[src^="dex-artifact:"]')) frame.src = 'about:blank';
	})()`
	w.view.Send(dexSel("evaluateJavaScript:completionHandler:"), dexNSString(revoke), objc.ID(0))
}

func (w *dexAppleWebView) handleArtifactPreviewMessage(raw string) bool {
	if w.previews == nil || len(raw) > 512 {
		return false
	}
	var msg struct {
		Op       string `json:"op"`
		URL      string `json:"url"`
		Instance string `json:"instance"`
	}
	if json.Unmarshal([]byte(raw), &msg) != nil || msg.Op != "armArtifactPreview" && msg.Op != "disarmArtifactPreview" {
		return false
	}
	id, err := uuid.Parse(msg.Instance)
	request, ok := parseArtifactPreviewURL(msg.URL)
	if err != nil || id.String() != msg.Instance || !ok {
		return true
	}
	if msg.Op == "disarmArtifactPreview" {
		if p := w.previews.permits[msg.Instance]; p != nil && p.url == msg.URL && p.stage == previewFetching {
			w.previews.remove(p)
		}
		return true
	}
	if !w.artifactRouteMatches() {
		return true
	}
	w.armArtifactPreview(msg.URL, msg.Instance, request)
	return true
}

func (w *dexAppleWebView) armArtifactPreview(raw, instance string, request artifactPreviewRequest) {
	previews := w.previews
	if previews.permits[instance] != nil {
		return
	}
	if len(previews.permits) >= maxArtifactPermits {
		w.artifactPreviewEvent("dex-artifact-preview-error", raw, instance, "unavailable")
		return
	}
	// Only the verified main document can arm a transfer over the host bridge.
	// The artifact iframe cannot start a network request, even for a valid URL.
	ctx, cancel := context.WithTimeout(context.Background(), artifactTransferTimeout)
	permit := &applePreviewPermit{url: raw, instance: instance, cancel: cancel}
	previews.permits[instance] = permit
	go func() {
		defer cancel()
		body, mime, err := previews.download(ctx, request.id, request.version, request.limit)
		code := ""
		switch {
		case errors.Is(err, ErrArtifactTooLarge) || int64(len(body)) > request.limit:
			code = "too_large"
		case err != nil || ctx.Err() != nil:
			code = "unavailable"
		case mime != "text/html":
			code = "not_html"
		}
		_ = dexOnAppleMain(func() {
			if dexWebViews[w.delegate] != w || !w.artifactRouteMatches() || previews.permits[instance] != permit {
				return
			}
			if code != "" {
				previews.remove(permit)
				w.artifactPreviewEvent("dex-artifact-preview-error", raw, instance, code)
				return
			}
			permit.body, permit.stage = body, previewReady
			// Once armed, identical canonical URLs are interchangeable. WebKit
			// does not identify the iframe in a scheme task, so a disarm cannot
			// revoke a ready permit that another pending frame of the same Version
			// may need. Expire unclaimed/canceled actions instead.
			permit.expiry = time.AfterFunc(artifactPermitLifetime, func() {
				_ = dexOnAppleMain(func() {
					if previews.permits[instance] == permit {
						previews.remove(permit)
					}
				})
			})
			w.artifactPreviewEvent("dex-artifact-preview-armed", raw, instance, "")
		})
	}()
}

func (w *dexAppleWebView) artifactPreviewEvent(name, raw, instance, code string) {
	detail := struct {
		URL      string `json:"url"`
		Instance string `json:"instance"`
		Code     string `json:"code,omitempty"`
	}{raw, instance, code}
	event, err := json.Marshal(struct {
		Name   string `json:"name"`
		Detail any    `json:"detail"`
	}{name, detail})
	if err == nil {
		w.command("hostEvent", string(event))
	}
}

func (p *appleInlinePreviews) find(url string, stage applePreviewStage) *applePreviewPermit {
	if p.isVisible() {
		for _, permit := range p.permits {
			if permit.url == url && permit.stage == stage {
				return permit
			}
		}
	}
	return nil
}

func (p *appleInlinePreviews) remove(permit *applePreviewPermit) {
	delete(p.permits, permit.instance)
	permit.cancel()
	if permit.expiry != nil {
		permit.expiry.Stop()
	}
	if permit.task != 0 {
		permit.task.Send(dexSel("release"))
		permit.task = 0
	}
	permit.body = nil
}

func (p *appleInlinePreviews) clear() {
	if p != nil {
		for _, permit := range p.permits {
			p.remove(permit)
		}
	}
}

func (w *dexAppleWebView) startArtifactPreview(task objc.ID, raw, method string) bool {
	if !strings.HasPrefix(raw, artifactPreviewScheme+":") {
		return false
	}
	permit := w.previews.find(raw, previewNavigating)
	if permit == nil || method != http.MethodGet || !w.artifactRouteMatches() {
		dexFailSchemeTask(task)
		return true
	}
	// All armed loads for the same immutable Version have passed validation.
	// The bytes belong to that Version, not to a particular DOM iframe instance.
	permit.task, permit.stage = task.Send(dexSel("retain")), previewResponded
	body := permit.body
	permit.body = nil
	if !dexRespondArtifact(task, body) && w.previews.permits[permit.instance] == permit {
		w.previews.remove(permit)
	}
	return true
}

func (p *appleInlinePreviews) stop(task objc.ID) bool {
	if p != nil {
		for _, permit := range p.permits {
			if permit.task == task {
				p.remove(permit)
				return true
			}
		}
	}
	return false
}
