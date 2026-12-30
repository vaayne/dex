package server

import (
	"context"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/bot"
)

func (h *handler) ListProjects(ctx context.Context, _ api.ListProjectsRequestObject) (api.ListProjectsResponseObject, error) {
	projects, err := h.Bots.ListProjects(ctx)
	return api.ListProjects200JSONResponse{Projects: projects}, err
}

func (h *handler) GetProject(ctx context.Context, r api.GetProjectRequestObject) (api.GetProjectResponseObject, error) {
	p, err := h.Bots.Project(ctx, r.ProjectId)
	return api.GetProject200JSONResponse(p), err
}

func (h *handler) CreateProject(ctx context.Context, r api.CreateProjectRequestObject) (api.CreateProjectResponseObject, error) {
	b := r.Body
	if b == nil {
		return nil, errInvalid
	}
	p, err := h.Bots.CreateProject(ctx, b.RequestId, bot.ProjectPatch{Name: &b.Name, Icon: b.Icon, Description: b.Description, Instructions: b.Instructions, Workdir: b.Workdir})
	return api.CreateProject201JSONResponse(p), err
}

func (h *handler) UpdateProject(ctx context.Context, r api.UpdateProjectRequestObject) (api.UpdateProjectResponseObject, error) {
	b := r.Body
	if b == nil {
		return nil, errInvalid
	}
	p, err := h.Bots.UpdateProject(ctx, r.ProjectId, bot.ProjectPatch{Name: b.Name, Icon: b.Icon, Description: b.Description, Instructions: b.Instructions, Workdir: b.Workdir})
	return api.UpdateProject200JSONResponse(p), err
}

func (h *handler) ListDirectories(ctx context.Context, req api.ListDirectoriesRequestObject) (api.ListDirectoriesResponseObject, error) {
	id := "default"
	if req.Params.BotId != nil && strings.TrimSpace(*req.Params.BotId) != "" {
		id = strings.TrimSpace(*req.Params.BotId)
		if _, err := h.Bots.Bot(ctx, id); err != nil {
			return nil, err
		}
	}
	listing, err := h.Sessions.ListDirectories(ctx, id, deref(req.Params.RunnerId), req.Params.Path)
	if err != nil {
		return nil, err
	}
	return api.ListDirectories200JSONResponse(listing), nil
}

func (h *handler) ListRecentProjects(ctx context.Context, req api.ListRecentProjectsRequestObject) (api.ListRecentProjectsResponseObject, error) {
	projects, err := h.Sessions.RecentProjects(ctx, botID(ctx), deref(req.Params.RunnerId))
	if err != nil {
		return nil, err
	}
	return api.ListRecentProjects200JSONResponse{Projects: projects}, nil
}
