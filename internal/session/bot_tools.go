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

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// outcomeSeparator joins the answer and the decision that control writes for an action question.
const outcomeSeparator = "\n\n"

// errBotCaller means that the conversation or the input of a bot tool call may not use the tool.
var errBotCaller = errors.New("bot tool not allowed here")

const maxDeleteReason = 350

const deleteAction = "delete"

// The approval stores the fingerprint of the process warning.
type questionAction struct{ botID, approve, approval string }

func (a *questionAction) store(p *sqlc.CreateQuestionParams) {
	if a == nil {
		return
	}
	p.Action = sql.NullString{String: deleteAction, Valid: true}
	p.ActionBotID = sql.NullString{String: a.botID, Valid: true}
	p.ApproveText = sql.NullString{String: a.approve, Valid: true}
	p.Approval = sql.NullString{String: a.approval, Valid: a.approval != ""}
}

func (a *questionAction) allowed(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, userInput bool) error {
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
	fmt.Fprintf(&summary, " Unknown processes: %d. Dex will not signal them. Check them manually before approving. Use the Bot's Sessions and monitor_list to inspect recent processes and working directories.", len(processes))
	for _, process := range processes[:min(len(processes), 3)] {
		rawLabel := strings.Join(strings.Fields(process.Label), " ")
		if rawLabel == "" {
			rawLabel = "process " + process.ID[max(0, len(process.ID)-8):]
		}
		label, _ := cutRunes(rawLabel, 24)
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
	text := fmt.Sprintf("Permanently delete Bot %q (%s)? This removes its Sessions, private files and secrets. Shared Artifacts stay.%s Reason: %s", name, botID, warning, reason)
	if utf8.RuneCountInString(text) > maxQuestion {
		base := strings.TrimSuffix(text, reason)
		reason, _ = cutRunes(reason, max(0, maxQuestion-utf8.RuneCountInString(base)))
		text = base + reason
	}
	return s.askQuestion(ctx, r, AskUserArgs{Question: text, Options: []string{approve, "Cancel"}}, &questionAction{botID: botID, approve: approve, approval: fingerprint})
}

type answerDecision struct {
	Content            string
	Outcome            sql.NullString
	SourceSubmissionID string
	deletion           *db.DeletedBot
}

type deleteReservation struct {
	botID   string
	release func()
	lease   *engine.DeleteLease
	err     error
}

func (s *Service) reserveAnswerDelete(ctx context.Context, botID, sourceKey, origin string, m Message) deleteReservation {
	if m.AnswersQuestion == "" || !s.UserOrigin(origin) {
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
	if row.Action.String != deleteAction {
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
	deleted, err := db.DeleteBotData(ctx, tx, db.DeleteBotOptions{BotID: id, Now: now, ExcludeQuestionID: row.ID})
	if err != nil {
		return err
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
	return s.toolSettingsCaller(ctx, r, change, false)
}

// ToolMainOwnerCaller applies the bot write checks and restricts the call to Main.
func (s *Service) ToolMainOwnerCaller(ctx context.Context, r engine.TaskContext) error {
	return s.toolSettingsCaller(ctx, r, true, true)
}

func (s *Service) toolSettingsCaller(ctx context.Context, r engine.TaskContext, change, mainOnly bool) error {
	conv, source, err := ToolSource(ctx, s.q, r)
	if err != nil {
		return err
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil {
		return err
	} else if dreaming {
		return fmt.Errorf("%w: dream sessions cannot use bot tools", errBotCaller)
	}
	if !change {
		return nil
	}
	if err := CheckToolWrite(ctx, s.q, conv, source); err != nil {
		return errors.Join(errBotCaller, err)
	}
	if mainOnly && (conv.ChannelKey != MainKey || !s.ownerInput(source)) {
		return fmt.Errorf("%w: changing a provider needs an Owner input in Main", errBotCaller)
	}
	if !s.ownerInput(source) {
		return fmt.Errorf("%w: changing a bot needs a user input in this conversation", errBotCaller)
	}
	return nil
}

// ProjectUpdateAccess records which Project a project_update call may modify.
// Its zero value rejects all targets.
type ProjectUpdateAccess struct {
	anyProject bool
	projectID  string
}

// Allow reports whether the caller may update targetProjectID.
func (a ProjectUpdateAccess) Allow(targetProjectID string) error {
	if targetProjectID != "" && (a.anyProject || a.projectID == targetProjectID) {
		return nil
	}
	return fmt.Errorf("%w: project Main can only update its own Project", errBotCaller)
}

// ToolProjectUpdateCaller checks the caller of project_update and returns its target scope.
func (s *Service) ToolProjectUpdateCaller(ctx context.Context, r engine.TaskContext) (ProjectUpdateAccess, error) {
	return s.ToolProjectUpdateCallerIn(ctx, s.q, r)
}

// ToolProjectUpdateCallerIn runs the project_update caller check against q without taking locks,
// so callers can re-verify inside a write transaction.
func (s *Service) ToolProjectUpdateCallerIn(ctx context.Context, q *sqlc.Queries, r engine.TaskContext) (ProjectUpdateAccess, error) {
	conv, source, err := ToolSource(ctx, q, r)
	if err != nil {
		return ProjectUpdateAccess{}, err
	}
	if dreaming, err := InDream(ctx, q, conv); err != nil {
		return ProjectUpdateAccess{}, err
	} else if dreaming {
		return ProjectUpdateAccess{}, fmt.Errorf("%w: dream sessions cannot use bot tools", errBotCaller)
	}
	if !conv.ProjectID.Valid {
		if err := CheckToolWrite(ctx, q, conv, source); err != nil {
			return ProjectUpdateAccess{}, errors.Join(errBotCaller, err)
		}
		if !s.ownerInput(source) {
			return ProjectUpdateAccess{}, fmt.Errorf("%w: changing a project needs a user input in this conversation", errBotCaller)
		}
		return ProjectUpdateAccess{anyProject: true}, nil
	}
	if !isProjectMain(conv) {
		return ProjectUpdateAccess{}, errors.Join(errBotCaller, errProjectExecution)
	}
	if err := CheckWorkWrite(ctx, q, conv, source); err != nil {
		return ProjectUpdateAccess{}, errors.Join(errBotCaller, err)
	}
	if !s.ownerInput(source) {
		return ProjectUpdateAccess{}, fmt.Errorf("%w: changing a project needs a user input in this conversation", errBotCaller)
	}
	return ProjectUpdateAccess{projectID: conv.ProjectID.String}, nil
}
