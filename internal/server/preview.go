package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/runner"
)

var previewsDisabled = api.Error{Error: "Start Dex with --require-token to use previews."}

func previewView(p runner.Preview) api.Preview {
	return api.Preview{Id: p.ID, Source: p.Source, Target: p.Target, Port: p.Port, LocalPort: p.LocalPort}
}

func (h *handler) ListPreviews(context.Context, api.ListPreviewsRequestObject) (api.ListPreviewsResponseObject, error) {
	if h.Token == "" || h.Runners == nil {
		return api.ListPreviewsdefaultJSONResponse{StatusCode: 403, Body: previewsDisabled}, nil
	}
	list := api.ListPreviews200JSONResponse{}
	for _, p := range h.Runners.Previews() {
		list = append(list, previewView(p))
	}
	return list, nil
}

func (h *handler) CreatePreview(ctx context.Context, r api.CreatePreviewRequestObject) (api.CreatePreviewResponseObject, error) {
	if h.Token == "" || h.Runners == nil {
		return api.CreatePreviewdefaultJSONResponse{StatusCode: 403, Body: previewsDisabled}, nil
	}
	p, err := h.Runners.CreatePreview(ctx, r.Body.Source, r.Body.Target, r.Body.Port)
	if err != nil {
		return api.CreatePreviewdefaultJSONResponse{StatusCode: 400, Body: api.Error{Error: err.Error()}}, nil //nolint:nilerr // Return the failure as an API response.
	}
	return api.CreatePreview201JSONResponse(previewView(p)), nil
}

func (h *handler) StopPreview(ctx context.Context, r api.StopPreviewRequestObject) (api.StopPreviewResponseObject, error) {
	if h.Token == "" || h.Runners == nil {
		return api.StopPreviewdefaultJSONResponse{StatusCode: 403, Body: previewsDisabled}, nil
	}
	h.Runners.StopPreview(ctx, r.Id)
	return api.StopPreview204Response{}, nil
}
