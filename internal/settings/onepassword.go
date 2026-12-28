package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// OnePassword is the 1Password view for the web UI. Tokens are write-only: requests send them,
// responses report only whether one is saved.
type OnePassword struct {
	// Mode is "off", "connect", or "service-account".
	Mode                   string
	ConnectHost            string
	ConnectTokenSet        bool
	ServiceAccountTokenSet bool
	// CLI is the path of op in the PATH of the tool environment, or "".
	CLI string
}

// OnePasswordInput changes the settings. An empty token keeps the saved token.
type OnePasswordInput struct {
	Mode, ConnectHost, ConnectToken, ServiceAccountToken string
}

func storedOnePassword(ctx context.Context, q *sqlc.Queries) (sqlc.GetOnePasswordRow, error) {
	row, err := q.GetOnePassword(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.GetOnePasswordRow{}, nil
	}
	return row, err
}

// ReadOnePassword returns the settings without tokens.
func ReadOnePassword(ctx context.Context, q *sqlc.Queries) (OnePassword, error) {
	row, err := storedOnePassword(ctx, q)
	if err != nil {
		return OnePassword{}, err
	}
	mode := row.Mode
	if mode == "" {
		mode = "off"
	}
	return OnePassword{Mode: mode, ConnectHost: row.ConnectHost, ConnectTokenSet: row.ConnectToken != "", ServiceAccountTokenSet: row.ServiceAccountToken != ""}, nil
}

// SetOnePassword saves the host settings in the caller's authorized transaction.
func SetOnePassword(ctx context.Context, q *sqlc.Queries, in OnePasswordInput) error {
	row, err := storedOnePassword(ctx, q)
	if err != nil {
		return err
	}
	next := sqlc.SetOnePasswordParams{
		Mode: in.Mode, ConnectHost: strings.TrimSpace(in.ConnectHost),
		ConnectToken: row.ConnectToken, ServiceAccountToken: row.ServiceAccountToken,
	}
	if token := strings.TrimSpace(in.ConnectToken); token != "" {
		next.ConnectToken = token
	}
	if token := strings.TrimSpace(in.ServiceAccountToken); token != "" {
		next.ServiceAccountToken = token
	}
	switch next.Mode {
	case "off":
		next.Mode = ""
	case "connect":
		u, err := url.Parse(next.ConnectHost)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%w: the Connect host must be an http or https URL", ErrInvalid)
		}
		if next.ConnectToken == "" {
			return fmt.Errorf("%w: enter the Connect token", ErrInvalid)
		}
	case "service-account":
		if next.ServiceAccountToken == "" {
			return fmt.Errorf("%w: enter the service account token", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: the 1Password mode must be off, connect, or service-account", ErrInvalid)
	}
	return q.SetOnePassword(ctx, next)
}

// HostOnePassword supplies credentials only to an authorized local operation.
func HostOnePassword(ctx context.Context, q *sqlc.Queries) (engine.OnePassword, error) {
	row, err := storedOnePassword(ctx, q)
	if err != nil {
		return engine.OnePassword{}, err
	}
	return onePasswordConfig(row.Mode, row.ConnectHost, row.ConnectToken, row.ServiceAccountToken), nil
}

func onePasswordConfig(mode, host, connectToken, serviceToken string) engine.OnePassword {
	switch mode {
	case "connect":
		return engine.OnePassword{Mode: mode, ConnectHost: host, ConnectToken: connectToken}
	case "service-account":
		return engine.OnePassword{Mode: mode, ServiceAccountToken: serviceToken}
	}
	return engine.OnePassword{}
}
