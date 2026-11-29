package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"uuid"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/runner"
)

var ErrAgyWebParent = errors.New("agy requires an active, separate Web parent that was not forked and uses the local Runner")

// DispatchWebAgy is the owner HTTP intake path. The HTTP request is the source,
// not a native run or a tool invocation. All three receipts commit together.
func (s *Service) DispatchWebAgy(ctx context.Context, botID string, parentID int64, cwd string, m Message) (int64, error) {
	parent, err := s.q.GetSession(ctx, parentID)
	if err != nil || parent.BotID != botID {
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if id, err := agyWebReplay(ctx, s.q, parentID, cwd, m); id != 0 || err != nil {
		return id, err
	}
	if !plainAgyDispatch(m) {
		return 0, fmt.Errorf("%w: agy dispatch requires plain text and follow-up mode", engine.ErrInvalidInput)
	}
	if err := checkMessage(m.Content); err != nil {
		return 0, errors.Join(engine.ErrInvalidInput, err)
	}
	if err := checkAgyWebParent(ctx, s.q, parent, cwd); err != nil {
		return 0, err
	}
	pin, err := s.engine.PinAgy(ctx, cwd)
	if err != nil {
		return 0, err
	}

	s.admissionMu.RLock()
	defer s.admissionMu.RUnlock()
	if s.leaseUntil.Load() != 0 {
		return 0, engine.ErrMaintenance
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if id, err := agyWebReplay(ctx, q, parentID, cwd, m); id != 0 || err != nil {
		return id, err
	}
	parent, err = q.GetSession(ctx, parentID)
	if err != nil {
		return 0, err
	}
	if err := checkAgyWebParent(ctx, q, parent, cwd); err != nil {
		return 0, err
	}
	now := s.now().UnixMilli()
	created, err := q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: m.ID, SessionID: parentID, Content: m.Content, Attachments: "[]",
		Origin: "web", Producer: ProducerUser, Kind: "message", CreatedAt: now,
	})
	if err != nil {
		return 0, err
	}
	if created == 0 {
		return 0, ErrMessageID
	}
	name := title(m.Content)
	if err := q.SetFirstSessionTitle(ctx, sqlc.SetFirstSessionTitleParams{ID: parentID, Title: name}); err != nil {
		return 0, err
	}
	turn := turnID("agy-web/" + m.ID)
	child, err := createChildAndTurn(ctx, q, sqlc.CreateChildSessionParams{
		BotID: botID, ChannelKey: sessionPrefix + uuid.NewV7().String(), Title: name,
		Cwd: pin.Cwd, RunnerID: runner.LocalID, Runtime: agyRuntime,
		ParentID: sql.NullInt64{Int64: parentID, Valid: true}, CreatedAt: now,
	}, pin.HostKey, turn, m.ID, m.Content)
	if err != nil {
		return 0, err
	}
	if err := q.CreateAgyWebDispatch(ctx, sqlc.CreateAgyWebDispatchParams{RequestID: m.ID, TurnID: turn, RequestedCwd: cwd}); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.signal(parentID)
	s.signal(child.ID)
	s.Wake()
	return child.ID, nil
}

func agyWebReplay(ctx context.Context, q *sqlc.Queries, parentID int64, cwd string, m Message) (int64, error) {
	prior, err := q.GetAgyWebDispatch(ctx, m.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if prior.ParentID != parentID || prior.RequestedCwd != cwd || prior.Content != m.Content || !plainAgyDispatch(m) {
		return 0, ErrMessageID
	}
	return prior.ChildID, nil
}

func plainAgyDispatch(m Message) bool {
	return len(m.Attachments) == 0 && m.AnswersQuestion == "" && m.TaskID == "" && (m.WhenBusy == "" || m.WhenBusy == "followUp")
}

func checkAgyWebParent(ctx context.Context, q *sqlc.Queries, parent sqlc.Session, cwd string) error {
	if err := requireAgyEnabled(ctx, q); err != nil {
		return err
	}
	if !strings.HasPrefix(parent.ChannelKey, sessionPrefix) || parent.ParentID.Valid || parent.ForkedFrom.Valid || parent.ArchivedAt.Valid || parent.Runtime != "" {
		return ErrAgyWebParent
	}
	bot, err := q.GetBot(ctx, parent.BotID)
	if err != nil {
		return err
	}
	if bot.ArchivedAt.Valid || effectiveRunner(bot, parent.RunnerID) != runner.LocalID {
		return ErrAgyWebParent
	}
	if cwd == "" || cwd != parent.Cwd {
		return fmt.Errorf("%w: select the local project directory in the parent session", ErrProjectInvalid)
	}
	return nil
}
