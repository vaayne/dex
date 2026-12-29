package server

import (
	"context"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/automation"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
)

func (h *handler) automationService(ctx context.Context) *automation.Service {
	if user := accountID(ctx); user != "" {
		return h.Automations.ForUser(user)
	}
	return h.Automations
}

func automationBot(ctx context.Context, bot string) string {
	if accountID(ctx) != "" {
		return bot
	}
	return botID(ctx)
}

func (h *handler) ListAllAutomations(ctx context.Context, req api.ListAllAutomationsRequestObject) (api.ListAllAutomationsResponseObject, error) {
	botFilter := ""
	if req.Params.BotId != nil {
		botFilter = *req.Params.BotId
	}
	list, err := h.automationService(ctx).ListAll(ctx, botFilter)
	if err != nil {
		return nil, err
	}
	return api.ListAllAutomations200JSONResponse{Automations: list}, nil
}

func (h *handler) requireAccountBot(ctx context.Context, botID string) error {
	if user := accountID(ctx); user != "" && h.AccountDB != nil {
		if _, err := sqlc.New(h.AccountDB).HistoryWorkspace(ctx, sqlc.HistoryWorkspaceParams{UserID: user, BotID: botID}); err != nil {
			return err
		}
	}
	return nil
}

func (h *handler) ListAutomations(ctx context.Context, req api.ListAutomationsRequestObject) (api.ListAutomationsResponseObject, error) {
	if err := h.requireAccountBot(ctx, req.BotId); err != nil {
		return nil, err
	}
	list, err := h.automationService(ctx).List(ctx, automationBot(ctx, req.BotId))
	if err != nil {
		return nil, err
	}
	return api.ListAutomations200JSONResponse{Automations: list}, nil
}

func (h *handler) ListAutomationTargets(ctx context.Context, req api.ListAutomationTargetsRequestObject) (api.ListAutomationTargetsResponseObject, error) {
	rows, err := h.automationService(ctx).ListTargetCandidates(ctx, automationBot(ctx, req.BotId))
	if err != nil {
		return nil, err
	}
	targets := make([]api.AutomationTarget, 0, len(rows))
	for _, row := range rows {
		targets = append(targets, api.AutomationTarget{Id: row.ID, Title: row.Title, Main: row.ChannelKey == session.MainKey})
	}
	return api.ListAutomationTargets200JSONResponse{Targets: targets}, nil
}

func (h *handler) CreateAutomation(ctx context.Context, req api.CreateAutomationRequestObject) (api.CreateAutomationResponseObject, error) {
	if err := h.requireAccountBot(ctx, req.BotId); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errInvalid
	}
	a, err := h.automationService(ctx).Create(ctx, automationBot(ctx, req.BotId), *req.Body)
	if err != nil {
		return nil, err
	}
	return api.CreateAutomation201JSONResponse(a), nil
}

func (h *handler) PreviewSchedule(ctx context.Context, req api.PreviewScheduleRequestObject) (api.PreviewScheduleResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	times, err := h.automationService(ctx).Preview(req.Body.Schedule, req.Body.TimeZone)
	if err != nil {
		return nil, err
	}
	return api.PreviewSchedule200JSONResponse{NextRuns: times}, nil
}

func (h *handler) GetAutomation(ctx context.Context, req api.GetAutomationRequestObject) (api.GetAutomationResponseObject, error) {
	a, err := h.automationService(ctx).Get(ctx, automationBot(ctx, req.BotId), req.AutomationId)
	if err != nil {
		return nil, err
	}
	return api.GetAutomation200JSONResponse(a), nil
}

func (h *handler) UpdateAutomation(ctx context.Context, req api.UpdateAutomationRequestObject) (api.UpdateAutomationResponseObject, error) {
	if err := h.requireAccountBot(ctx, req.BotId); err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, errInvalid
	}
	a, err := h.automationService(ctx).Update(ctx, automationBot(ctx, req.BotId), req.AutomationId, *req.Body)
	if err != nil {
		return nil, err
	}
	return api.UpdateAutomation200JSONResponse(a), nil
}

func (h *handler) DeleteAutomation(ctx context.Context, req api.DeleteAutomationRequestObject) (api.DeleteAutomationResponseObject, error) {
	if err := h.automationService(ctx).Delete(ctx, automationBot(ctx, req.BotId), req.AutomationId); err != nil {
		return nil, err
	}
	return api.DeleteAutomation200JSONResponse(ok), nil
}

func (h *handler) RunAutomation(ctx context.Context, req api.RunAutomationRequestObject) (api.RunAutomationResponseObject, error) {
	run, err := h.automationService(ctx).RunNow(ctx, automationBot(ctx, req.BotId), req.AutomationId)
	if err != nil {
		return nil, err
	}
	return api.RunAutomation202JSONResponse(run), nil
}

func (h *handler) ListAutomationRuns(ctx context.Context, req api.ListAutomationRunsRequestObject) (api.ListAutomationRunsResponseObject, error) {
	runs, err := h.automationService(ctx).Runs(ctx, automationBot(ctx, req.BotId), req.AutomationId, -1)
	if err != nil {
		return nil, err
	}
	return api.ListAutomationRuns200JSONResponse{Runs: runs}, nil
}

func (h *handler) ListAutomationResults(ctx context.Context, req api.ListAutomationResultsRequestObject) (api.ListAutomationResultsResponseObject, error) {
	include := req.Params.IncludeDismissed != nil && *req.Params.IncludeDismissed
	results, err := h.automationService(ctx).Results(ctx, include)
	if err != nil {
		return nil, err
	}
	return api.ListAutomationResults200JSONResponse{Results: results}, nil
}

func (h *handler) ReadAutomationResult(ctx context.Context, req api.ReadAutomationResultRequestObject) (api.ReadAutomationResultResponseObject, error) {
	if err := h.automationService(ctx).ReadResult(ctx, req.RunId); err != nil {
		return nil, err
	}
	return api.ReadAutomationResult200JSONResponse(ok), nil
}

func (h *handler) DismissAutomationResult(ctx context.Context, req api.DismissAutomationResultRequestObject) (api.DismissAutomationResultResponseObject, error) {
	if err := h.automationService(ctx).DismissResult(ctx, req.RunId); err != nil {
		return nil, err
	}
	return api.DismissAutomationResult200JSONResponse(ok), nil
}
