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
	rows, err := s.q.ListConfiguredChannelAddresses(ctx, botID)
	if err != nil {
		return NotificationTargets{}, err
	}
	out := NotificationTargets{Targets: make([]NotificationTarget, 0, len(rows))}
	for _, row := range rows {
		out.Targets = append(out.Targets, NotificationTarget{ID: row.ID, Platform: row.Platform, Peer: row.Peer})
		if bot.PrimaryNotificationTarget.Valid && bot.PrimaryNotificationTarget.String == row.ID {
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
	if err := db.CheckBotWrite(ctx, s.q, botID); err != nil {
		return err
	}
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
