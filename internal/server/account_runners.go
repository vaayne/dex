package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func localRunner(id string) bool { return strings.EqualFold(strings.TrimSpace(id), runner.LocalID) }

func memberTargetsLocalRunner(ctx context.Context, id string) bool {
	return requester(ctx).role != "admin" && localRunner(id)
}

func (h *accountHandler) ownedHostRunner(ctx context.Context, id string) (bool, error) {
	row, err := sqlc.New(h.AccountDB).GetRunner(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.Kind != string(runner.KindSSH) && row.Kind != string(runner.KindE2B) {
		return false, nil
	}
	if requester(ctx).role != "admin" {
		return false, account.ErrDenied
	}
	if row.OwnerID != accountID(ctx) {
		return false, sql.ErrNoRows
	}
	return true, nil
}

func (h *accountHandler) checkManagedRunnerAccess(ctx context.Context, id string, allowManagedAdmin bool) error {
	access, err := sqlc.New(h.AccountDB).RunnerAccess(ctx, sqlc.RunnerAccessParams{TargetID: id})
	if err != nil {
		return err
	}
	if access.ManagedTarget && (!allowManagedAdmin || requester(ctx).role != "admin") {
		return account.ErrDenied
	}
	if access.ManagementHost && requester(ctx).role != "admin" {
		return account.ErrDenied
	}
	return nil
}

func (h *accountHandler) IssueRunnerCode(ctx context.Context, req api.IssueRunnerCodeRequestObject) (api.IssueRunnerCodeResponseObject, error) {
	if memberTargetsLocalRunner(ctx, req.RunnerId) {
		return nil, account.ErrDenied
	}
	if err := h.checkManagedRunnerAccess(ctx, req.RunnerId, false); err != nil {
		return nil, err
	}
	code, err := h.Runners.IssuePersonalCode(ctx, accountID(ctx), req.RunnerId)
	if err != nil {
		return nil, err
	}
	return api.IssueRunnerCode200JSONResponse{Code: code}, nil
}

func (h *accountHandler) RevokeRunner(ctx context.Context, req api.RevokeRunnerRequestObject) (api.RevokeRunnerResponseObject, error) {
	if memberTargetsLocalRunner(ctx, req.RunnerId) {
		return nil, account.ErrDenied
	}
	if err := h.checkManagedRunnerAccess(ctx, req.RunnerId, false); err != nil {
		return nil, err
	}
	if err := h.Runners.RemovePersonalPairing(ctx, accountID(ctx), req.RunnerId, false); err != nil {
		return nil, err
	}
	return api.RevokeRunner200JSONResponse(ok), nil
}

func (h *accountHandler) DeleteRunner(ctx context.Context, req api.DeleteRunnerRequestObject) (api.DeleteRunnerResponseObject, error) {
	if memberTargetsLocalRunner(ctx, req.RunnerId) {
		return nil, account.ErrDenied
	}
	if err := h.checkManagedRunnerAccess(ctx, req.RunnerId, false); err != nil {
		return nil, err
	}
	if host, err := h.ownedHostRunner(ctx, req.RunnerId); err != nil {
		return nil, err
	} else if host {
		return h.handler.DeleteRunner(ctx, req)
	}
	if err := h.Runners.RemovePersonalPairing(ctx, accountID(ctx), req.RunnerId, true); err != nil {
		return nil, err
	}
	return api.DeleteRunner200JSONResponse(ok), nil
}

func (h *accountHandler) TestRunner(ctx context.Context, req api.TestRunnerRequestObject) (api.TestRunnerResponseObject, error) {
	user, id := accountID(ctx), req.RunnerId
	if localRunner(id) {
		if requester(ctx).role != "admin" {
			return nil, account.ErrDenied
		}
		req.RunnerId = runner.LocalID
		return h.handler.TestRunner(ctx, req)
	}
	if err := h.checkManagedRunnerAccess(ctx, id, true); err != nil {
		return nil, err
	}
	if host, err := h.ownedHostRunner(ctx, id); err != nil {
		return nil, err
	} else if host {
		return h.handler.TestRunner(ctx, req)
	}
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
	if localRunner(req.RunnerId) {
		if requester(ctx).role != "admin" {
			return nil, account.ErrDenied
		}
		return h.runnerResources(ctx, runner.LocalID, "")
	}
	if err := h.checkManagedRunnerAccess(ctx, req.RunnerId, true); err != nil {
		return nil, err
	}
	return h.runnerResources(ctx, req.RunnerId, accountID(ctx))
}

func (h *accountHandler) GetRunnerDesktop(ctx context.Context, req api.GetRunnerDesktopRequestObject) (api.GetRunnerDesktopResponseObject, error) {
	user, id := accountID(ctx), req.RunnerId
	if localRunner(id) {
		if requester(ctx).role != "admin" {
			return nil, account.ErrDenied
		}
		req.RunnerId = runner.LocalID
		return h.handler.GetRunnerDesktop(ctx, req)
	}
	if err := h.checkManagedRunnerAccess(ctx, id, true); err != nil {
		return nil, err
	}
	if h.Runners == nil {
		return api.GetRunnerDesktop200JSONResponse{Supported: false, Running: false}, nil
	}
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
	if memberTargetsLocalRunner(ctx, req.RunnerId) {
		return nil, account.ErrDenied
	}
	if err := h.checkManagedRunnerAccess(ctx, req.RunnerId, false); err != nil {
		return nil, err
	}
	if host, err := h.ownedHostRunner(ctx, req.RunnerId); err != nil {
		return nil, err
	} else if host {
		return h.handler.ForgetRunnerHostKey(ctx, req)
	}
	if err := h.Runners.CheckPersonalRunner(ctx, accountID(ctx), req.RunnerId); err != nil {
		return nil, err
	}
	return nil, runner.ErrInvalidConfig
}
