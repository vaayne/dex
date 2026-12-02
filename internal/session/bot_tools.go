package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/change"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
)

// outcomeSeparator joins the answer and the decision that control writes for an action question.
const outcomeSeparator = "\n\n"

// errBotCaller means that the conversation or the input of a bot tool call may not use the tool.
var errBotCaller = errors.New("bot tool not allowed here")

const maxArchiveReason = 500

// The actions that a question can carry: archive a bot, or allow one tool call.
const (
	archiveAction = "archive"
	toolAction    = "tool"
)

// questionAction is the action that control runs when the owner approves a question. approval is
// the JSON of the tool call that a tool action allows.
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

// allowed refuses an action question that must not be asked. For an archive, the source must be a
// person's input, and the bot must be archivable now. A tool approval can come from any live run
// of the Session, because only the Owner's answer approves. The answer is checked again when it arrives.
func (a *questionAction) allowed(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, userInput bool) error {
	if a.kind == toolAction {
		return nil
	}
	if !userInput {
		return fmt.Errorf("%w: this action needs a user input in this conversation", ErrQuestionInvalid)
	}
	if a.botID == r.BotID {
		return fmt.Errorf("%w: a bot cannot archive itself", ErrQuestionInvalid)
	}
	return db.CheckArchive(ctx, q, a.botID)
}

// ToolAskArchive asks the owner to archive a bot. It saves the question with the action and does
// not archive. The caller resolves the bot. The model cannot archive a bot: control runs the action
// when the owner approves the question.
func (s *Service) ToolAskArchive(ctx context.Context, r engine.TaskContext, botID, botName, reason string) (QuestionInfo, error) {
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" || utf8.RuneCountInString(reason) > maxArchiveReason {
		return QuestionInfo{}, fmt.Errorf("%w: a reason of 1 to %d characters", ErrQuestionInvalid, maxArchiveReason)
	}
	name := strings.Join(strings.Fields(botName), " ")
	approve := "Archive " + name
	text := fmt.Sprintf("Archive bot %q? It leaves the sidebar, its channels stop, and its automations pause. You can restore it. Reason: %s", name, reason)
	return s.askQuestion(ctx, r, AskUserArgs{Question: text, Options: []string{approve, "Cancel"}}, &questionAction{kind: archiveAction, botID: botID, approve: approve})
}

// answerDecision is the content of an answer and what control decided for it.
type answerDecision struct {
	Content string
	// Outcome is set for an action question, approved or not.
	Outcome sql.NullString
	// archive is the bot to archive when the answer is stored.
	archive string
}

// decide settles an action question inside the receipt transaction, before the model sees the
// answer. Only a person's answer that equals the stored approve text, after NormalizeText, approves. The rules for the bot
// run again now, because the bot can be busy after the owner was asked.
func (d *answerDecision) decide(ctx context.Context, q *sqlc.Queries, row sqlc.Question, answer string, owner bool, reviewed string) error {
	approved := owner && NormalizeText(answer) == NormalizeText(row.ApproveText.String)
	switch row.Action.String {
	case archiveAction:
	case toolAction:
		a, err := approvalOf(row)
		if err != nil {
			return err
		}
		// The Owner approves only the full call that the Session card showed with the answer.
		if approved && (a.ToolCallDigest == "" || reviewed != a.ToolCallDigest) {
			return ErrApprovalNeedsReview
		}
		d.setOutcome(toolOutcome(a.Tool, approved))
		return nil
	default:
		return fmt.Errorf("unknown question action %q", row.Action.String)
	}
	bot, err := q.GetBot(ctx, row.ActionBotID.String)
	if err != nil {
		return err
	}
	var outcome string
	if !approved {
		outcome = fmt.Sprintf("dex: Not approved. Bot %q is not archived.", bot.Name)
	} else if err := db.CheckArchive(ctx, q, bot.ID); err == nil {
		d.archive = bot.ID
		outcome = fmt.Sprintf("dex: Approved. Bot %q is archived.", bot.Name)
	} else if errors.Is(err, db.ErrBotBusy) || errors.Is(err, db.ErrDefaultBot) || errors.Is(err, db.ErrBotArchived) || errors.Is(err, db.ErrBotMissing) {
		outcome = fmt.Sprintf("dex: Approved, but bot %q is not archived: %s.", bot.Name, err)
	} else {
		return err
	}
	d.setOutcome(outcome)
	return nil
}

func (d *answerDecision) setOutcome(outcome string) {
	d.Outcome = sql.NullString{String: outcome, Valid: true}
	d.Content += outcomeSeparator + outcome
}

// apply archives the bot in the transaction that stores the answer.
func (d *answerDecision) apply(ctx context.Context, q *sqlc.Queries, now time.Time) error {
	if d.archive == "" {
		return nil
	}
	return db.ArchiveBot(ctx, q, d.archive, now)
}

// botArchived tells the runtime that a bot is archived. Call it after the commit.
func (s *Service) botArchived(botID string) {
	if botID != "" {
		s.Changes.Publish(change.TopicBots, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
	}
	if botID != "" && s.OnBotArchived != nil {
		s.OnBotArchived(botID)
	}
}

// ToolBotCaller checks the source of a bot tool call. A child session has a Session key, so the stored
// parent decides, not the key: a conversation with a parent never uses a bot tool. Reading needs
// Main, a Session, or an automation session. Changing a bot also needs a person's input in the conversation: a task result, an
// automation run, or a dream cannot change a bot, as with routine tools.
func (s *Service) ToolBotCaller(ctx context.Context, r engine.TaskContext, change bool) error {
	conv, err := s.toolCaller(ctx, r)
	if err != nil {
		return err
	}
	if conv.ParentID.Valid {
		return fmt.Errorf("%w: a child session cannot use bot tools", errBotCaller)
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
