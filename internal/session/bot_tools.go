package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	tasksvc "github.com/recally-io/dex/internal/task"
)

// outcomeSeparator joins the answer and the decision that control writes for an action question.
const outcomeSeparator = "\n\n"

// errBotCaller means that the conversation or the input of a bot tool call may not use the tool.
var errBotCaller = errors.New("bot tool not allowed here")

const maxDeleteReason = 350

const (
	deleteAction = "delete"
	toolAction   = "tool"
)

// approval stores tool authorization or the fingerprint of the process warning.
type questionAction struct{ kind, botID, approve, approval string }

func (a *questionAction) store(p *sqlc.CreateQuestionParams) {
	if a == nil {
		return
	}
	p.Action = sql.NullString{String: a.kind, Valid: true}
	p.ActionBotID = sql.NullString{String: a.botID, Valid: true}
	p.ApproveText = sql.NullString{String: a.approve, Valid: true}
	p.Approval = sql.NullString{String: a.approval, Valid: a.approval != ""}
}

func (a *questionAction) allowed(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, userInput bool) error {
	if a.kind == toolAction {
		return nil
	}
	if !userInput {
		return fmt.Errorf("%w: this action needs a user input in this conversation", ErrQuestionInvalid)
	}
	if a.botID == r.BotID {
		return fmt.Errorf("%w: a Bot cannot delete itself", ErrQuestionInvalid)
	}
	if err := db.CheckDeleteBot(ctx, q, a.botID); err != nil {
		return err
	}
	_, fingerprint, err := unknownProcessWarning(ctx, q, a.botID)
	if err == nil && fingerprint != a.approval {
		return errUnknownProcessesChanged
	}
	return err
}

var errUnknownProcessesChanged = errors.New("unknown process records changed; request a new confirmation")

func unknownProcessWarning(ctx context.Context, q *sqlc.Queries, botID string) (string, string, error) {
	processes, err := q.ListUnknownBotProcesses(ctx, botID)
	if err != nil {
		return "", "", err
	}
	data, err := json.Marshal(processes)
	if err != nil {
		return "", "", err
	}
	key := sha256.Sum256(data)
	fingerprint := strconv.Quote(hex.EncodeToString(key[:]))
	if len(processes) == 0 {
		return "", fingerprint, nil
	}
	var summary strings.Builder
	fmt.Fprintf(&summary, " Unknown processes: %d. Dex will not signal them. Check them manually before approving. Use the Bot's Sessions and process_list to inspect the full list and working directories.", len(processes))
	for _, process := range processes[:min(len(processes), 3)] {
		label, _ := cutRunes(strings.Join(strings.Fields(process.Label), " "), 24)
		fmt.Fprintf(&summary, " %s (PID %d; directory hidden).", strconv.QuoteToGraphic(label), process.Pid)
	}
	if len(processes) > 3 {
		summary.WriteString(" Other process details omitted.")
	}
	return summary.String(), fingerprint, nil
}

// ToolAskDelete saves a question. Only a subsequent Owner receipt can delete the Bot.
func (s *Service) ToolAskDelete(ctx context.Context, r engine.TaskContext, botID, botName, reason string) (QuestionInfo, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" || utf8.RuneCountInString(reason) > maxDeleteReason {
		return QuestionInfo{}, fmt.Errorf("%w: a reason of 1 to %d characters", ErrQuestionInvalid, maxDeleteReason)
	}
	name := strings.Join(strings.Fields(botName), " ")
	warning, fingerprint, err := unknownProcessWarning(ctx, s.q, botID)
	if err != nil {
		return QuestionInfo{}, err
	}
	approve := "Delete " + name
	text := fmt.Sprintf("Permanently delete Bot %q (%s)? This removes its Sessions, Tasks, private files and secrets. Shared Artifacts stay.%s Reason: %s", name, botID, warning, reason)
	if utf8.RuneCountInString(text) > maxQuestion {
		base := strings.TrimSuffix(text, reason)
		reason, _ = cutRunes(reason, max(0, maxQuestion-utf8.RuneCountInString(base)))
		text = base + reason
	}
	return s.askQuestion(ctx, r, AskUserArgs{Question: text, Options: []string{approve, "Cancel"}}, &questionAction{kind: deleteAction, botID: botID, approve: approve, approval: fingerprint})
}

type answerDecision struct {
	Content  string
	Outcome  sql.NullString
	deletion *db.DeletedBot
}

type deleteReservation struct {
	botID   string
	release func()
	lease   *engine.DeleteLease
	err     error
}

