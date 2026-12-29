package account

import (
	"cmp"
	"context"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

type cliRuntimeGrant struct {
	receipt string
	inputID int64
	check   func(context.Context) error
}

func (c *Chat) cliHandle(ctx context.Context, bot string, id int64) (sqlc.Session, engine.Ref, *cliRuntimeGrant, error) {
	s, ref, err := c.sessionRef(ctx, bot, id)
	if err != nil {
		return s, ref, nil, err
	}
	value, _ := c.cliRuntime.Load(ref)
	scope, _ := value.(*cliRuntimeGrant)
	if scope != nil {
		if err := scope.check(ctx); err != nil {
			return s, ref, nil, err
		}
	}
	return s, ref, scope, nil
}

func (c *Chat) StopCLITask(ctx context.Context, bot string, id int64, taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return engine.ErrInvalidInput
	}
	s, ref, scope, err := c.cliHandle(ctx, bot, id)
	if err != nil {
		return err
	}
	if scope == nil {
		if _, _, err := c.actionInput(ctx, c.q, s); err != nil {
			return err
		}
		return engine.ErrDexOARNoActiveSession
	}
	out, err := c.bots.StopAccountDexOARTask(ctx, ref, taskID, scope.receipt, scope.inputID)
	if err != nil {
		return err
	}
	if out.Kind != "accepted" {
		return fmt.Errorf("%w: %s", engine.ErrDexOARUnsupportedControl, cmp.Or(out.Reason, out.Code, "task stop rejected"))
	}
	return scope.check(ctx)
}
