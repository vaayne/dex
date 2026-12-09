package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/recally-io/dex/apps/native/locales"
	"github.com/recally-io/dex/internal/api"
)

func (s *workspaceShell) newIsolatedSession(cx *core.Scope, r nativeRoute) {
	botID := r.botID
	ctx := cx.Context()
	go func() {
		var source api.Session
		var err error
		if r.sessionID > 0 {
			source, err = s.client.GetSession(ctx, botID, r.sessionID)
		} else {
			source, err = s.client.GetMainSession(ctx, botID)
		}
		var created api.Session
		if err == nil {
			err = s.client.doJSON(ctx, http.MethodPost, botPath(botID)+"/sessions", nil, &created)
		}
		if err == nil && created.Id > 0 {
			err = s.client.doJSON(ctx, http.MethodPut, sessionPath(botID, created.Id)+"/project", api.SetSessionProjectJSONRequestBody{Cwd: source.Cwd}, nil)
		}
		cx.Post(func() {
			if ctx.Err() != nil {
				return
			}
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
