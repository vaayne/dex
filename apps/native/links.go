package main

import (
	"context"
	"net/url"
	"strings"

	"github.com/nsgo-dev/nsgo/base/textview"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/recally-io/dex/apps/native/locales"
)

func handleMarkdownLink(cx *core.Scope, rawURL string, navigate func(nativeRoute)) {
	if route, ok := parseNativeRoute(rawURL); ok {
		navigate(route)
		return
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Scheme != "http" && u.Scheme != "https" {
		return
	}
	cx.ShowAlert(core.AlertConfig{
		Title: locales.NavExternalTitle(cx), Message: locales.NavExternalMessage(cx, u.Host), Cancelable: true,
		Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}, {Label: locales.NavOpenBrowser(cx)}},
	}, func(index int) {
		if index == 1 && cx.Context().Err() == nil {
			cx.OpenURL(rawURL, nil)
		}
	})
}

func parseArtifactLink(raw string) (botID, name string, ok bool) {
	u, err := url.ParseRequestURI(raw)
	if err != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return "", "", false
	}
	parts := strings.Split(u.EscapedPath(), "/")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "api" || parts[2] != "bots" || parts[4] != "artifacts" {
		return "", "", false
	}
	name, err = url.PathUnescape(parts[5])
	return parts[3], name, err == nil && notificationSegment(parts[3]) && validArtifactName(name)
}

func (s *workspaceShell) saveArtifact(botID, name string) {
	action := s.artifactAction
	report := func(err error) {
		if err != nil {
			action.cx.ShowAlert(core.AlertConfig{Title: locales.ArtifactSaveFailed(action.cx), Message: viewError(err),
				Actions: []core.AlertAction{{Label: locales.NavCancel(action.cx)}}}, nil)
		}
	}
	var data []byte
	var mimeType string
	action.run(func(ctx context.Context) error {
		var err error
		data, mimeType, err = s.client.DownloadArtifact(ctx, botID, name)
		return err
	}, func(err error) {
		if err != nil {
			report(err)
			return
		}
		action.cx.SaveFile(core.SaveOptions{Name: name, MIME: mimeType, Data: data}, func(_ bool, _ string, err error) { report(err) })
	})
}

func (s *workspaceShell) markdown(cx *core.Scope, text func() string, streaming bool) core.Node {
	return ui.TextView{MarkdownFunc: text, Options: textview.Options{Streaming: streaming}, Selectable: true, OpenLinks: false,
		OnLinkPress: func(e textview.LinkPressEvent) {
			if bot, name, ok := parseArtifactLink(e.URL); ok {
				s.saveArtifact(bot, name)
				return
			}
			handleMarkdownLink(cx, e.URL, s.open)
		},
		CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction}},
	}
}
