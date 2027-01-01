package bot

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

type ConversionPreview struct {
	SourceID            string `json:"sourceId"`
	ProjectName         string `json:"projectName"`
	MainSessionID       int64  `json:"mainSessionId"`
	SessionsToMove      int64  `json:"sessionsToMove"`
	SessionsInProjects  int64  `json:"sessionsInProjects"`
	TasksToMove         int64  `json:"tasksToMove"`
	AutomationsToMove   int64  `json:"automationsToMove"`
	SubscriptionsOwned  int64  `json:"subscriptionsOwned"`
	NotificationTargets int64  `json:"notificationTargets"`
	Digest              string `json:"digest"`
}

func (s *Service) PreviewConversion(ctx context.Context, id string) (ConversionPreview, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return ConversionPreview{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return conversionPreview(ctx, s.q.WithTx(tx), id)
}

// Confirmation must use the same snapshot as the writer that claims the source.
func conversionPreview(ctx context.Context, q *sqlc.Queries, id string) (ConversionPreview, error) {
	if id == "default" || id == "coordinator" {
		return ConversionPreview{}, db.ErrDefaultBot
	}
	source, err := q.GetBot(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversionPreview{}, db.ErrBotMissing
	}
	if err != nil {
		return ConversionPreview{}, err
	}
	projects, err := q.ListProjects(ctx)
	if err != nil {
		return ConversionPreview{}, err
	}
	names := make(map[string]bool, len(projects))
	for _, project := range projects {
		names[strings.ToLower(strings.TrimSpace(project.Name))] = true
	}
	base := strings.TrimSpace(source.Name)
	if base == "" {
		base = id
	}
	name := base
	for n := 2; names[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s (%d)", base, n)
	}
	conflict, err := q.ConversionTaskConflict(ctx, id)
	if err != nil {
		return ConversionPreview{}, err
	}
	if conflict {
		return ConversionPreview{}, fmt.Errorf("%w: conversion cannot preserve Task Owner and Executor", ErrProjectConflict)
	}
	inventory, err := q.ConversionInventory(ctx, id)
	if err != nil {
		return ConversionPreview{}, err
	}
	p := ConversionPreview{SourceID: id, ProjectName: name, MainSessionID: inventory.MainID,
		SessionsToMove: inventory.SessionsToMove, SessionsInProjects: inventory.SessionsInProjects,
		TasksToMove: inventory.TasksToMove, AutomationsToMove: inventory.AutomationsToMove,
		SubscriptionsOwned: inventory.SubscriptionsOwned, NotificationTargets: inventory.NotificationTargets}
	bindings, err := q.ConversionBindings(ctx, id)
	if err != nil {
		return ConversionPreview{}, err
	}
	return digestConversion(p, source, bindings)
}

func digestConversion(p ConversionPreview, source sqlc.Bot, bindings []string) (ConversionPreview, error) {
	p.Digest = ""
	data, err := json.Marshal([]any{p, source, bindings})
	if err != nil {
		return ConversionPreview{}, err
	}
	digest := sha256.Sum256(data)
	p.Digest = hex.EncodeToString(digest[:])
	return p, nil
}

// ConfirmConversion commits only the receipt. Waiting for the initiating turn
// here would prevent a conversion requested by Main from ever draining.
func (s *Service) ConfirmConversion(ctx context.Context, id, requestID, digest string) (sqlc.ProjectConversion, error) {
	var zero sqlc.ProjectConversion
	u, err := uuid.Parse(requestID)
	if err != nil || u[6]>>4 != 7 || u[8]>>6 != 2 || u.String() != requestID {
		return zero, fmt.Errorf("%w: requestId must be a canonical UUIDv7", ErrInvalid)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return zero, err
	}
	// A replay must work even after the Bot row has been removed.
	old, err := q.GetConversion(ctx, requestID)
	if err == nil {
		if old.SourceID != id || old.PreviewDigest != digest {
			return zero, fmt.Errorf("%w: requestId already used", ErrProjectConflict)
		}
		return old, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return zero, err
	}
	p, err := conversionPreview(ctx, q, id)
	if err != nil {
		return zero, err
	}
	if raw, err := hex.DecodeString(digest); err != nil || len(raw) != sha256.Size {
		return zero, fmt.Errorf("%w: invalid preview digest", ErrInvalid)
	}
	preview, err := json.Marshal(p)
	if err != nil {
		return zero, err
	}
	receipt, err := q.ClaimConversion(ctx, sqlc.ClaimConversionParams{RequestID: requestID, SourceID: id, PreviewDigest: digest, CurrentPreview: string(preview), ProjectID: uuid.NewV7().String(), ProjectName: p.ProjectName, CreatedAt: time.Now().UnixMilli()})
	if errors.Is(err, sql.ErrNoRows) {
		return zero, fmt.Errorf("%w: conversion already requested", ErrProjectConflict)
	}
	if err != nil {
		return zero, err
	}
	if p.Digest != digest {
		receipt, err = q.StopConversion(ctx, sqlc.StopConversionParams{Request: requestID, Phase: "expired"})
		if err != nil {
			return zero, err
		}
	} else if err := q.ProtectConversionSends(ctx, id); err != nil {
		return zero, err
	}
	if err := tx.Commit(); err != nil {
		return zero, err
	}
	return receipt, nil
}

func (s *Service) Conversion(ctx context.Context, requestID string) (sqlc.ProjectConversion, error) {
	return s.q.GetConversion(ctx, requestID)
}

func (s *Service) CancelConversion(ctx context.Context, id string) (sqlc.ProjectConversion, error) {
	job, err := s.q.StopConversion(ctx, sqlc.StopConversionParams{Request: id, Phase: "cancelled"})
	if errors.Is(err, sql.ErrNoRows) {
		return s.Conversion(ctx, id)
	}
	if err == nil && s.WakeConvertedInputs != nil {
		s.WakeConvertedInputs()
	}
	return job, err
}
