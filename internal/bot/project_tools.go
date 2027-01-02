package bot

import (
	"context"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

type projectArgs struct {
	Project      string          `json:"project"`
	RequestID    *string         `json:"requestId"`
	Name         *string         `json:"name"`
	Icon         *string         `json:"icon"`
	Instructions *string         `json:"instructions"`
	Description  *string         `json:"description"`
	Workdir      *ProjectWorkdir `json:"workdir"`
}

type projectSummary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func projectSummaries(projects []Project) []projectSummary {
	out := make([]projectSummary, len(projects))
	for i, p := range projects {
		out[i] = projectSummary{ID: p.ID, Name: p.Name}
	}
	return out
}

func (t *Tools) project(ctx context.Context, c engine.TaskContext, name string, read bool, a projectArgs) (any, error) {
	if t == nil {
		return nil, errBotsUnavailable
	}
	var (
		allowUpdate session.ProjectUpdateAccess
		err         error
	)
	if name == "project_update" {
		allowUpdate, err = t.Sessions.ToolProjectUpdateCaller(ctx, c)
	} else {
		err = t.Sessions.ToolBotCaller(ctx, c, !read)
	}
	if err != nil {
		return nil, err
	}
	patch := ProjectPatch{Name: a.Name, Icon: a.Icon, Description: a.Description, Instructions: a.Instructions, Workdir: a.Workdir}
	if name == "project_create" {
		if a.RequestID == nil {
			return nil, ErrInvalid
		}
		return t.Bots.CreateProject(ctx, a.RequestID, patch)
	}
	projects, err := t.Bots.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	if name == "project_list" {
		return map[string]any{"projects": projectSummaries(projects)}, nil
	}
	ref := strings.TrimSpace(a.Project)
	var matches []Project
	for _, p := range projects {
		if p.ID == ref {
			matches = []Project{p}
			break
		}
		if strings.EqualFold(p.Name, ref) {
			matches = append(matches, p)
		}
	}
	switch len(matches) {
	case 0:
		return nil, ErrNotFound
	case 1:
		if read {
			return matches[0], nil
		}
		targetID := matches[0].ID
		if err := allowUpdate.Allow(targetID); err != nil {
			return nil, err
		}
		return t.Bots.updateProject(ctx, targetID, patch, func(ctx context.Context, q *sqlc.Queries) error {
			access, err := t.Sessions.ToolProjectUpdateCallerIn(ctx, q, c)
			if err != nil {
				return err
			}
			return access.Allow(targetID)
		})
	default:
		if !read && !slices.ContainsFunc(matches, func(p Project) bool { return allowUpdate.Allow(p.ID) == nil }) {
			return nil, allowUpdate.Allow(matches[0].ID)
		}
		return map[string]any{"candidates": projectSummaries(matches)}, nil
	}
}

func projectTool(botID string, cli engine.CLITools, h Handlers, name string, read bool, description string, required ...string) *durable.ToolRegistration {
	str := map[string]any{"type": "string"}
	fields := map[string]any{}
	schema := map[string]any{"type": "object", "properties": fields, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	for _, k := range required {
		fields[k] = str
	}
	if !read {
		for _, k := range []string{"name", "icon", "instructions", "description"} {
			fields[k] = str
		}
		fields["workdir"] = map[string]any{"type": "object", "properties": map[string]any{"runnerId": str, "path": str}, "required": []string{"runnerId", "path"}, "additionalProperties": false}
	}
	return botTool(botID, cli, read, name, description, schema, func(ctx context.Context, c engine.TaskContext, a projectArgs) (any, error) {
		return h.projects.project(ctx, c, name, read, a)
	})
}
