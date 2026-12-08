package main

import (
	"net/url"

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

func (s *workspaceShell) markdown(cx *core.Scope, text func() string, streaming bool) core.Node {
	return ui.TextView{MarkdownFunc: text, Options: textview.Options{Streaming: streaming}, Selectable: true, OpenLinks: false,
		OnLinkPress:      func(e textview.LinkPressEvent) { handleMarkdownLink(cx, e.URL, s.open) },
		CodeBlockActions: []textview.CodeAction{{ID: textview.CopyAction}},
	}
}
