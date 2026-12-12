package session

import (
	"context"
	"database/sql"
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
	Scope  *TaskToolScope
	// Reason and Arguments tell the Owner what the call does. Arguments is JSON.
	Reason, Arguments string
}

// storedApproval is questions.approval. UsedBy is the operation key of the call that used it.
type storedApproval struct {
	Tool    string         `json:"tool"`
	Digest  string         `json:"argsDigest"`
	Plugin  *ToolPlugin    `json:"plugin"`
	UsedBy  string         `json:"usedBy"`
	Scope   *TaskToolScope `json:"scope,omitempty"`
	Claimed int64          `json:"claimed,omitzero"`
}

func approvalOf(row sqlc.Question) (storedApproval, error) {
	var a storedApproval
	if !row.Approval.Valid {
		return a, errors.New("a tool question has no approval")
	}
	return a, json.Unmarshal([]byte(row.Approval.String), &a)
}

func (a storedApproval) matches(call ToolApproval) bool {
	return a.Tool == call.Tool && a.Digest == call.Digest && (a.Plugin == nil) == (call.Plugin == nil) &&
		(a.Plugin == nil || *a.Plugin == *call.Plugin) && (a.Scope == nil) == (call.Scope == nil) &&
		(a.Scope == nil || *a.Scope == *call.Scope)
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
	approval, err := json.Marshal(storedApproval{Tool: call.Tool, Digest: call.Digest, Plugin: call.Plugin, Scope: call.Scope})
	if err != nil {
		return false, "", err
	}
	question := approvalQuestion(call)
	if call.Scope != nil {
		question = fmt.Sprintf("Allow one %s call for %s in %s on Runner %s? This command has the permissions of that environment. Arguments: %s", call.Tool, call.Scope.TaskKey, call.Scope.Project, call.Scope.Runner, call.Arguments)
		if call.Arguments == "" || utf8.RuneCountInString(question) > maxQuestion {
			return false, "The complete arguments and target cannot be shown for approval. Nothing ran.", nil
		}
	}
	text, options, encoded, err := questionText(AskUserArgs{Question: question, Options: []string{approveOption(call.Tool), "Deny"}})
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
	if call.Scope != nil {
		actual, err := taskToolScope(ctx, q, r, call.Scope.Arguments, call.Scope.Effect)
		if err != nil || actual != *call.Scope {
			return false, "The Task scope or execution target changed. Nothing ran.", err
		}
		prior, err := q.PriorTaskEffect(ctx, sqlc.PriorTaskEffectParams{TaskID: actual.TaskID, Effect: actual.Effect, Key: r.Key})
		if err != nil {
			return false, "", err
		}
		if prior {
			return false, "This exact command was already claimed for the Task. Inspect the actual outcome; do not replay it. Nothing ran.", nil
		}
	}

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

// approvalQuestion fits the question limit. The arguments are cut first.
func approvalQuestion(call ToolApproval) string {
	reason := strings.Join(strings.Fields(call.Reason), " ")
	head := fmt.Sprintf("Allow one %s call?", call.Tool)
	if reason != "" {
		head += " Policy: " + reason
	}
	if utf8.RuneCountInString(head) > maxQuestion-40 {
		head = string([]rune(head)[:maxQuestion-41]) + "…"
	}
	args := strings.Join(strings.Fields(call.Arguments), " ")
	if room := maxQuestion - utf8.RuneCountInString(head) - len(" Arguments: "); utf8.RuneCountInString(args) > room {
		args = string([]rune(args)[:room-1]) + "…"
	}
	return head + " Arguments: " + args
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
