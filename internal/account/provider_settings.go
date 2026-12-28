package account

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

var ErrProviderEndpoint = errors.New("invalid account provider endpoint or protocol")

func ValidHTTPProvider(protocol, endpoint string) bool {
	switch protocol {
	case "openai-completions", "openai-responses", "anthropic-messages":
	default:
		return false
	}
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !u.ForceQuery && u.RawQuery == "" && !strings.Contains(endpoint, "#")
}

func DiscoverProviderModels(ctx context.Context, q *sqlc.Queries, base http.RoundTripper, user string, p engine.ProviderSettings) ([]engine.ListedModel, error) {
	if !ValidHTTPProvider(p.API, p.BaseURL) || strings.HasPrefix(p.APIKey, "op://") {
		return nil, ErrProviderEndpoint
	}
	ref := sqlc.GetOwnedAccountProviderParams{ID: p.ID, UserID: user}
	var saved sqlc.Provider
	useStored := p.APIKey == ""
	if p.ID != "" {
		var err error
		saved, err = q.GetOwnedAccountProvider(ctx, ref)
		if err != nil {
			return nil, err
		}
		if saved.SessionToken != "" || saved.Connection != "" && saved.Connection != "{}" {
			return nil, ErrProviderEndpoint
		}
		if useStored {
			if p.API != saved.Api || p.BaseURL != saved.BaseUrl || strings.HasPrefix(saved.ApiKey, "op://") {
				return nil, ErrProviderEndpoint
			}
			p.APIKey = saved.ApiKey
		}
	}
	if base == nil {
		base = providerHTTP
	}
	client := &http.Client{Transport: base, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	models, err := engine.ListAccountProviderModels(ctx, client, p)
	if err != nil || p.ID == "" {
		return models, err
	}
	current, err := q.GetOwnedAccountProvider(ctx, ref)
	if err != nil {
		return nil, err
	}
	if current.CreatedAt != saved.CreatedAt || current.SessionToken != saved.SessionToken || current.Connection != saved.Connection || useStored && (current.Api != saved.Api || current.BaseUrl != saved.BaseUrl || current.ApiKey != saved.ApiKey) {
		return nil, ErrDenied
	}
	return models, nil
}

func DeleteProvider(ctx context.Context, conn *sql.DB, user, id string) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	created, err := q.DeleteOwnedAccountProvider(ctx, sqlc.DeleteOwnedAccountProviderParams{ID: id, UserID: user})
	if err != nil {
		return err
	}
	// Recreating this ID must invalidate old owner runs even in the same millisecond.
	if err := q.RememberDeletedAccountProvider(ctx, sqlc.RememberDeletedAccountProviderParams{ProviderID: id, LastCreatedAt: created}); err != nil {
		return err
	}
	if err := q.RevokeAllGrants(ctx, sqlc.RevokeAllGrantsParams{Kind: "provider", ResourceID: id, RevokedAt: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true}}); err != nil {
		return err
	}
	return tx.Commit()
}
