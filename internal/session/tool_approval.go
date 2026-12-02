package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// ToolPlugin is the state of the plugin of a plugin tool. The config of the plugin or its Source can
// choose the target of the call, so an approval holds only for the same package and config.
type ToolPlugin struct {
	Name             string `json:"name"`
	Digest           string `json:"digest"`
	Generation       int64  `json:"generation"`
	SourceID         string `json:"sourceId"`
	SourceGeneration int64  `json:"sourceGeneration"`
}

// ToolApproval is one tool call that a policy asks the Owner about.
type ToolApproval struct {
	Tool string
	// Digest identifies the effective arguments of the call: the arguments that the tool gets.
	Digest string
	// Plugin is set for a plugin tool.
	Plugin *ToolPlugin
	// Reason is why the policy asks.
	Reason string
	// Preview is the full call that the Owner approves, as JSON: the effective arguments, and the
	// plugin, Source and config that choose the target, without secret values. It is empty when
	// Dex cannot show the call in full; then the Owner cannot approve it.
	Preview string
}

// maxToolCall is the largest Preview, in bytes, that a Question shows.
const maxToolCall = 128 << 10

// ErrApprovalNeedsReview means that the answer approves a tool call where the full call is not in
// view. Only the Session card in the dex web app shows it. The answer is not stored.
var ErrApprovalNeedsReview = errors.New("approve this tool call in its Session in the dex web app, which shows the full call")

// storedApproval is questions.approval. UsedBy is the operation key of the call that used it.
// ToolCall is the Preview that the Owner sees, and ToolCallDigest its SHA-256. An approval without
// them comes from an older Dex that did not show the full call, and it approves nothing.
type storedApproval struct {
	Tool           string      `json:"tool"`
	Digest         string      `json:"argsDigest"`
	Plugin         *ToolPlugin `json:"plugin"`
	UsedBy         string      `json:"usedBy"`
	ToolCall       string      `json:"toolCall,omitempty"`
	ToolCallDigest string      `json:"toolCallDigest,omitempty"`
}

func approvalOf(row sqlc.Question) (storedApproval, error) {
	var a storedApproval
	if !row.Approval.Valid {
		return a, errors.New("a tool question has no approval")
	}
	return a, json.Unmarshal([]byte(row.Approval.String), &a)
}

// matches reports whether the approval is of this call, with the full call that the Owner saw.
func (a storedApproval) matches(call ToolApproval) bool {
	return a.ToolCallDigest != "" && a.ToolCallDigest == previewDigest(call.Preview) && a.Tool == call.Tool && a.Digest == call.Digest && (a.Plugin == nil) == (call.Plugin == nil) &&
		(a.Plugin == nil || *a.Plugin == *call.Plugin)
}

func previewDigest(preview string) string {
	sum := sha256.Sum256([]byte(preview))
	return hex.EncodeToString(sum[:])
}

func toolOutcome(tool string, approved bool) string {
	if approved {
		return fmt.Sprintf("dex: Approved once. Retry the same %s call with the same arguments now.", tool)
	}
	return fmt.Sprintf("dex: Not approved. Do not run the %s call.", tool)
}

func approveOption(tool string) string { return "Allow " + tool + " once" }

