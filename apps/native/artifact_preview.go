//go:build !js

package main

import (
	"context"
	"errors"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/vaayne/dex/apps/native/internal/webview"
	"github.com/vaayne/dex/apps/native/locales"
)

// artifactViewer belongs to one mounted workspace, not the reusable Web host.
// A request's context invalidates both a pending transfer and any late view event.
type artifactViewer struct {
	cx      *core.Scope
	ctx     context.Context
	content *core.Signal[*artifactViewerContent]
	cancel  context.CancelFunc
}

type artifactViewerContent struct {
	name, problem string
	html          []byte
}

func newArtifactViewer(cx *core.Scope) *artifactViewer {
	viewer := &artifactViewer{cx: cx, ctx: cx.Context(), content: core.NewSignal[*artifactViewerContent](cx, nil)}
	cx.Cleanup(viewer.cancelRequest)
	return viewer
}

func (v *artifactViewer) cancelRequest() {
	if v.cancel != nil {
		v.cancel()
		v.cancel = nil
	}
}

func (v *artifactViewer) close() {
	v.cancelRequest()
	v.content.Set(nil)
}

func (v *artifactViewer) open() bool { return v.content.Get() != nil }

func artifactViewerSupported(cx *core.Scope) bool {
	switch cx.Env().OS() {
	case core.OSMacOS:
		return webview.SupportsArtifactViewer("darwin", "")
	case core.OSIOS:
		return webview.SupportsArtifactViewer("ios", cx.Env().OSVersion().String())
	case core.OSAndroid:
		return webview.SupportsArtifactViewer("android", "")
	case core.OSWindows, core.OSLinux, core.OSWeb:
		return false
	}
	return false
}

func (s *workspaceShell) previewArtifact(artifactID string, version int) {
	v := s.artifactViewer
	if !artifactViewerSupported(v.cx) || !validArtifactVersion(artifactID, version) ||
		(s.switcherOpen != nil && s.switcherOpen.GetUntracked()) {
		return
	}
	v.cancelRequest()
	ctx, cancel := context.WithCancel(v.ctx)
	v.cancel = cancel
	v.content.Set(&artifactViewerContent{})
	go func() {
		html, contentType, name, err := s.client.DownloadArtifactLimited(ctx, "", artifactID, version, "", webview.ArtifactPreviewLimit)
		postCurrent(ctx, v.cx, func() {
			content := &artifactViewerContent{name: name}
			switch {
			case errors.Is(err, errDexAuthRequired):
				v.close()
				s.authExpired()
				return
			case errors.Is(err, webview.ErrArtifactTooLarge):
				content.problem = "This artifact exceeds the 5 MiB preview limit. Use Download instead."
			case err != nil:
				content.problem = "The artifact is unavailable."
			case contentType != "text/html":
				content.problem = "This artifact is not HTML. Use Download instead."
			default:
				content.html = html
			}
			v.content.Set(content)
		})
	}()
}

func (v *artifactViewer) dialog(cx *core.Scope) core.Node {
	colors := ui.ColorsOf(cx)
	return nativeDialog{
		Open: v.open, OnOpenChange: func(open bool, _ base.Reason) {
			if !open {
				v.close()
			}
		},
		Bare: true, Label: locales.Artifacts(cx), TestID: "artifact-preview-dialog",
		StyleFunc: func() core.Style {
			env := cx.Env()
			window, safe := env.Window(), env.SafeArea()
			if ui.Touch(cx) {
				return core.Style{Height: core.Pt(max(0, window.Height-safe.Top-8)), Padding: core.Edges{Left: safe.Left, Right: safe.Right, Bottom: safe.Bottom}, Background: cx.Palette().Background}
			}
			inset := 2 * max(core.Points(20), desktop.TitleBar(cx).Top)
			return core.Style{
				Width: core.Pt(max(0, min(1120, window.Width-inset))), Height: core.Pt(max(0, window.Height-inset)),
				Background: cx.Palette().Background,
			}
		},
		Children: []core.Node{
			core.View{
				Style:     core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 8, Padding: core.Edges{Left: 12, Right: 4}, FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}},
				StyleFunc: func() core.Style { return core.Style{BorderColor: cx.Palette().Border} },
				Children: []core.Node{
					core.Text{Role: core.RoleHeader, MaxLines: 1, ContentFunc: func() string {
						if content := v.content.Get(); content != nil && content.name != "" {
							return content.name
						}
						return locales.Artifacts(cx)
					}, Style: ui.TypeTitle.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), TextOverflow: core.EllipsizeTail})},
					ui.IconButton{TestID: "close-artifact-preview", Icon: lucide.X, Label: locales.NavCancel(cx), Size: 44, IconSize: 16, OnPress: v.close},
				},
			},
			core.Dynamic(func(inner *core.Scope) core.Node {
				content := v.content.Get()
				if content == nil {
					return nil
				}
				if content.problem != "" || content.html == nil {
					text := core.Text{Style: ui.TypeBody, StyleFunc: ui.Colored(colors.Muted)}
					if content.problem != "" {
						text.TestID, text.Content = "artifact-preview-problem", content.problem
					} else {
						text.Content = locales.Loading(inner)
					}
					return core.View{Style: ui.FillRest.Merge(core.Style{Padding: core.All(16), AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter}), Children: []core.Node{text}}
				}
				return webview.ArtifactPreview(inner, content.html, func() {
					if v.content.GetUntracked() == content {
						v.content.Set(&artifactViewerContent{name: content.name, problem: "This artifact could not be previewed. Use Download instead."})
					}
				})
			}),
		},
	}
}
