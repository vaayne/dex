package pairing

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

var ErrNotificationTargetUnavailable = errors.New("invalid settings: notification target unavailable")

// NotificationTarget describes a channel recipient authorized by the owner.
type NotificationTarget struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Peer     string `json:"peer"`
}

// NotificationTargets contains only this bot's currently authorized targets.
type NotificationTargets struct {
	Targets   []NotificationTarget `json:"targets"`
	PrimaryID string               `json:"primaryId"`
}

// NotificationTargets resolves destinations from configured channel addresses, never arbitrary peers.
func (s *Service) NotificationTargets(ctx context.Context, botID string) (NotificationTargets, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.notificationTargetsLocked(ctx, botID)
}

func (s *Service) notificationTargetsLocked(ctx context.Context, botID string) (NotificationTargets, error) {
	bot, err := s.q.GetBot(ctx, botID)
	if err != nil {
		return NotificationTargets{}, err
	}
	return configuredNotificationTargets(ctx, s.q, botID, bot.PrimaryNotificationTarget)
}

// WorkspaceNotificationTargets lists paired addresses for one account Bot workspace.
func (s *Service) WorkspaceNotificationTargets(ctx context.Context, botID, runtime string) (NotificationTargets, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.workspaceNotificationTargetsLocked(ctx, botID, runtime)
}

func (s *Service) workspaceNotificationTargetsLocked(ctx context.Context, botID, runtime string) (NotificationTargets, error) {
	if botID == runtime {
		return s.notificationTargetsLocked(ctx, botID)
	}
	primary, err := s.q.WorkspaceNotificationTarget(ctx, runtime)
	if err != nil {
		return NotificationTargets{}, err
	}
	return configuredNotificationTargets(ctx, s.q, runtime, primary)
}

func configuredNotificationTargets(ctx context.Context, q *sqlc.Queries, scope string, primary sql.NullString) (NotificationTargets, error) {
	rows, err := q.ListConfiguredChannelAddresses(ctx, scope)
	if err != nil {
		return NotificationTargets{}, err
	}
	out := NotificationTargets{Targets: make([]NotificationTarget, 0, len(rows))}
	for _, row := range rows {
		out.Targets = append(out.Targets, NotificationTarget{ID: row.ID, Platform: row.Platform, Peer: row.Peer})
		if primary.Valid && primary.String == row.ID {
			out.PrimaryID = row.ID
		}
	}
	return out, nil
}

// SetPrimaryNotificationTarget chooses an authorized target or clears the default.
func (s *Service) SetPrimaryNotificationTarget(ctx context.Context, botID, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setPrimaryNotificationTargetLocked(ctx, botID, id, "")
}

// An approval must match both the current target ID and the peer on the review page.
func (s *Service) setPrimaryNotificationTargetLocked(ctx context.Context, botID, id, expectedPeer string) error {
	list, err := s.notificationTargetsLocked(ctx, botID)
	if err != nil {
		return err
	}
	if id != "" && !slices.ContainsFunc(list.Targets, func(target NotificationTarget) bool {
		return target.ID == id && (expectedPeer == "" || target.Peer == expectedPeer)
	}) {
		return ErrNotificationTargetUnavailable
	}
	_, err = s.q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
		ID:                        botID,
		PrimaryNotificationTarget: sql.NullString{String: id, Valid: id != ""},
	})
	return err
}

func (s *Service) setAccountApprovalTarget(ctx context.Context, p channelApproval) error {
	if s.accountDB == nil {
		return ErrChannelApproval
	}
	return db.WriteActiveChannel(ctx, s.accountDB, p.runtime, func(q *sqlc.Queries) error {
		if p.target != "" {
			target, err := q.GetConfiguredChannelAddress(ctx, sqlc.GetConfiguredChannelAddressParams{BotID: p.runtime, ID: p.target})
			if err != nil || target.Peer != p.Destination {
				return ErrNotificationTargetUnavailable
			}
		}
		primary := sql.NullString{String: p.target, Valid: p.target != ""}
		if p.runtime != p.BotID {
			return q.SetWorkspaceNotificationTarget(ctx, sqlc.SetWorkspaceNotificationTargetParams{
				RuntimeID: p.runtime, PrimaryNotificationTarget: primary,
			})
		}
		_, err := q.SetPrimaryNotificationTarget(ctx, sqlc.SetPrimaryNotificationTargetParams{
			ID: p.BotID, PrimaryNotificationTarget: primary,
		})
		return err
	})
}
