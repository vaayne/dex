package tools

import (
	"context"
	"database/sql"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

// CheckPluginCall verifies that the initiating input can use Plugin Tools.
func (s *Service) CheckPluginCall(ctx context.Context, c engine.TaskContext) error {
	if !strings.HasPrefix(c.Key, c.BotID+"/") {
		return invalid("a durable tool key is required")
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	conv, source, err := s.caller(ctx, q, c)
	if err != nil {
		return err
	}
	if conv.AbortPending != 0 || source.Source == db.SourceEvent ||
		source.Source == db.SourceEventReport || source.Source == db.SourceDream {
		return invalid("this Session or input cannot use plugin tools")
	}
	return session.CheckToolWrite(ctx, q, conv, source)
}
