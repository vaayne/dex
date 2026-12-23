package tools

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// PluginResult is the bounded text and status of one plugin call.
type PluginResult struct {
	Text    string `json:"text"`
	IsError bool   `json:"isError,omitzero"`
}

// PluginReceipt checks that the initiating input can use Tools now and returns a saved result.
func (s *Service) PluginReceipt(ctx context.Context, c engine.TaskContext, action string) (PluginResult, bool, error) {
	if !strings.HasPrefix(c.Key, c.BotID+"/") {
		return PluginResult{}, false, invalid("a durable tool key is required")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PluginResult{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	conv, source, err := caller(ctx, q, c)
	if err != nil {
		return PluginResult{}, false, err
	}
	if conv.AbortPending != 0 || source.Source == db.SourceEvent ||
		source.Source == db.SourceEventReport || source.Source == db.SourceDream {
		return PluginResult{}, false, invalid("this Session or input cannot use plugin tools")
	}
	if err := session.CheckToolWrite(ctx, q, conv, source); err != nil {
		return PluginResult{}, false, err
	}
	prior, err := q.GetOperation(ctx, c.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return PluginResult{}, false, nil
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

// RecordPlugin stores a receipt even if the initiating input stopped after dispatch.
func (s *Service) RecordPlugin(ctx context.Context, c engine.TaskContext, action string, result PluginResult) error {
	conv, source, err := session.ToolSource(ctx, s.q, c)
	if err != nil {
		return err
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	_, err = s.q.CreateOperation(ctx, sqlc.CreateOperationParams{
		Key: c.Key, BotID: c.BotID, SessionID: conv.ID, SourceRequestID: source.ID, Action: action, Result: string(data),
	})
	return err
}
