package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/publichttp"
)

var ErrProviderEndpoint = errors.New("invalid account provider endpoint or protocol")
var ErrProviderDiscovery = errors.New("provider model discovery failed")

func providerDiscoveryClient(ctx context.Context, q *sqlc.Queries, base http.RoundTripper, user string, p engine.ProviderSettings) (*http.Client, error) {
	switch p.API {
	case "openai-completions", "openai-responses", "anthropic-messages":
	default:
		return nil, ErrProviderEndpoint
	}
	u, err := url.Parse(p.BaseURL)
	if err != nil || u.Hostname() == "" || u.User != nil || u.ForceQuery || u.RawQuery != "" ||
		strings.Contains(p.BaseURL, "#") || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, ErrProviderEndpoint
	}
	_, err = q.AccountAdminEpoch(ctx, user)
	admin := err == nil
	if !admin {
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if strings.HasPrefix(p.APIKey, "op://") {
			return nil, ErrProviderEndpoint
		}
		if _, err := q.PersonalMCPAccess(ctx, user); err != nil {
			return nil, cliScopeError(err)
		}
	}
	if !admin && u.Scheme != "https" {
		return nil, ErrDenied
	}
	if base == nil {
		base = providerHTTP
		if admin {
			base = http.DefaultTransport
		}
	}
	return &http.Client{Transport: base, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}, nil
}

func DiscoverProviderModels(ctx context.Context, q *sqlc.Queries, catalog *engine.Catalog, base http.RoundTripper, user string, p engine.ProviderSettings) ([]engine.ListedModel, error) {
	return discoverProviderModels(ctx, q, catalog, base, user, p, false)
}

// DiscoverAdminProviderModels allows an admin to preview a different endpoint
// for an owned Provider anonymously without sending the saved API key.
func DiscoverAdminProviderModels(ctx context.Context, q *sqlc.Queries, catalog *engine.Catalog, base http.RoundTripper, user string, p engine.ProviderSettings) ([]engine.ListedModel, error) {
	return discoverProviderModels(ctx, q, catalog, base, user, p, true)
}

func discoverProviderModels(ctx context.Context, q *sqlc.Queries, catalog *engine.Catalog, base http.RoundTripper, user string, p engine.ProviderSettings, allowAnonymousEndpointChange bool) ([]engine.ListedModel, error) {
	client, err := providerDiscoveryClient(ctx, q, base, user, p)
	if err != nil {
		return nil, err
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
			if p.API != saved.Api || p.BaseURL != saved.BaseUrl {
				if !allowAnonymousEndpointChange {
					return nil, ErrProviderEndpoint
				}
				useStored = false
			} else {
				if strings.HasPrefix(saved.ApiKey, "op://") {
					return nil, ErrProviderEndpoint
				}
				p.APIKey = saved.ApiKey
			}
		}
	}
	models, err := engine.ListAccountProviderModels(ctx, catalog, client, p)
	if errors.Is(err, publichttp.ErrNotPublic) {
		return nil, ErrDenied
	}
	if err != nil {
		return nil, errors.Join(ErrProviderDiscovery, err)
	}
	if p.ID == "" {
		return models, nil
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

// ProbeProvider validates a proposed endpoint and lists its models when requested.
func ProbeProvider(ctx context.Context, q *sqlc.Queries, catalog *engine.Catalog, base http.RoundTripper, user string, p engine.ProviderSettings, discover bool) ([]engine.ListedModel, error) {
	if discover {
		return DiscoverProviderModels(ctx, q, catalog, base, user, p)
	}
	_, err := providerDiscoveryClient(ctx, q, base, user, p)
	return nil, err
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
	if prefs, err := q.GetAccountPreferences(ctx, user); err == nil && prefs.ProviderGroups != "" && prefs.ProviderGroups != "[]" {
		var groups []db.ProviderGroup
		if json.Unmarshal([]byte(prefs.ProviderGroups), &groups) == nil {
			kept := make([]db.ProviderGroup, 0, len(groups))
			for _, g := range groups {
				g.Members = slices.DeleteFunc(g.Members, func(m string) bool { return m == id })
				if len(g.Members) >= 2 {
					kept = append(kept, g)
				}
			}
			if raw, err := json.Marshal(kept); err == nil {
				if _, err := q.SetAccountProviderGroups(ctx, sqlc.SetAccountProviderGroupsParams{UserID: user, ProviderGroups: string(raw)}); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
}
