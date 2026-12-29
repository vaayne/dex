package settings

import (
	"encoding/json/v2"
	"fmt"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// StoredConnection keeps the protocol origin next to the saved endpoint parameters.
// Old records have no mode, even when their API happens to equal today's directory default.
type StoredConnection struct {
	ai.ProviderConnection
	APIMode string `json:"apiMode,omitempty"`
}

func DecodeConnection(raw string) StoredConnection {
	var connection StoredConnection
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &connection)
	}
	return connection
}

func EncodeConnection(conn ai.ProviderConnection, apiMode string) (string, error) {
	raw, err := json.Marshal(StoredConnection{ProviderConnection: conn, APIMode: apiMode})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func decodeConnection(raw string) StoredConnection {
	return DecodeConnection(raw)
}

func (p Provider) HTTPConfig() ai.ProviderConfig {
	return ai.ProviderConfig{ID: p.ID, API: ai.API(p.API), APIMode: p.APIMode, BaseURL: p.BaseURL, DirectoryID: p.DirectoryID,
		LegacyRoute: p.LegacyRoute, Connection: p.Connection, APIKey: p.APIKey, SessionToken: p.SessionToken}
}

func (p Provider) httpConfig() ai.ProviderConfig {
	return p.HTTPConfig()
}

func (s *Service) selectProtocol(p *Provider, saved sqlc.Provider, previous StoredConnection) error {
	return SelectProtocol(s.Directory(), p, saved, previous)
}

func SelectProtocol(directory []ai.CatalogProvider, p *Provider, saved sqlc.Provider, previous StoredConnection) error {
	if saved.ID != "" {
		p.DirectoryID = saved.DirectoryID
	}
	if p.DirectoryID != "" && engine.IsCLIAPI(p.API) {
		return fmt.Errorf("%w: a directory connection requires an HTTP protocol", ErrInvalid)
	}
	if p.DirectoryID == "" {
		if p.APIMode != "" {
			return fmt.Errorf("%w: protocol mode requires a directory provider", ErrInvalid)
		}
		return nil
	}
	if saved.LegacyRoute != "" && p.API == "" && p.APIMode == "" {
		return nil
	}
	if saved.ID != "" && p.API == saved.Api && (p.APIMode == "" || p.APIMode == previous.APIMode) {
		p.APIMode = previous.APIMode
		return nil
	}
	var entry ai.CatalogProvider
	for _, candidate := range directory {
		if candidate.ID == p.DirectoryID {
			entry = candidate
			break
		}
	}
	if entry.ID == "" && saved.ID == "" {
		return fmt.Errorf("%w: unknown directory provider", ErrInvalid)
	}
	if saved.ID != "" && p.APIMode == "" {
		p.APIMode = ai.APIExplicit
	}
	var err error
	p.API, p.APIMode, err = entry.SelectProtocol(p.API, p.APIMode)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	if saved.ID == "" && p.BaseURL == "" && p.API == entry.API {
		p.BaseURL = entry.BaseURL
	}
	return nil
}
