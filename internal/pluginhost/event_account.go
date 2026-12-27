package pluginhost

import (
	"cmp"
	"context"
	"database/sql"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/internal/vault"
	"github.com/vaayne/dex/plugins"
)

type eventUserKey struct{}

func WithEventUser(ctx context.Context, user string) context.Context {
	return context.WithValue(ctx, eventUserKey{}, user)
}

func eventUser(ctx context.Context) string {
	user, _ := ctx.Value(eventUserKey{}).(string)
	return cmp.Or(user, "owner")
}

// NewAccountEvents loads only Dex's embedded webhook implementation.
func NewAccountEvents(ctx context.Context, conn *sql.DB, events *event.Service, credentials *vault.Store, dir string, execution *event.AccountAuthorization) (*Service, error) {
	service, err := New(ctx, conn, events, credentials, dir, []Builtin{{Source: plugins.Source("webhook")}}, nil)
	if err != nil {
		return nil, err
	}
	service.accountEvents = execution
	return service, nil
}

func (s *Service) userSubscription(ctx context.Context, q *sqlc.Queries, id string) (sqlc.EventSubscription, error) {
	return q.GetUserEventSubscription(ctx, sqlc.GetUserEventSubscriptionParams{ID: id, UserID: eventUser(ctx)})
}

func (s *Service) checkSubscriptionWrite(ctx context.Context, q *sqlc.Queries, id string) error {
	if s.accountEvents != nil {
		if err := q.LockTaskWriter(ctx); err != nil {
			return err
		}
	}
	row, err := s.userSubscription(ctx, q, id)
	if err == nil && s.accountEvents != nil {
		err = s.accountEvents.Check(ctx, q, row.UserID, row.BotID, row.AccountGrant)
	}
	return err
}
