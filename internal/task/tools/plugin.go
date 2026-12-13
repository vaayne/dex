package tools

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/session"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// PluginResult is the text that the model gets from one plugin tool call. Dex keeps it as the
// receipt of the native call.
type PluginResult struct {
	Text    string `json:"text"`
	IsError bool   `json:"isError,omitempty"`
}

// PluginLink links an object in the namespace of a plugin Source to a Task.
type PluginLink struct {
	TaskID string
	Link   tasksvc.Link
}

// PluginReceipt checks that the call can write in its conversation and returns the saved
// result of the same native call, if there is one.
func (s *Service) PluginReceipt(ctx context.Context, c engine.TaskContext, action string) (PluginResult, bool, error) {
	if c.Key == "" || !strings.HasPrefix(c.Key, c.BotID+"/") {
		return PluginResult{}, false, invalid("a durable tool key is required")
	}
	conv, source, err := caller(ctx, s.q, c)
	if err != nil {
		return PluginResult{}, false, err
	}
	prior, err := s.q.GetTaskToolOperation(ctx, c.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return PluginResult{}, false, session.CheckToolWrite(ctx, s.q, conv, source)
	}
	if err != nil {
		return PluginResult{}, false, err
	}
	if prior.BotID != c.BotID || prior.SessionID != conv.ID || prior.SourceRequestID != source.ID || prior.Action != action {
		return PluginResult{}, false, invalid("the tool key belongs to another operation")
	}
	var out PluginResult
	err = json.Unmarshal([]byte(prior.Result), &out)
	return out, err == nil, err
}

// RecordPlugin commits the result of a plugin tool call, its links, and its receipt in one
// transaction. check runs first in the transaction. An error from check or from a link
// commits nothing.
func (s *Service) RecordPlugin(ctx context.Context, c engine.TaskContext, action string, result PluginResult, links []PluginLink, check func(context.Context, *sqlc.Queries) error) (PluginResult, error) {
	return mutate(ctx, s, c, action, func(q *sqlc.Queries, ledger *tasksvc.Ledger, actor tasksvc.Actor, origin tasksvc.Origin, now int64) (PluginResult, error) {
		if err := check(ctx, q); err != nil {
			return PluginResult{}, err
		}
		for _, l := range links {
			task, err := linkObject(ctx, q, ledger, actor, origin, now, l.TaskID, l.Link)
			if err != nil {
				return PluginResult{}, err
			}
			result.Text += fmt.Sprintf("\nLinked %s to Task %s.", l.Link.Name, tasksvc.FormatKey(task.Number))
		}
		return result, nil
	})
}
