// Package email syncs one INBOX per subscription and submits approved messages.
package email

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/vaayne/dex/internal/pluginhost/native"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

type service struct {
	network Network
}

func New(network Network) *native.Plugin {
	s := service{network: network}
	return &native.Plugin{
		Manifest: manifest, Migrations: migrations, Execute: s.send,
		Validate: validateAccount, Notifications: s.notifications, Poll: s.pollMail, Tool: mailTool,
		Terms: native.Terms{
			Label: "Send this email", Lifetime: 10 * time.Minute,
			Declined: "dex: Email not approved.",
			Expired:  "dex: Email approval expired. Nothing sent.",
			Unknown:  "dex: Approved. Email delivery is unknown. Check with the recipient before retrying.",
		},
	}
}

func validateAccount(cfg map[string]any, previous string) error {
	account, err := mailConfig(cfg)
	if err != nil {
		return err
	}
	if previous != "" {
		var prior mailAccount
		if json.Unmarshal([]byte(previous), &prior) != nil || prior != account {
			return fmt.Errorf("%w: create a new subscription to change the mail account or servers", native.ErrInvalid)
		}
	}
	return nil
}

func (s *service) notifications(ctx context.Context, previous string, cursor sql.NullString, secrets map[string]string) (native.CursorUpdate, error) {
	password := secrets["password"]
	if password == "" {
		return nil, fmt.Errorf("%w: set the mailbox password before enabling notifications", native.ErrInvalid)
	}
	var account mailAccount
	if err := json.Unmarshal([]byte(previous), &account); err != nil {
		return nil, err
	}
	boundary, err := s.readMailBoundary(ctx, account, password)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read the mailbox before enabling notifications: %w", native.ErrInvalid, err)
	}
	return func(latest sql.NullString) (sql.NullString, error) {
		return quietMailCursor(cursor, latest, boundary)
	}, nil
}
