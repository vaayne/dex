package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

func (s *Service) accountMonitorGrant(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, wake sqlc.Submission) (AccountWebGrant, error) {
	deny := s.accountTasks.Denied
	if wake.UserID != conv.UserID || wake.Source != db.SourceWake || wake.SourceKey.String != wake.ID {
		return AccountWebGrant{}, deny
	}
	row, err := monitorForEvent(ctx, q, wake.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return AccountWebGrant{}, deny
	}
	if err != nil {
		return AccountWebGrant{}, err
	}
	if row.FireSubmissionID.String != wake.ID || row.SessionID != conv.ID || row.BotID != conv.BotID || row.State == "cancelled" {
		return AccountWebGrant{}, deny
	}
	if _, err := monitorTarget(ctx, q, row); err != nil {
		if errors.Is(err, errMonitorTarget) {
			return AccountWebGrant{}, deny
		}
		return AccountWebGrant{}, err
	}
	source, err := q.GetSubmission(ctx, row.SourceSubmissionID)
	if err != nil {
		return AccountWebGrant{}, err
	}
	if source.UserID != conv.UserID || source.SessionID != conv.ID || source.Source != db.SourceUser || source.ChannelRevoked != 0 {
		return AccountWebGrant{}, deny
	}
	if row.Command != "" {
		return s.hostMonitorGrant(ctx, q, conv, source.ID, "")
	}
	receipt, err := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: source.ID, SessionID: conv.ID, UserID: conv.UserID})
	var pinned AccountWebGrant
	switch {
	case err == nil:
		if err := json.Unmarshal([]byte(receipt.Grant), &pinned); err != nil || pinned.Task {
			return AccountWebGrant{}, deny
		}
	case errors.Is(err, sql.ErrNoRows) && s.accountWeb.LegacyPin != nil && conv.UserID == "owner" && row.RootRequestID == source.ID && source.Origin == "web":
		bot, err := q.GetBot(ctx, conv.BotID)
		if err != nil {
			return AccountWebGrant{}, err
		}
		if bot.OwnerID != conv.UserID {
			return AccountWebGrant{}, deny
		}
		pinned, err = s.accountWeb.LegacyPin(ctx, q, conv)
		if err != nil {
			return AccountWebGrant{}, err
		}
	case errors.Is(err, sql.ErrNoRows):
		return AccountWebGrant{}, deny
	default:
		return AccountWebGrant{}, err
	}
	return pinned, s.accountWeb.Check(ctx, q, conv, source.ID, pinned)
}

func (s *Service) hostMonitorGrant(ctx context.Context, q *sqlc.Queries, conv sqlc.Session, source, expected string) (AccountWebGrant, error) {
	if s.accountWeb == nil || s.accountWeb.CheckHostMonitor == nil {
		return AccountWebGrant{}, s.accountTasks.Denied
	}
	receipt, err := q.AccountWebInput(ctx, sqlc.AccountWebInputParams{ID: source, SessionID: conv.ID, UserID: conv.UserID})
	if errors.Is(err, sql.ErrNoRows) {
		if s.accountWeb.LegacyPin != nil && strings.HasPrefix(source, "background:") {
			if sub, subErr := q.GetSubmission(ctx, source); subErr == nil && sub.SessionID == conv.ID && sub.UserID == conv.UserID && sub.Source == db.SourceWake {
				bot, bErr := q.GetBot(ctx, conv.BotID)
				if bErr == nil && bot.OwnerID == conv.UserID {
					pinned, pErr := s.accountWeb.LegacyPin(ctx, q, conv)
					if pErr != nil {
						return AccountWebGrant{}, pErr
					}
					return pinned, s.accountWeb.CheckHostMonitor(ctx, q, conv, pinned)
				}
			}
		}
		return AccountWebGrant{}, s.accountTasks.Denied
	}
	if err != nil {
		return AccountWebGrant{}, err
	}
	var pinned AccountWebGrant
	if json.Unmarshal([]byte(receipt.Grant), &pinned) != nil || expected != "" && pinned.Grant != expected {
		return AccountWebGrant{}, s.accountTasks.Denied
	}
	if err := s.accountWeb.Check(ctx, q, conv, source, pinned); err != nil {
		return AccountWebGrant{}, err
	}
	return pinned, s.accountWeb.CheckHostMonitor(ctx, q, conv, pinned)
}

func (s *Service) admitAccountMonitor(parent context.Context, pending sqlc.ListPendingSubmissionsRow) error {
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	current, err := pendingInput(ctx, s.q, pending.ID)
	if errors.Is(err, errInputSettled) {
		return nil
	}
	if err != nil {
		return err
	}
	conv, err := s.q.GetSession(ctx, current.SessionID)
	if err != nil {
		return err
	}
	pinned, err := s.accountMonitorGrant(ctx, s.q, conv, current)
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	input := engine.Input{
		RequestID: current.ID, Content: current.Content, Kind: nativeKind(current.Source),
		Origin: engine.IndependentRequestOrigin + current.ID, WhenBusy: "reject", Options: pinned.Options,
		ChatGrant: pinned.Grant, ModelSuffix: systemTurnSuffix, AccountMonitor: true,
		BeforeAdmission: func(ctx context.Context) error {
			if err := checkAdmission(ctx, s.q, current.ID); err != nil {
				return err
			}
			grant, err := s.accountMonitorGrant(ctx, s.q, conv, current)
			if err == nil && grant.Grant != pinned.Grant {
				return s.accountTasks.Denied
			}
			return err
		},
	}
	sub, err := s.accountWeb.Submit(ctx, conv, input)
	if err != nil {
		return s.accountTaskAdmissionError(parent, current.ID, err)
	}
	if err := s.markAdmitted(ctx, current.ID); err != nil {
		return err
	}
	s.signal(conv.ID)
	s.waitForNative(conv.ID, current.ID, sub)
	return nil
}
