package server

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/change"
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
	choices := make([]engine.RunnerInfo, 0, len(rows)+1)
	var defaultID string
	if requester(ctx).role == "admin" {
		bot, err := sqlc.New(h.AccountDB).GetBot(ctx, req.BotId)
		if err != nil {
			return nil, err
		}
		if bot.OwnerID == user {
			defaultID = cmp.Or(bot.RunnerID, runner.LocalID)
			choices = append(choices, engine.RunnerInfo{
				ID: runner.LocalID, Name: runner.LocalID, Kind: string(runner.KindLocal), Status: "available", Default: defaultID == runner.LocalID,
			})
			if h.Settings != nil {
				host, err := h.Settings.OwnedHostRunners(ctx, user)
				if err != nil {
					return nil, err
				}
				for _, r := range host {
					choices = append(choices, engine.RunnerInfo{
						ID: r.ID, Name: r.Name, Kind: string(r.Kind), Description: r.Description, Status: "available", Default: r.ID == defaultID,
					})
				}
			}
		}
	}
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
		choices = append(choices, engine.RunnerInfo{ID: row.ID, Name: row.Name, Kind: string(runner.KindRunner), Description: row.Description, Status: status, Default: row.ID == defaultID})
	}
	for i := range choices {
		if choices[i].Default && i != 0 {
			def := choices[i]
			copy(choices[1:i+1], choices[0:i])
			choices[0] = def
			break
		}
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

func (h *accountHandler) ListDirectories(ctx context.Context, req api.ListDirectoriesRequestObject) (api.ListDirectoriesResponseObject, error) {
	id := strings.TrimSpace(deref(req.Params.RunnerId))
	bot := strings.TrimSpace(deref(req.Params.BotId))
	if bot == "" {
		bot = requester(ctx).defaultBotID
	}
	if id == "" && requester(ctx).role == "admin" {
		if row, err := sqlc.New(h.AccountDB).GetBot(ctx, bot); err == nil && row.RunnerID != "" {
			id = row.RunnerID
		}
	}
	host := id == "" || strings.EqualFold(id, runner.LocalID)
	if host && requester(ctx).role != "admin" {
		return nil, account.ErrDenied
	}
	if !host {
		if err := h.checkManagedRunnerAccess(ctx, id, false); err != nil {
			return nil, err
		}
	}
	access, err := h.runnerBotAccess(ctx, bot)
	if err != nil {
		return nil, err
	}
	var listing runner.DirectoryListing
	switch {
	case host:
		listing, err = h.listHostDirectories(ctx, bot, req.Params.Path)
	case requester(ctx).role == "admin" && h.Envs != nil:
		if saved, rErr := sqlc.New(h.AccountDB).GetRunner(ctx, id); rErr == nil && saved.OwnerID == accountID(ctx) &&
			(saved.Kind == string(runner.KindSSH) || saved.Kind == string(runner.KindE2B)) {
			handle, oErr := h.Envs.Open(ctx, bot, id)
			if oErr != nil {
				return nil, oErr
			}
			defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
			listing, err = runner.ListDirectories(ctx, handle, req.Params.Path)
		} else {
			listing, err = h.Runners.PersonalDirectories(ctx, accountID(ctx), id, req.Params.Path)
		}
	default:
		listing, err = h.Runners.PersonalDirectories(ctx, accountID(ctx), id, req.Params.Path)
	}
	if err != nil {
		return nil, err
	}
	return api.ListDirectories200JSONResponse(listing), h.recheckRunnerBotAccess(ctx, bot, access)
}

func (h *accountHandler) listHostDirectories(ctx context.Context, bot string, path *string) (runner.DirectoryListing, error) {
	user := accountID(ctx)
	q := sqlc.New(h.AccountDB)
	runtime, err := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: user, BotID: bot})
	if err != nil {
		return runner.DirectoryListing{}, err
	}
	visible, err := runner.HostDirectoryPolicy(h.DataDir)
	if err != nil {
		return runner.DirectoryListing{}, err
	}
	workspace := h.DataDir
	if user != "owner" {
		workspace = filepath.Join(workspace, "users", user)
	}
	handle, err := runner.NewLocalProvider(workspace, h.SSHHome).Open(ctx, runtime, runner.LocalID)
	if err != nil {
		return runner.DirectoryListing{}, err
	}
	defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
	return runner.ListVisibleDirectories(ctx, handle, path, visible)
}

