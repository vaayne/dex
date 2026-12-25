package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

var previewsDisabled = api.Error{Error: "Start Dex with --require-token to configure HTTPS previews."}

func (h *handler) GetPreviewSettings(context.Context, api.GetPreviewSettingsRequestObject) (api.GetPreviewSettingsResponseObject, error) {
	if h.Token == "" || h.Settings == nil || h.Settings.Previews == nil {
		return api.GetPreviewSettingsdefaultJSONResponse{StatusCode: 403, Body: previewsDisabled}, nil
	}
	return api.GetPreviewSettings200JSONResponse{Domain: h.Settings.Previews.Config().Domain}, nil
}

func (h *handler) SetPreviewSettings(ctx context.Context, r api.SetPreviewSettingsRequestObject) (api.SetPreviewSettingsResponseObject, error) {
	if h.Token == "" || h.Settings == nil || h.Settings.Previews == nil {
		return api.SetPreviewSettingsdefaultJSONResponse{StatusCode: 403, Body: previewsDisabled}, nil
	}
	req, ok := ctx.Value(mcpOAuthRequestKey{}).(mcpOAuthOrigin)
	if !ok || req.origin != "https://"+req.host {
		return api.SetPreviewSettingsdefaultJSONResponse{StatusCode: 403, Body: api.Error{Error: "Save from the HTTPS Dex console."}}, nil
	}
	if err := h.Settings.SetPreview(ctx, r.Body.Domain, req.origin); err != nil {
		return nil, err
	}
	return api.SetPreviewSettings204Response{}, nil
}
