package session

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// MaxRunnerBlockers bounds the work that a refused change of a bot's default Runner lists.
const MaxRunnerBlockers = 50

// RunnerWork is the work that refused a change of a bot's default Runner. The guard reads it in
// its write transaction, so the lists show the work that Count counts. Each list holds at most
// MaxRunnerBlockers rows.
type RunnerWork struct {
	Count     int64
	Inputs    []sqlc.ListDefaultSessionInputsRow
	Processes []sqlc.ListDefaultSessionProcessesRow
	Stops     []int64 // the Sessions whose native cancellation has not ended
}

// The kinds of a RunnerBlocker.
const (
	// BlockerPendingInput is input that native execution has no record of.
	BlockerPendingInput = "pending_input"
	// BlockerNativeInput is input that native execution has a record of, or that dex could not
	// check.
	BlockerNativeInput = "native_input"
	// BlockerStopping is a Stop that has not ended: a Session cancellation or a Stop request
	// for one input.
	BlockerStopping = "stopping"
	// BlockerProcess is a starting or running Process.
	BlockerProcess = "process"
)

// RunnerBusy is the body of a refused change of a bot's default Runner. It names work only by
// Session, request ID, and kind. It has no content, title, origin, command, or path.
type RunnerBusy struct {
	Error string `json:"error"`
	Code  string `json:"code"`
	RunnerBlockers
}

// RunnerBlockers is the work that blocks a change of a bot's default Runner.
type RunnerBlockers struct {
	// Count is the number of items that the guard counted.
	Count int64 `json:"count"`
	// Truncated is true when Blockers shows fewer items than Count.
	Truncated bool            `json:"truncated"`
	Blockers  []RunnerBlocker `json:"blockers"`
}

// RunnerBlocker is one item of work that refused the change.
type RunnerBlocker struct {
	Kind      string `json:"kind"`
	SessionID int64  `json:"sessionId"`
	// InputID is the request ID of an input. It is empty for other kinds.
	InputID string `json:"inputId,omitzero"`
	// ProcessID is the ID of a Process as the session lists it. It is empty for other kinds.
	ProcessID string `json:"processId,omitzero"`
	// Source is web, channel, automation, or other for an input.
	Source string `json:"source,omitzero"`
	// Withdrawable is true only for a pending_input that a withdrawal before admission can take
	// now. The withdrawal checks again.
	Withdrawable bool `json:"withdrawable"`
}

// RunnerBusy describes the work w for a refused change of the default Runner of botID. It reads
// native state after the guard released the control writer, and it does not wait for a Runner,
// so the result is advice: the withdrawal checks again. A failed check shows native_input, which
// is not withdrawable.
func (s *Service) RunnerBusy(ctx context.Context, botID, message string, w RunnerWork) RunnerBusy {
	return RunnerBusy{Error: message, Code: "runner_busy", RunnerBlockers: s.RunnerBlockers(ctx, botID, w)}
}

// RunnerBlockers describes the work w of botID, as RunnerBusy does. The caller must not hold a
// control transaction.
func (s *Service) RunnerBlockers(ctx context.Context, botID string, w RunnerWork) RunnerBlockers {
	out := RunnerBlockers{Count: w.Count, Blockers: []RunnerBlocker{}}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, in := range w.Inputs {
		out.Blockers = append(out.Blockers, s.inputBlocker(ctx, botID, in))
	}
	for _, p := range w.Processes {
		out.Blockers = append(out.Blockers, RunnerBlocker{Kind: BlockerProcess, SessionID: p.SessionID, ProcessID: "command-" + p.ID})
	}
	for _, id := range w.Stops {
		out.Blockers = append(out.Blockers, RunnerBlocker{Kind: BlockerStopping, SessionID: id})
	}
	out.Blockers = out.Blockers[:min(len(out.Blockers), MaxRunnerBlockers)]
	out.Truncated = int64(len(out.Blockers)) < w.Count
	return out
}

func (s *Service) inputBlocker(ctx context.Context, botID string, in sqlc.ListDefaultSessionInputsRow) RunnerBlocker {
	b := RunnerBlocker{Kind: BlockerNativeInput, SessionID: in.SessionID, InputID: in.ID, Source: "other"}
	sub, err := s.q.GetSubmission(ctx, in.ID)
	if err != nil {
		return b
	}
	b.Source = inputSource(sub.Origin)
	conv, err := s.q.GetSession(ctx, in.SessionID)
	// Check the scope before any native read. A stored admission marker is enough to refuse.
	if err != nil || sub.SessionID != in.SessionID || conv.BotID != botID || sub.AdmittedAt.Valid {
		return b
	}
	if sub.StopRequested != 0 || conv.AbortPending != 0 {
		b.Kind = BlockerStopping
		return b
	}
	if recorded, err := s.nativeRecord(ctx, conv, sub.ID); err != nil || recorded {
		return b
	}
	b.Kind = BlockerPendingInput
	b.Withdrawable, err = s.withdrawableBeforeAdmission(ctx, botID, sub, conv)
	b.Withdrawable = b.Withdrawable && err == nil
	return b
}

// inputSource names where an input came from without its channel or peer.
func inputSource(origin string) string {
	switch {
	case origin == "web", origin == "automation":
		return origin
	case isChannelOrigin(origin):
		return "channel"
	default:
		return "other"
	}
}

// nativeRecord reports whether native execution has a record of input id in session conv. Without
// a native conversation the input cannot have been admitted. On an error the caller must treat
// the input as recorded.
func (s *Service) nativeRecord(ctx context.Context, conv sqlc.Session, id string) (bool, error) {
	if !conv.ExecutionID.Valid {
		return false, nil
	}
	outcome, err := s.engine.PeekWithdrawal(ctx, engine.Ref{BotID: conv.BotID, ID: conv.ExecutionID.Int64}, id)
	if err != nil {
		return true, err
	}
	return outcome != engine.NotAdmitted, nil
}

// withdrawableBeforeAdmission reports whether the control state lets a withdrawal before admission
// take input sub of session conv in bot botID: a pending message of a writable session that no
// Stop holds and that answers no decided question. It does not read native state.
func (s *Service) withdrawableBeforeAdmission(ctx context.Context, botID string, sub sqlc.Submission, conv sqlc.Session) (bool, error) {
	if sub.Kind != "message" || sub.Status != "pending" || sub.StopRequested != 0 || sub.AdmittedAt.Valid || sub.SessionID != conv.ID ||
		conv.BotID != botID || conv.AbortPending != 0 || !acceptsInput(conv.ChannelKey, conv.ParentID) {
		return false, nil
	}
	decided, err := s.q.GetQuestionByAnswer(ctx, sql.NullString{String: sub.ID, Valid: true})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return true, nil
	case err != nil:
		return false, err
	}
	return !decided.Outcome.Valid, nil
}
