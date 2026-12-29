package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"net/http"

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

// NewAccountEvents uses the same host plugin catalog for administration and
// keeps Event subscription execution subject to account grants.
func NewAccountEvents(ctx context.Context, conn *sql.DB, events *event.Service, credentials *vault.Store, dir string, builtins []Builtin, client *http.Client, execution *event.AccountAuthorization) (*Service, error) {
	if len(builtins) == 0 {
		builtins = []Builtin{{Source: plugins.Source("webhook")}}
	}
	service, err := New(ctx, conn, events, credentials, dir, builtins, client)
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
	row, err := s.userSubscription(ctx, q, id)
	if err == nil && s.accountEvents != nil {
		if row.Mode == "collect" && row.AccountGrant == "" {
			if _, wsErr := q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: row.UserID, BotID: row.BotID}); wsErr != nil {
				return s.accountEvents.Denied
			}
			return nil
		}
		err = s.accountEvents.Check(ctx, q, row.UserID, row.BotID, row.AccountGrant)
	}
	return err
}
