package server

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
)

func (h *accountHandler) runnerBotAccess(ctx context.Context, bot string) (string, error) {
	q := sqlc.New(h.AccountDB)
	user := accountID(ctx)
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: bot})
	if err != nil {
		return "", err
	}
	return q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: user, RuntimeID: runtime})
}

func (h *accountHandler) ListBotRunners(ctx context.Context, req api.ListBotRunnersRequestObject) (api.ListBotRunnersResponseObject, error) {
	access, err := h.runnerBotAccess(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	user := accountID(ctx)
	rows, err := sqlc.New(h.AccountDB).ListPersonalRunnerChoices(ctx, user)
	if err != nil {
		return nil, err
	}
	choices := make([]engine.RunnerInfo, 0, len(rows))
	for _, row := range rows {
		status := "available"
		_, err := h.Runners.PersonalConnection(ctx, user, row.ID)
		switch {
		case errors.Is(err, runner.ErrUnavailable):
			status = "offline"
		case errors.Is(err, sql.ErrNoRows), errors.Is(err, runner.ErrRunnerCredential), errors.Is(err, runner.ErrRunnerQuarantined):
			continue
		case err != nil:
			return nil, err
		}
		choices = append(choices, engine.RunnerInfo{ID: row.ID, Name: row.Name, Kind: string(runner.KindRunner), Description: row.Description, Status: status})
	}
	return api.ListBotRunners200JSONResponse{Runners: choices}, h.recheckRunnerBotAccess(ctx, req.BotId, access)
}

func (h *accountHandler) recheckRunnerBotAccess(ctx context.Context, bot, access string) error {
	current, err := h.runnerBotAccess(ctx, bot)
	if err != nil {
		return err
	}
	if current != access {
		return account.ErrDenied
	}
	return nil
}

func accountProjectRunner(id *string) (string, error) {
	selected := strings.TrimSpace(deref(id))
	if selected == "" || selected == runner.LocalID {
		return "", account.ErrDenied
	}
	return selected, nil
}

func (h *accountHandler) ListDirectories(ctx context.Context, req api.ListDirectoriesRequestObject) (api.ListDirectoriesResponseObject, error) {
	id, err := accountProjectRunner(req.Params.RunnerId)
	if err != nil {
		return nil, err
	}
	bot := strings.TrimSpace(deref(req.Params.BotId))
	if bot == "" {
		bot = requester(ctx).defaultBotID
	}
	access, err := h.runnerBotAccess(ctx, bot)
	if err != nil {
		return nil, err
	}
	listing, err := h.Runners.PersonalDirectories(ctx, accountID(ctx), id, req.Params.Path)
	if err != nil {
		return nil, err
	}
	return api.ListDirectories200JSONResponse(listing), h.recheckRunnerBotAccess(ctx, bot, access)
}

func (h *accountHandler) ListRecentProjects(ctx context.Context, req api.ListRecentProjectsRequestObject) (api.ListRecentProjectsResponseObject, error) {
	id, err := accountProjectRunner(req.Params.RunnerId)
	if err != nil {
		return nil, err
	}
	access, err := h.runnerBotAccess(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	projects, err := h.Runners.PersonalRecentProjects(ctx, accountID(ctx), req.BotId, id)
	if err != nil {
		return nil, err
	}
	return api.ListRecentProjects200JSONResponse{Projects: projects}, h.recheckRunnerBotAccess(ctx, req.BotId, access)
}
