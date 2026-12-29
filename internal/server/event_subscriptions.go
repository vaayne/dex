package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

func (h *handler) GetEventSubscriptionSession(ctx context.Context, req api.GetEventSubscriptionSessionRequestObject) (api.GetEventSubscriptionSessionResponseObject, error) {
	view, err := h.PluginHost.EventSubscriptionSession(ctx, req.SubscriptionId)
	return api.GetEventSubscriptionSession200JSONResponse(view), err
}

func (h *handler) RetryEventSubscriptionBatch(ctx context.Context, req api.RetryEventSubscriptionBatchRequestObject) (api.RetryEventSubscriptionBatchResponseObject, error) {
	if _, err := h.PluginHost.EventSubscription(ctx, req.SubscriptionId); err != nil {
		return nil, err
	}
	if err := h.Sessions.RetryEventSessionForUser(ctx, req.SubscriptionId, accountID(ctx)); err != nil {
		return nil, err
	}
	subscription, err := h.PluginHost.EventSubscription(ctx, req.SubscriptionId)
	if err != nil {
		return nil, err
	}
	return api.RetryEventSubscriptionBatch200JSONResponse(subscription), nil
}