// ToolApprove decides a call that a policy asks the Owner about. It allows the call when the
// current Question of this Session is the Owner's approval of the same call, and the run of the
// approval answer makes the call before the answer settles. It then marks the approval used by
// this call, so one approval allows one call. Otherwise it asks the Owner with a Question and
// returns why the call does not run. A Session that cannot hold the Question denies the call.
func (s *Service) ToolApprove(ctx context.Context, r engine.TaskContext, call ToolApproval) (bool, string, error) {
	if call.Preview == "" || len(call.Preview) > maxToolCall || !utf8.ValidString(call.Preview) {
		return false, CannotShowCall(call.Tool), nil
	}
	approval, err := json.Marshal(storedApproval{Tool: call.Tool, Digest: call.Digest, Plugin: call.Plugin, ToolCall: call.Preview, ToolCallDigest: previewDigest(call.Preview)})
	if err != nil {
		return false, "", err
	}
	text, options, encoded, err := questionText(AskUserArgs{Question: approvalQuestion(call), Options: []string{approveOption(call.Tool), "Deny"}})
	if err != nil {
		return false, "", err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return false, "", err
	}
	defer func() { _ = tx.Rollback() }()
	used, err := useApproval(ctx, q, r, call)
	if err != nil {
		return false, "", err
	}
	if used {
		return true, "", tx.Commit()
	}
	action := &questionAction{kind: toolAction, botID: r.BotID, approve: options[0], approval: string(approval)}
	_, sessionID, err := s.askIn(ctx, q, r, text, options, encoded, action)
	switch {
	case errors.Is(err, errQuestionOpen):
		return false, "The Session already has a Question that waits, so Dex cannot ask the Owner about this call. Nothing ran. End your turn.", nil
	case errors.Is(err, ErrQuestionInvalid), errors.Is(err, ErrQuestionClosed), errors.Is(err, errSessionInvalid):
		return false, "A tool policy asks the Owner about this call, but this Session cannot ask the Owner. Only Main and top-level Web Sessions with an active input can. Nothing ran.", nil
	case err != nil:
		return false, "", err
	}
	if sessionID != 0 {
		if err := tx.Commit(); err != nil {
			return false, "", err
		}
		s.Changes.Publish(change.TopicSessions, change.TopicBoard)
		s.signal(sessionID)
	}
	return false, fmt.Sprintf("Dex asked the Owner to approve this %s call in this Session. Nothing ran. End your turn now. After the Owner approves, make the same call again.", call.Tool), nil
}

// CannotShowCall is the reason for a call that a policy asks about when Dex cannot show the Owner
// the full call. The Owner cannot approve what they cannot see, so the call does not run.
func CannotShowCall(tool string) string {
	return fmt.Sprintf("A tool policy asks the Owner about this %s call, but Dex cannot show the Owner the full call and its target, so the Owner cannot approve it. Nothing ran.", tool)
}

// approvalQuestion fits the question limit. The Question does not hold the call: the Session card
// shows the full call next to it.
func approvalQuestion(call ToolApproval) string {
	text := fmt.Sprintf("Allow one %s call? Review the full call in this Session in the dex web app before you approve.", call.Tool)
	if reason := strings.Join(strings.Fields(call.Reason), " "); reason != "" {
		text += " Policy: " + reason
	}
	if utf8.RuneCountInString(text) > maxQuestion {
		text = string([]rune(text)[:maxQuestion-1]) + "…"
	}
	return text
}

// useApproval marks the Owner's approval of this call as used. The current Question of the caller's
// Session must be an approved tool Question for the same call, its answer must be an input of the
// caller's live run, and the answer must not have settled.
func useApproval(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, call ToolApproval) (bool, error) {
	conv, _, err := liveToolSource(ctx, q, r)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, errSessionInvalid) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if conv.ArchivedAt.Valid {
		return false, nil
	}
	row, err := q.GetCurrentQuestion(ctx, conv.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if row.Action.String != toolAction || row.Status != "answered" || row.BotID != r.BotID || !slices.Contains(r.RunInputIDs, row.AnswerSubmissionID.String) {
		return false, nil
	}
	stored, err := approvalOf(row)
	if err != nil || !stored.matches(call) || row.Outcome.String != toolOutcome(stored.Tool, true) {
		return false, nil //nolint:nilerr // an unreadable approval allows nothing.
	}
	answer, err := q.GetSubmission(ctx, row.AnswerSubmissionID.String)
	if err != nil {
		return false, err
	}
	if answer.SessionID != conv.ID || answer.Status != "pending" {
		return false, nil
	}
	n, err := q.UseToolApproval(ctx, sqlc.UseToolApprovalParams{ID: row.ID, Key: r.Key})
	return n == 1, err
}
