//go:build !js

package main

import (
	"context"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/vaayne/dex/apps/native/locales"
)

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
