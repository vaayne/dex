package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/pluginhost/native"
)

// The host freezes the exact grant and account version with the plugin payload.
type frozenAction struct {
	Tool, Account string
	Generation    int64
	Payload       jsontext.Value
}

// Keep the grant, account, archive and credential reads on one SQLite snapshot.
// Never hold the snapshot while asking the Owner or waiting for the network.
func (s *Service) nativeSnapshot(ctx context.Context, grant sqlc.GetPluginToolStateParams, read func(*sqlc.Queries, native.SQL) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if _, err := q.GetPluginToolState(ctx, grant); err != nil {
		return err
	}
	return read(q, struct{ native.SQL }{tx})
}

func pluginAccount(ctx context.Context, q *sqlc.Queries, grant sqlc.GetPluginToolStateParams, id string) (sqlc.EventSubscription, error) {
	row, err := q.GetEventSubscriptionState(ctx, id)
	if err != nil {
		return sqlc.EventSubscription{}, err
	}
	if row.PluginName != grant.PluginName || row.BotID != grant.BotID {
		return sqlc.EventSubscription{}, sql.ErrNoRows
	}
	return row, nil
}

func (s *Service) nativeTool(ctx context.Context, call engine.TaskContext, grant sqlc.GetPluginToolStateParams, plugin *native.Plugin, args map[string]any) (string, error) {
	var result native.Result
	action := frozenAction{Tool: grant.ToolName}
	err := s.nativeSnapshot(ctx, grant, func(q *sqlc.Queries, tx native.SQL) error {
		access := native.Access{
			List: func(offset int64) ([]native.Account, error) {
				rows, err := q.ListEnabledPluginAccounts(ctx, sqlc.ListEnabledPluginAccountsParams{PluginName: grant.PluginName, BotID: grant.BotID, Skip: offset})
				if err != nil {
					return nil, err
				}
				accounts := make([]native.Account, len(rows))
				for i, row := range rows {
					accounts[i] = native.Account{ID: row.ID, Name: row.Name, Config: row.Config}
				}
				return accounts, nil
			},
			Open: func(id string) (native.Account, native.SQL, error) {
				row, err := pluginAccount(ctx, q, grant, id)
				if err != nil {
					return native.Account{}, nil, err
				}
				action.Account, action.Generation = row.ID, row.Generation
				return native.Account{ID: row.ID, Name: row.Name, Config: row.Config}, tx, nil
			},
		}
		var err error
		result, err = plugin.Tool(ctx, access, grant.ToolName, args)
		return err
	})
	if err != nil {
		return "", err
	}
	if result.Payload != nil {
		if action.Account == "" || result.Preview == "" || s.AskApproval == nil {
			return "", ErrInvalid
		}
		action.Payload = result.Payload
		data, err := json.Marshal(action)
		if err != nil {
			return "", err
		}
		if err := s.AskApproval(ctx, call, grant.PluginName, result.Preview, string(data)); err != nil {
			return "", err
		}
	}
	return result.Content, nil
}

// Approval exposes the action to the Session service even after uninstall.
// A pending answer must still settle, but a removed account cannot authorize I/O.
func (s *Service) Approval(name string) *native.Approval {
	p := s.builtins[name]
	if p == nil || p.native == nil {
		return nil
	}
	return &native.Approval{Terms: p.native.Terms, Run: func(ctx context.Context, bot, preview, payload string) string {
		var action frozenAction
		if json.Unmarshal([]byte(payload), &action) != nil || action.Account == "" || action.Tool == "" {
			return p.native.Terms.Declined
		}
		grant := sqlc.GetPluginToolStateParams{BotID: bot, PluginName: name, ToolName: action.Tool}
		authorize := func(ctx context.Context, check func(native.Account, native.SQL) error) (map[string]string, error) {
			var secrets map[string]string
			err := s.nativeSnapshot(ctx, grant, func(q *sqlc.Queries, tx native.SQL) error {
				row, err := pluginAccount(ctx, q, grant, action.Account)
				if err != nil {
					return err
				}
				if row.Generation != action.Generation {
					return ErrConflict
				}
				if err := check(native.Account{ID: row.ID, Name: row.Name, Config: row.Config}, tx); err != nil {
					return err
				}
				in, err := s.subscriptionInput(ctx, q, subscriptionState{Subscription: row, pkg: p})
				secrets = in.secrets
				return err
			})
			return secrets, err
		}
		return p.native.Execute(ctx, preview, action.Payload, authorize)
	}}
}
