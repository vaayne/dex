package server

import (
	"context"
	"encoding/json/v2"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func (h *handler) PreviewConversion(ctx context.Context, r api.PreviewConversionRequestObject) (api.PreviewConversionResponseObject, error) {
	p, err := h.Bots.PreviewConversion(ctx, r.BotId)
	return api.PreviewConversion200JSONResponse(p), err
}

func conversionReceipt(row sqlc.ProjectConversion) (api.ConversionReceipt, error) {
	out := api.ConversionReceipt{RequestId: row.RequestID, ProjectId: row.ProjectID, Phase: row.Phase}
	if err := json.Unmarshal([]byte(row.CurrentPreview), &out.Preview); err != nil {
		return out, err
	}
	out.Changed = out.Preview.Digest != row.PreviewDigest
	return out, nil
}

func (h *handler) ConfirmConversion(ctx context.Context, r api.ConfirmConversionRequestObject) (api.ConfirmConversionResponseObject, error) {
	if r.Body == nil {
		return nil, errInvalid
	}
	row, err := h.Bots.ConfirmConversion(ctx, r.Body.SourceId, r.RequestId, r.Body.Digest)
	if err != nil {
		return nil, err
	}
	receipt, err := conversionReceipt(row)
	return api.ConfirmConversion202JSONResponse(receipt), err
}

func (h *handler) GetConversion(ctx context.Context, r api.GetConversionRequestObject) (api.GetConversionResponseObject, error) {
	row, err := h.Bots.Conversion(ctx, r.RequestId)
	if err != nil {
		return nil, err
	}
	receipt, err := conversionReceipt(row)
	return api.GetConversion200JSONResponse(receipt), err
}

func (h *handler) CancelConversion(ctx context.Context, r api.CancelConversionRequestObject) (api.CancelConversionResponseObject, error) {
	row, err := h.Bots.CancelConversion(ctx, r.RequestId)
	if err != nil {
		return nil, err
	}
	receipt, err := conversionReceipt(row)
	return api.CancelConversion200JSONResponse(receipt), err
}