func (h *accountHandler) ListRecentProjects(ctx context.Context, req api.ListRecentProjectsRequestObject) (api.ListRecentProjectsResponseObject, error) {
	id := strings.TrimSpace(deref(req.Params.RunnerId))
	if id == "" && requester(ctx).role == "admin" {
		if row, err := sqlc.New(h.AccountDB).GetBot(ctx, req.BotId); err == nil && row.RunnerID != "" {
			id = row.RunnerID
		}
	}
	host := id == "" || strings.EqualFold(id, runner.LocalID)
	if host && requester(ctx).role != "admin" {
		return nil, account.ErrDenied
	}
	if !host {
		if err := h.checkManagedRunnerAccess(ctx, id, false); err != nil {
			return nil, err
		}
	}
	access, err := h.runnerBotAccess(ctx, req.BotId)
	if err != nil {
		return nil, err
	}
	var projects []string
	switch {
	case host:
		chat, err := h.AccountChat(accountID(ctx))
		if err != nil {
			return nil, err
		}
		projects, err = chat.LocalRecentProjects(ctx, req.BotId)
		if err != nil {
			return nil, err
		}
	case requester(ctx).role == "admin":
		if saved, rErr := sqlc.New(h.AccountDB).GetRunner(ctx, id); rErr == nil && saved.OwnerID == accountID(ctx) &&
			(saved.Kind == string(runner.KindSSH) || saved.Kind == string(runner.KindE2B)) {
			if strings.TrimSpace(deref(req.Params.RunnerId)) == "" {
				projects, err = sqlc.New(h.AccountDB).ListRecentProjects(ctx, req.BotId)
			} else {
				projects, err = sqlc.New(h.AccountDB).ListAccountRecentProjects(ctx, sqlc.ListAccountRecentProjectsParams{UserID: accountID(ctx), BotID: req.BotId, RunnerID: id})
			}
		} else {
			projects, err = h.Runners.PersonalRecentProjects(ctx, accountID(ctx), req.BotId, id)
		}
	default:
		projects, err = h.Runners.PersonalRecentProjects(ctx, accountID(ctx), req.BotId, id)
	}
	if err != nil {
		return nil, err
	}
	return api.ListRecentProjects200JSONResponse{Projects: projects}, h.recheckRunnerBotAccess(ctx, req.BotId, access)
}

func (h *accountHandler) SetSessionRunner(ctx context.Context, req api.SetSessionRunnerRequestObject) (api.SetSessionRunnerResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	out, err := h.setAccountSessionLocation(ctx, req.BotId, req.SessionId, account.SessionLocation{
		Runner: req.Body.RunnerId, Cwd: deref(req.Body.Cwd), ExpectedHost: req.Body.ExpectedEffectiveRunnerId, SwitchRunner: true,
	})
	return api.SetSessionRunner200JSONResponse(out), err
}

func (h *accountHandler) SetSessionProject(ctx context.Context, req api.SetSessionProjectRequestObject) (api.SetSessionProjectResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	out, err := h.setAccountSessionLocation(ctx, req.BotId, req.SessionId, account.SessionLocation{
		Cwd: req.Body.Cwd, ExpectedRunner: req.Body.ExpectedRunnerId, ExpectedHost: req.Body.ExpectedEffectiveRunnerId,
	})
	return api.SetSessionProject200JSONResponse(out), err
}

func (h *accountHandler) setAccountSessionLocation(ctx context.Context, bot string, id int64, location account.SessionLocation) (api.Session, error) {
	user := accountID(ctx)
	chat, err := h.AccountChat(user)
	if err != nil {
		return api.Session{}, err
	}
	if err := chat.SetSessionLocation(ctx, h.Runners, bot, id, location); err != nil {
		return api.Session{}, err
	}
	h.Changes.PublishFor(user, change.TopicSessions)
	return h.accountSession(ctx, bot, id)
}

func (h *accountHandler) ResetBotRunner(ctx context.Context, req api.ResetBotRunnerRequestObject) (api.ResetBotRunnerResponseObject, error) {
	if _, err := h.runnerBotAccess(ctx, req.BotId); err != nil {
		return nil, err
	}
	user := accountID(ctx)
	chat, err := h.AccountChat(user)
	if err != nil {
		return nil, err
	}
	if err := chat.ResetRunner(ctx, h.Runners, req.BotId); err != nil {
		return nil, err
	}
	h.Changes.PublishFor(user, change.TopicSessions)
	return api.ResetBotRunner200JSONResponse(ok), nil
}
