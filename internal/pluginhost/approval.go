package pluginhost

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"strconv"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

type toolApprover func(context.Context, engine.TaskContext, string, string, func(context.Context, *sqlc.Queries) error) (bool, error)

// ConfigureToolApproval binds the Owner questions used by Tools.
func (s *Service) ConfigureToolApproval(approve toolApprover) {
	s.approveTool = approve
}

func (s *Service) authorizeTool(ctx context.Context, call engine.TaskContext, grant toolGrant, args map[string]any) (bool, error) {
	data, err := json.Marshal(args, json.Deterministic(true))
	if err != nil {
		return false, err
	}
	binding, err := json.Marshal([]any{grant.plugin, grant.tool, grant.digest, grant.generation, grant.token, string(data)})
	if err != nil {
		return false, err
	}
	return s.approveTool(ctx, call, fmt.Sprintf("Run plugin tool %s with arguments %s?", grant.name(), data), strconv.Quote(fmt.Sprintf("%x", sha256.Sum256(binding))),
		func(ctx context.Context, q *sqlc.Queries) error {
			_, err := grant.current(ctx, q, call.BotID, true)
			return err
		})
}
