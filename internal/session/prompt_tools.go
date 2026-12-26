package session

import (
	"context"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

var errPromptToolCaller = errors.New("saved Prompt tools require a live direct Owner input in Main or an ordinary Session")

// CheckPromptCaller checks the initiating receipt and the Session's ownership.
func (s *Service) CheckPromptCaller(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) error {
	c, source, err := liveToolSource(ctx, q, call)
	if err != nil || !s.ownerInput(source) || source.SessionSenderID.Valid {
		return errPromptToolCaller
	}
	if c.ChannelKey != MainKey && !strings.HasPrefix(c.ChannelKey, sessionPrefix) {
		return errPromptToolCaller
	}
	allowed, err := unboundSession(ctx, q, c)
	if err != nil {
		return err
	}
	if !allowed {
		return errPromptToolCaller
	}
	if taskID, err := taskForInput(ctx, q, source.ID); err != nil {
		return err
	} else if taskID != "" {
		return errPromptToolCaller
	}
	return nil
}
