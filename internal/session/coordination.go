package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner/outbound"
)

// WakeSession signals committed inputs from any producer. Never call it before commit.
func (s *Service) WakeSession(sessionID int64) {
	s.coordinationMu.Lock()
	if gate := s.delivery[sessionID]; gate != nil {
		gate.retry.reset()
	}
	s.coordinationMu.Unlock()
	s.activityChanged()
	s.signal(sessionID)
	s.Wake()
}

// The gate orders native operations for one Session. SQLite orders receipt insertion.
type deliveryGate struct {
	token         chan struct{}
	queuedOffline atomic.Bool
	turnOffline   atomic.Bool
	queueBlocked  atomic.Bool // non-steer queued inputs wait until an active run settles or stops
	steerBlocked  atomic.Bool // a steer fallback (e.g. CLI) also waits until settlement
	retry         retryBackoff
}

func (g *deliveryGate) clearBlocked() {
	g.queueBlocked.Store(false)
	g.steerBlocked.Store(false)
}

func (s *Service) sessionGate(id int64) *deliveryGate {
	s.coordinationMu.Lock()
	defer s.coordinationMu.Unlock()
	gate := s.delivery[id]
	if gate == nil {
		gate = &deliveryGate{token: make(chan struct{}, 1)}
		s.delivery[id] = gate
	}
	return gate
}

var errBotDeleting = errors.New("bot deletion in progress")

// botFence prevents deletion while the Bot has native work or private file writes.
func (s *Service) botFence(botID string) *sync.RWMutex {
	s.coordinationMu.Lock()
	defer s.coordinationMu.Unlock()
	fence := s.botFences[botID]
	if fence == nil {
		fence = &sync.RWMutex{}
		s.botFences[botID] = fence
	}
	return fence
}

// Admission retries if deletion holds the write lock.
func (s *Service) enterNative(botID string) (func(), error) {
	fence := s.botFence(botID)
	if !fence.TryRLock() {
		return nil, errBotDeleting
	}
	return fence.RUnlock, nil
}

// tryDelivery never waits behind native work. The current owner always
// wakes the dispatcher on release, including after Stop and recovery.
func (s *Service) tryDelivery(gate *deliveryGate) (release func(), ok bool) {
	select {
	case gate.token <- struct{}{}:
		return func() { <-gate.token; s.Wake() }, true
	default:
		return nil, false
	}
}

