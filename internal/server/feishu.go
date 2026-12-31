package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

func (h *handler) SetFeishu(ctx context.Context, req api.SetFeishuRequestObject) (api.SetFeishuResponseObject, error) {
	var transport string
	if req.Body.Transport != nil {
		transport = string(*req.Body.Transport)
	}
	view, err := h.Feishu.Set(ctx, req.ChannelId, req.Body.AppId, req.Body.AppSecret, req.Body.Brand, req.Body.Reactions, transport, req.Body.Webhook)
	if err != nil {
		return nil, err
	}
	return api.SetFeishu200JSONResponse(view), nil
}
func (h *handler) DeleteFeishu(ctx context.Context, req api.DeleteFeishuRequestObject) (api.DeleteFeishuResponseObject, error) {
	if err := h.Feishu.Delete(ctx, req.ChannelId); err != nil {
		return nil, err
	}
	return api.DeleteFeishu200JSONResponse(ok), nil
}
func (h *handler) BeginFeishu(ctx context.Context, req api.BeginFeishuRequestObject) (api.BeginFeishuResponseObject, error) {
	view, err := h.Feishu.Begin(ctx, req.ChannelId, req.Body.Brand)
	if err != nil {
		return nil, err
	}
	return api.BeginFeishu200JSONResponse(view), nil
}
func (h *handler) PollFeishu(ctx context.Context, req api.PollFeishuRequestObject) (api.PollFeishuResponseObject, error) {
	view, err := h.Feishu.Poll(ctx, req.ChannelId, req.Body.Session)
	if err != nil {
		return nil, err
	}
	return api.PollFeishu200JSONResponse(view), nil
}
