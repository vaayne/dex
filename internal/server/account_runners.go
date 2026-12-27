package server

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func (h *accountHandler) GetSystemStatus(ctx context.Context, _ api.GetSystemStatusRequestObject) (api.GetSystemStatusResponseObject, error) {
	if requester(ctx).role != "admin" {
		return nil, account.ErrDenied
	}
	return api.GetSystemStatus200JSONResponse{
		Version: h.Version, StartedAt: h.startedAt, State: api.SystemStatusStateIdle,
		UpdateChannel: "stable", Backups: []api.SystemBackup{},
	}, nil
}

func (h *accountHandler) IssueRunnerCode(ctx context.Context, req api.IssueRunnerCodeRequestObject) (api.IssueRunnerCodeResponseObject, error) {
	code, err := h.Runners.IssuePersonalCode(ctx, accountID(ctx), req.RunnerId)
	if err != nil {
		return nil, err
	}
	return api.IssueRunnerCode200JSONResponse{Code: code}, nil
}

func (h *accountHandler) RevokeRunner(ctx context.Context, req api.RevokeRunnerRequestObject) (api.RevokeRunnerResponseObject, error) {
	if err := h.Runners.RemovePersonalPairing(ctx, accountID(ctx), req.RunnerId, false); err != nil {
		return nil, err
	}
	return api.RevokeRunner200JSONResponse(ok), nil
}

func (h *accountHandler) DeleteRunner(ctx context.Context, req api.DeleteRunnerRequestObject) (api.DeleteRunnerResponseObject, error) {
	if err := h.Runners.RemovePersonalPairing(ctx, accountID(ctx), req.RunnerId, true); err != nil {
		return nil, err
	}
	return api.DeleteRunner200JSONResponse(ok), nil
}

func (h *accountHandler) TestRunner(ctx context.Context, req api.TestRunnerRequestObject) (api.TestRunnerResponseObject, error) {
	user, id := accountID(ctx), req.RunnerId
	client, err := h.Runners.PersonalConnection(ctx, user, id)
	switch {
	case errors.Is(err, runner.ErrUnavailable):
		return api.TestRunner200JSONResponse(runnerTestResultView(runner.TestResult{Error: "Outbound Machine is offline"})), nil
	case err != nil:
		return nil, err
	}
	info := client.Info()
	if err := h.Runners.CheckPersonalSession(ctx, user, id, client); err != nil {
		return nil, err
	}
	return api.TestRunner200JSONResponse(runnerTestResultView(runner.TestResult{OK: true, Platform: info.OS, Arch: info.Arch, Home: info.Home})), nil
}

func (h *accountHandler) GetRunnerResources(ctx context.Context, req api.GetRunnerResourcesRequestObject) (api.GetRunnerResourcesResponseObject, error) {
	return h.runnerResources(ctx, req.RunnerId, accountID(ctx))
}

func (h *accountHandler) GetRunnerDesktop(ctx context.Context, req api.GetRunnerDesktopRequestObject) (api.GetRunnerDesktopResponseObject, error) {
	user, id := accountID(ctx), req.RunnerId
	client, err := h.Runners.PersonalConnection(ctx, user, id)
	switch {
	case errors.Is(err, runner.ErrUnavailable):
		return api.GetRunnerDesktop200JSONResponse(runnerDesktopView(outbound.Desktop{Hint: "The Runner is offline."})), nil
	case err != nil:
		return nil, err
	}
	status, err := client.DesktopStatus(ctx)
	if err != nil {
		return nil, err
	}
	if err := h.Runners.CheckPersonalSession(ctx, user, id, client); err != nil {
		return nil, err
	}
	return api.GetRunnerDesktop200JSONResponse(runnerDesktopView(status)), nil
}

func (h *accountHandler) ForgetRunnerHostKey(ctx context.Context, req api.ForgetRunnerHostKeyRequestObject) (api.ForgetRunnerHostKeyResponseObject, error) {
	if err := h.Runners.CheckPersonalRunner(ctx, accountID(ctx), req.RunnerId); err != nil {
		return nil, err
	}
	return nil, runner.ErrInvalidConfig
}
