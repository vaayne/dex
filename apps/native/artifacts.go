package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

// newIsolatedSession opens a session without a project. The current project is not copied: its path
// can be invalid on the Runner of the reused empty session.
func (s *workspaceShell) newIsolatedSession(cx *core.Scope, r nativeRoute) {
	botID := r.botID
	// Use the workspace lifetime, not cx.Context(): in NSGo, Scope.Context reads the
	// current event owner, which for a sidebar item is disposed on every store refresh.
	ctx := s.ctx
	go func() {
		var created api.Session
		err := s.client.doJSON(ctx, http.MethodPost, botPath(botID)+"/sessions", nil, &created)
		postCurrent(ctx, cx, func() {
			if errors.Is(err, errDexAuthRequired) {
				s.authExpired()
				return
			}
			if err != nil {
				cx.ShowAlert(core.AlertConfig{Title: locales.NewIsolatedSession(cx), Message: viewError(err),
					Actions: []core.AlertAction{{Label: locales.NavCancel(cx)}}}, nil)
				return
			}
			if created.Id > 0 {
				s.open(nativeRoute{kind: routeChat, botID: botID, sessionID: created.Id})
			}
		})
	}()
}

// saveArtifact saves a fixed Version. A legacy link names an upgraded file and has no ID.
func (s *workspaceShell) saveArtifact(botID, artifactID string, version int, legacyName string) {
	action := s.artifactAction
	report := func(err error) {
		if err != nil {
			action.cx.ShowAlert(core.AlertConfig{Title: locales.ArtifactSaveFailed(action.cx), Message: viewError(err),
				Actions: []core.AlertAction{{Label: locales.NavCancel(action.cx)}}}, nil)
		}
	}
	var data []byte
	var mimeType, name string
	action.run(func(ctx context.Context) error {
		var err error
		data, mimeType, name, err = s.client.DownloadArtifact(ctx, botID, artifactID, version, legacyName)
		return err
	}, func(err error) {
		if err != nil {
			report(err)
			return
		}
		action.cx.SaveFile(core.SaveOptions{Name: name, MIME: mimeType, Data: data}, func(_ bool, _ string, err error) { report(err) })
	})
}