func (s *Service) reserveAnswerDelete(ctx context.Context, botID, sourceKey, origin string, m Message) deleteReservation {
	if m.AnswersQuestion == "" || !s.ownerOrigin(origin) {
		return deleteReservation{}
	}
	if _, err := s.q.GetSubmission(ctx, m.ID); err == nil {
		return deleteReservation{}
	}
	if sourceKey != "" {
		if _, err := s.q.GetSubmissionBySource(ctx, sql.NullString{String: sourceKey, Valid: true}); err == nil {
			return deleteReservation{}
		}
	}
	row, err := s.q.GetQuestion(ctx, m.AnswersQuestion)
	if err != nil || row.BotID != botID || row.Status != "open" || row.Action.String != deleteAction || NormalizeText(m.Content) != NormalizeText(row.ApproveText.String) || !row.ActionBotID.Valid {
		return deleteReservation{}
	}
	r := deleteReservation{botID: row.ActionBotID.String}
	fence := s.botFence(r.botID)
	if !fence.TryLock() {
		r.err = db.ErrBotBusy
		return r
	}
	r.lease, r.err = s.engine.ReserveDelete(ctx, r.botID)
	if r.err != nil {
		fence.Unlock()
		return r
	}
	r.release = fence.Unlock
	return r
}

func (r deleteReservation) finish() {
	if r.lease != nil {
		r.lease.Abort()
	}
	if r.release != nil {
		r.release()
	}
}

// decide uses the question read by the receipt writer, never a target name returned by a model.
func (d *answerDecision) decide(ctx context.Context, tx *sql.Tx, q *sqlc.Queries, row sqlc.Question, answer string, owner bool, r deleteReservation, now time.Time) error {
	approved := owner && NormalizeText(answer) == NormalizeText(row.ApproveText.String)
	switch row.Action.String {
	case deleteAction:
	case toolAction:
		a, err := approvalOf(row)
		if err != nil {
			return err
		}
		d.setOutcome(toolOutcome(a.Tool, approved))
		return nil
	default:
		return fmt.Errorf("unknown question action %q", row.Action.String)
	}
	id := row.ActionBotID.String
	if !approved {
		d.setOutcome(fmt.Sprintf("dex: Not approved. Bot (%s) is not deleted.", id))
		return nil
	}
	refused := func(err error) {
		d.setOutcome(fmt.Sprintf("dex: Approved, but Bot (%s) is not deleted: %s.", id, err))
	}
	if err := db.CheckDeleteBot(ctx, q, id); err != nil {
		if errors.Is(err, db.ErrBotBusy) || errors.Is(err, db.ErrBotMissing) || errors.Is(err, db.ErrDefaultBot) {
			refused(err)
			return nil
		}
		return err
	}
	if r.botID != id || r.lease == nil {
		refused(db.ErrBotBusy)
		return nil
	}
	_, fingerprint, err := unknownProcessWarning(ctx, q, id)
	if err != nil {
		return err
	}
	if row.Approval.String != fingerprint {
		refused(errUnknownProcessesChanged)
		return nil
	}
	deleted, err := db.DeleteBotData(ctx, tx, db.DeleteBotOptions{BotID: id, Now: now, RecordPendingCleanup: true, ExcludeQuestionID: row.ID})
	if err != nil {
		return err
	}
	for _, mainID := range deleted.DismissedMainSessionIDs {
		main, err := q.GetSession(ctx, mainID)
		if err != nil {
			return err
		}
		if err := promoteTaskQuestion(ctx, q, main, now.UnixMilli()); err != nil {
			return err
		}
	}
	ledger := tasksvc.NewLedger(q)
	for _, taskID := range deleted.UnblockedTaskIDs {
		task, err := q.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if err := ledger.WakeIfUnblocked(ctx, task, now.UnixMilli()); err != nil {
			return err
		}
	}
	d.deletion = &deleted
	d.setOutcome(fmt.Sprintf("dex: Approved. Bot %q (%s) is permanently deleted; private resource cleanup is running.", deleted.Name, deleted.BotID))
	return nil
}

func (d *answerDecision) setOutcome(outcome string) {
	d.Outcome = sql.NullString{String: outcome, Valid: true}
	d.Content += outcomeSeparator + outcome
}

// ToolBotCaller checks the source of a bot tool call. Reading needs Main, a Web Session,
// or an automation session. Changing a bot also needs an Owner input in that conversation.
func (s *Service) ToolBotCaller(ctx context.Context, r engine.TaskContext, change bool) error {
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return err
	}
	if !change {
		if !Writable(conv.ChannelKey) && !strings.HasPrefix(conv.ChannelKey, "automation:") {
			return fmt.Errorf("%w: bot tools need Main, a Session, or an automation session", errBotCaller)
		}
		return nil
	}
	if !Writable(conv.ChannelKey) {
		return fmt.Errorf("%w: changing a bot needs Main or a Session", errBotCaller)
	}
	source, err := s.q.GetSubmission(ctx, r.SourceRequestID)
	if err != nil {
		return err
	}
	if source.SessionID != conv.ID || source.Kind != "message" || !s.ownerOrigin(source.Origin) {
		return fmt.Errorf("%w: changing a bot needs a user input in this conversation", errBotCaller)
	}
	return nil
}
