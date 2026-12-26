// Package email syncs one INBOX per subscription and submits approved messages.
package email

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/pluginhost/native"
)

//go:embed plugin.json
var manifest []byte

type service struct {
	native.Host
	network Network
}

func New(network Network) *native.Plugin {
	return &native.Plugin{Manifest: manifest, Bind: func(h native.Host) native.Handlers {
		s := service{Host: h, network: network}
		return native.Handlers{
			Validate: validateAccount, Notifications: s.notifications, Poll: s.pollMail, Tool: s.mailTool,
			Approval: native.Approval{
				Label: "Send this email", Lifetime: 10 * time.Minute,
				Declined: "dex: Email not approved.",
				Expired:  "dex: Email approval expired. Nothing sent.",
				Unknown:  "dex: Approved. Email delivery is unknown. Check with the recipient before retrying.",
				Run:      s.send,
			},
		}
	}}
}

func validateAccount(cfg map[string]any, previous sqlc.EventSubscription) error {
	account, err := mailConfig(cfg)
	if err != nil {
		return err
	}
	if previous.ID != "" {
		var prior mailAccount
		if json.Unmarshal([]byte(previous.Config), &prior) != nil || prior != account {
			return fmt.Errorf("%w: create a new subscription to change the mail account or servers", native.ErrInvalid)
		}
	}
	return nil
}

func (s *service) notifications(ctx context.Context, previous sqlc.EventSubscription, secrets map[string]string) (native.CursorUpdate, error) {
	password := secrets["password"]
	if password == "" {
		return nil, fmt.Errorf("%w: set the mailbox password before enabling notifications", native.ErrInvalid)
	}
	var account mailAccount
	if err := json.Unmarshal([]byte(previous.Config), &account); err != nil {
		return nil, err
	}
	boundary, err := s.readMailBoundary(ctx, account, password)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read the mailbox before enabling notifications: %w", native.ErrInvalid, err)
	}
	return func(latest sql.NullString) (sql.NullString, error) {
		return quietMailCursor(previous.PollCursor, latest, boundary)
	}, nil
}