func (s *Service) lockSession(ctx context.Context, id int64) (func(), error) {
	gate := s.sessionGate(id)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case gate.token <- struct{}{}:
		return func() { <-gate.token; s.Wake() }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// The dispatcher and each independent Session share the same backoff policy.
// All fields are protected by coordinationMu.
type retryBackoff struct {
	timer *time.Timer
	delay time.Duration
}

func (r *retryBackoff) reset() {
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	r.delay = 0
}

func (s *Service) resetRetries() {
	s.dispatchRetry.reset()
	for _, gate := range s.delivery {
		gate.retry.reset()
	}
}

const initialRetry = 100 * time.Millisecond

func (s *Service) scheduleRetry(r *retryBackoff) time.Duration {
	s.coordinationMu.Lock()
	defer s.coordinationMu.Unlock()
	if s.ctx.Err() != nil || r.timer != nil {
		return 0
	}
	delay := max(initialRetry, r.delay)
	r.delay = min(delay*2, 30*time.Second)
	r.timer = time.AfterFunc(delay, func() {
		s.coordinationMu.Lock()
		r.timer = nil
		s.coordinationMu.Unlock()
		s.Wake()
	})
	return delay
}

func (s *Service) retrySession(ctx context.Context, id int64) {
	delay := s.scheduleRetry(&s.sessionGate(id).retry)
	if delay == 0 {
		return
	}
	level := slog.LevelDebug
	if delay == initialRetry {
		level = slog.LevelInfo
	}
	slog.Log(ctx, level, "session retry scheduled", "session", id, "delay_ms", delay.Milliseconds())
}

// Registration and cancellation share a boundary so Wait cannot miss a worker.
func (s *Service) startWorker(work func()) bool {
	s.coordinationMu.Lock()
	defer s.coordinationMu.Unlock()
	if s.ctx.Err() != nil {
		return false
	}
	s.wg.Go(work)
	return true
}

func (s *Service) dispatch(ctx context.Context) error {
	if s.leaseUntil.Load() != 0 {
		return nil
	}
	pending, err := s.q.ListPendingSubmissions(ctx, 0)
	if err != nil {
		return err
	}
	sessions := make(map[int64]struct{})
	inputSessions := make(map[int64]struct{}, len(pending))
	for _, p := range pending {
		inputSessions[p.SessionID] = struct{}{}
	}
	stops, err := s.q.ListStopPendingSessions(ctx)
	if err != nil {
		return err
	}
	for _, id := range stops {
		sessions[id] = struct{}{}
	}
	for _, p := range pending {
		if _, waiting := s.waiting.Load(p.ID); waiting {
			continue
		}
		gate := s.sessionGate(p.SessionID)
		if p.WhenBusy == "steer" {
			if gate.steerBlocked.Load() {
				continue
			}
		} else if gate.queueBlocked.Load() {
			continue
		}
		sessions[p.SessionID] = struct{}{}
	}
	// A queued action waits outside the delivery gate: the gate orders delivery, and the action needs
	// the turn finished rather than the gate. It applies after delivery released the gate, and only
	// for a session without input: a session with input settles first, and that settlement dispatches
	// again. A retry here would hold the gate of the session behind a backoff and delay its input.
	queued, err := s.q.ListSessionActionSessions(ctx)
	if err != nil {
		return err
	}
	withAction := make(map[int64]struct{}, len(queued))
	for _, id := range queued {
		if _, hasInput := inputSessions[id]; hasInput {
			continue
		}
		withAction[id] = struct{}{}
		sessions[id] = struct{}{}
	}
	for id := range sessions {
		gate := s.sessionGate(id)
		s.coordinationMu.Lock()
		retrying := gate.retry.timer != nil
		s.coordinationMu.Unlock()
		if retrying {
			continue
		}
		release, ok := s.tryDelivery(gate)
		if !ok {
			continue
		}
		_, action := withAction[id]
		if !s.startWorker(func() {
			s.deliverSession(s.ctx, id, "")
			release()
			if action {
				s.applySessionActions(s.ctx, id)
			}
		}) {
			release()
		}
	}
	return nil
}

var errParkedBusy = errors.New("queued input waiting for active run")

func (s *Service) deliverSession(ctx context.Context, id int64, until string) {
	if err := s.reconcileSession(ctx, id, until); err != nil {
		if errors.Is(err, errParkedBusy) {
			return
		}
		if ctx.Err() == nil {
			slog.DebugContext(ctx, "session reconciliation deferred", "session", id, "reason", admissionRetryReason(err))
		}
		s.retrySession(ctx, id)
	}
}

func receiptTrace(id int64, request string) *slog.Logger {
	digest := sha256.Sum256([]byte(request)) // A Web caller can supply an arbitrary request ID.
	return slog.With("session", id, "request_hash", hex.EncodeToString(digest[:16]))
}

func settlementTraceReason(out engine.Outcome) string {
	if out.Status == "done" {
		return "done"
	}
	switch out.Reason {
	case "aborted", "withdrawn", "stopped", "interrupted", "no_model", "model_error", "nothing_to_answer":
		return out.Reason
	case rejectedBusy:
		return "session_busy"
	default:
		return "unknown"
	}
}

func admissionRetryReason(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, outbound.ErrOffline):
		return "environment_offline"
	case errors.Is(err, engine.ErrBusy), errors.Is(err, engine.ErrOriginBusy), errors.Is(err, engine.ErrCLIQueueFull), errors.Is(err, engine.ErrCLITargetBusy):
		return "session_busy"
	case errors.Is(err, engine.ErrStaleRunTarget):
		return "stale_target"
	case errors.Is(err, engine.ErrMaintenance):
		return "maintenance"
	case errors.Is(err, engine.ErrModelsPending):
		return "model_discovery"
	case errors.Is(err, errStopPending):
		return "stop_pending"
	case errors.Is(err, errBotDeleting):
		return "bot_deletion"
	default:
		return "unknown"
	}
}

// WithBotIO serializes private file writes with Bot deletion. Delayed callers recheck existence.
func (s *Service) WithBotIO(ctx context.Context, botID string, fn func() error) error {
	fence := s.botFence(botID)
	fence.RLock()
	defer fence.RUnlock()
	if err := db.RequireBotExists(ctx, s.q, botID); err != nil {
		return err
	}
	return fn()
}

// ReconcileBotDeletion retries cleanup under the same fence as the receipt path.
func (s *Service) ReconcileBotDeletion(ctx context.Context, deleted db.DeletedBot) {
	fence := s.botFence(deleted.BotID)
	if !fence.TryLock() {
		return
	}
	defer fence.Unlock()
	if s.ReclaimBotDeletion != nil {
		s.ReclaimBotDeletion(ctx, deleted)
	}
}
