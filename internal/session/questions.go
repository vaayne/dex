package session

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

var (
	// ErrQuestionClosed means the question is not open any more. The answer is not stored.
	ErrQuestionClosed = errors.New("the question is closed")
	// ErrQuestionInvalid means the question or its options do not fit the limits.
	ErrQuestionInvalid = errors.New("invalid question")
	// errQuestionOpen means the conversation has a question that is not settled yet.
	errQuestionOpen = errors.New("a question is already open")
)

const (
	maxQuestion = 1000
	maxOption   = 200
)

// Question is the question that waits for the user in a session.
type Question struct {
	CreatedAt int64
	ID        string
	Text      string
	Options   []string
	// Status is "open", or "answered" while the answer waits in the queue.
	Status string
	// Answer is the text of an answered question.
	Answer string
	// Action is what control does when the owner approves ("delete"), or empty for a plain question.
	Action string
	// Outcome is the decision of control on an answered action question.
	Outcome string
}

const answerPrefix = "Answer to: "

func questionOf(row sqlc.Question) (Question, error) {
	q := Question{CreatedAt: row.CreatedAt, ID: row.ID, Text: row.Text, Status: row.Status, Action: row.Action.String, Outcome: row.Outcome.String}
	return q, json.Unmarshal([]byte(row.OptionsJson), &q.Options)
}

// currentQuestion returns the open or answered question of a session, or nil.
func (s *Service) currentQuestion(ctx context.Context, sessionID int64) (*Question, error) {
	row, err := s.q.GetCurrentQuestion(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.questionView(ctx, row)
}

func (s *Service) questionView(ctx context.Context, row sqlc.Question) (*Question, error) {
	var answer sql.NullString
	if row.Status == "answered" {
		sub, err := s.q.GetSubmission(ctx, row.AnswerSubmissionID.String)
		if err != nil {
			return nil, err
		}
		answer = sql.NullString{String: sub.Content, Valid: true}
	}
	return questionWithAnswer(row, answer)
}

func questionWithAnswer(row sqlc.Question, answer sql.NullString) (*Question, error) {
	q, err := questionOf(row)
	if err != nil {
		return nil, err
	}
	if row.Status == "answered" {
		if !answer.Valid {
			return nil, sql.ErrNoRows
		}
		q.Answer = strings.TrimSuffix(strings.TrimPrefix(answer.String, answerPrefix+row.Text+"\n"), outcomeSeparator+row.Outcome.String)
	}
	return &q, nil
}

// ToolAskUser saves a question for the user. A replay of the same tool call returns the same
// question. The source input must still run and the session must have no other question that waits.
func (s *Service) ToolAskUser(ctx context.Context, r engine.TaskContext, a AskUserArgs) (QuestionInfo, error) {
	return s.askQuestion(ctx, r, a, nil)
}

// NormalizeText is the one rule for text from a person: surrounding whitespace is not part of
// the message. The HTTP handler stores the normalized text, and the approval check compares the
// normalized text, so a channel that does not trim gives the same result as the web.
func NormalizeText(s string) string { return strings.TrimSpace(s) }

// askQuestion saves a question. An action question also needs a user input as its source, and the
// action must be allowed now; control runs the action only when the owner approves it.
func (s *Service) askQuestion(ctx context.Context, r engine.TaskContext, a AskUserArgs, action *questionAction) (QuestionInfo, error) {
	text, options, encoded, err := questionText(a)
	if err != nil {
		return QuestionInfo{}, err
	}
	// Stop and Clear take the same writer before they read.
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return QuestionInfo{}, err
	}
	defer func() { _ = tx.Rollback() }()
	info, sessionID, err := s.askIn(ctx, q, r, text, options, encoded, action, a.PlanEntryID)
	if err != nil || sessionID == 0 {
		return info, err
	}
	if err := tx.Commit(); err != nil {
		return QuestionInfo{}, err
	}
	s.Changes.Publish(change.TopicSessions, change.TopicBoard)
	s.signal(sessionID)
	return info, nil
}

// questionText checks the limits and returns the one-line question, the options, and their JSON.
func questionText(a AskUserArgs) (string, []string, string, error) {
	// One line, so the answer wrapper "Answer to: <question>" has an unambiguous first line.
	text := strings.Join(strings.Fields(a.Question), " ")
	if text == "" || utf8.RuneCountInString(text) > maxQuestion || len(a.Options) < 2 || len(a.Options) > 4 {
		return "", nil, "", fmt.Errorf("%w: a question of 1 to %d characters and 2 to 4 options", ErrQuestionInvalid, maxQuestion)
	}
	options := make([]string, len(a.Options))
	for i, option := range a.Options {
		options[i] = NormalizeText(option)
		if options[i] == "" || utf8.RuneCountInString(options[i]) > maxOption {
			return "", nil, "", fmt.Errorf("%w: each option has 1 to %d characters", ErrQuestionInvalid, maxOption)
		}
	}
	encoded, err := json.Marshal(options)
	return text, options, string(encoded), err
}

// askIn saves a question in the write transaction of q. It returns the session of a new question,
// or 0 for a replay of the same tool call, which writes nothing.
func (s *Service) askIn(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, text string, options []string, encoded string, action *questionAction, planID int64) (QuestionInfo, int64, error) {
	if prior, err := q.GetQuestionByOperation(ctx, r.Key); err == nil {
		stored, err := questionOf(prior)
		if err != nil {
			return QuestionInfo{}, 0, err
		}
		return QuestionInfo{ID: stored.ID, Text: stored.Text, Options: stored.Options}, 0, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return QuestionInfo{}, 0, err
	}
	lookup := liveWorkSource
	if action != nil {
		lookup = liveToolSource
	}
	conv, source, err := lookup(ctx, q, r)
	if err != nil {
		return QuestionInfo{}, 0, err
	}
	if dreaming, err := InDream(ctx, q, conv); err != nil {
		return QuestionInfo{}, 0, err
	} else if dreaming || source.Source == db.SourceAutomation {
		return QuestionInfo{}, 0, fmt.Errorf("%w: automated and dream runs cannot ask the user", ErrQuestionInvalid)
	}

	if action != nil {
		if err := action.allowed(ctx, q, r, s.ownerInput(source)); err != nil {
			return QuestionInfo{}, 0, err
		}
	}
	switch current, err := q.GetCurrentQuestion(ctx, conv.ID); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return QuestionInfo{}, 0, err
	case current.Status == "answered" && current.AnswerSubmissionID.String == source.ID:
		// The turn that runs the answer may ask the next question.
		if err := q.ConsumeQuestion(ctx, sqlc.ConsumeQuestionParams{SubmissionID: sql.NullString{String: source.ID, Valid: true}, Now: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}}); err != nil {
			return QuestionInfo{}, 0, err
		}
	default:
		return QuestionInfo{}, 0, errQuestionOpen
	}
	id := uuid.NewV7().String()
	if planID != 0 {
		t, err := q.ActiveTaskInput(ctx, sqlc.ActiveTaskInputParams{ID: source.ID, SessionID: conv.ID})
		if err != nil || action != nil || t.ResponsibleSessionID.Int64 != conv.ID {
			return QuestionInfo{}, 0, ErrQuestionInvalid
		}
		if err := tasksvc.NewLedger(q).BindPlanQuestion(ctx, t, planID, id, s.now().UnixMilli()); err != nil {
			if errors.Is(err, tasksvc.ErrRevision) {
				return QuestionInfo{}, 0, ErrQuestionInvalid
			}
			return QuestionInfo{}, 0, err
		}
		text = fmt.Sprintf("[Plan #%d] %s", planID, text)
	}
	params := sqlc.CreateQuestionParams{ID: id, BotID: conv.BotID, SessionID: conv.ID, SourceSubmissionID: source.ID, ToolOperationKey: r.Key, Text: text, OptionsJson: encoded, CreatedAt: s.now().UnixMilli()}
	action.store(&params)
	if err := q.CreateQuestion(ctx, params); err != nil {
		return QuestionInfo{}, 0, err
	}
	inputIDs := r.RunInputIDs
	if len(inputIDs) == 0 {
		inputIDs = []string{source.ID}
	}
	for _, inputID := range inputIDs {
		if err := q.SetSubmissionExitAction(ctx, sqlc.SetSubmissionExitActionParams{ID: inputID, ExitAction: "ask_user"}); err != nil {
			return QuestionInfo{}, 0, err
		}
	}
	return QuestionInfo{ID: id, Text: text, Options: options}, conv.ID, nil
}

// answerContent loads the open question for an answer inside the receipt transaction and returns
// the content that the model reads. For an action question it also decides the action; see
// decideAnswer.
func (s *Service) answerContent(ctx context.Context, tx *sql.Tx, q *sqlc.Queries, botID string, sessionID int64, questionID, answer, origin string, reservation deleteReservation) (answerDecision, error) {
	row, err := q.GetQuestion(ctx, questionID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (row.BotID != botID || row.SessionID != sessionID)) {
		return answerDecision{}, ErrQuestionClosed
	}
	if err != nil {
		return answerDecision{}, err
	}
	if row.Status != "open" {
		return answerDecision{}, ErrQuestionClosed
	}
	d := answerDecision{Content: answerPrefix + row.Text + "\n" + answer, SourceSubmissionID: row.SourceSubmissionID}
	if row.Action.Valid {
		return d, d.decide(ctx, tx, q, row, answer, s.UserOrigin(origin), reservation, s.now())
	}
	return d, nil
}

// QuestionAnswerableFromChannel verifies that an inbound channel actor can answer questionID.
// Main sessions keep single-owner channel authorization; non-Main sessions must belong to the
// bot's session tree and trace their question source back to the same channel bot and peer.
func (s *Service) QuestionAnswerableFromChannel(ctx context.Context, q *sqlc.Queries, channelID, peer string, identity ChannelContext, questionID string) (sqlc.Question, sqlc.Session, error) {
	row, conv, err := s.channelQuestion(ctx, q, channelID, peer, identity, questionID)
	if err == nil && row.Status != "open" {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	return row, conv, err
}

// Validate the original route even for a quote of a consumed question.
func (s *Service) channelQuestion(ctx context.Context, q *sqlc.Queries, channelID, peer string, identity ChannelContext, questionID string) (sqlc.Question, sqlc.Session, error) {
	if q == nil {
		q = s.q
	}
	binding, err := identity.Binding(ctx, q, channelID, peer)
	if err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	if err := s.checkChannelInput(ctx, q, channelID, peer, identity); err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	row, err := q.GetQuestion(ctx, questionID)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	if err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	conv, err := q.GetSession(ctx, row.SessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	if err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	switch {
	case binding.IsProject != 0:
		if conv.ID != binding.TargetSessionID {
			return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
		}
	case conv.ProjectID.Valid:
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	case conv.ChannelKey == MainKey:
		if conv.ID != binding.TargetSessionID || row.BotID != binding.TargetBot {
			return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
		}
	default:
		inTree, err := InBotTree(ctx, q, binding.TargetBot, row.SessionID)
		if err != nil {
			return sqlc.Question{}, sqlc.Session{}, err
		}
		if !inTree {
			return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
		}
	}
	sourceSub, err := q.GetSubmission(ctx, row.SourceSubmissionID)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	if err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	if sourceSub.SessionID != conv.ID || (conv.ProjectID.Valid && sourceSub.Source != db.SourceUser) {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	if conv.ChannelKey == MainKey && sourceSub.Source == db.SourceUser && sourceSub.Origin == "web" && sourceSub.CreatedAt > binding.ChangedAt {
		return row, conv, nil
	}
	route, err := s.resolveChannelRoute(ctx, q, sourceSub)
	if err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	if route.revoked || route.channelID != channelID || route.peer != peer {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	// A delegated question inherits the original user input through its parent requests.
	var original ChannelContext
	if err := json.Unmarshal([]byte(route.channelContext), &original); err != nil {
		return sqlc.Question{}, sqlc.Session{}, err
	}
	if original.AccountID != identity.AccountID || original.SenderID != identity.SenderID || original.ChannelID != channelID || original.BindingVersion != identity.BindingVersion || original.TargetID != identity.TargetID {
		return sqlc.Question{}, sqlc.Session{}, ErrQuestionClosed
	}
	return row, conv, nil
}

// reopenQuestion opens the question again when its answer was withdrawn before it ran.
func reopenQuestion(ctx context.Context, q *sqlc.Queries, submissionID string) error {
	_, err := q.ReopenQuestion(ctx, sql.NullString{String: submissionID, Valid: true})
	return err
}

func questionLabel(ctx context.Context, q *sqlc.Queries, conv sqlc.Session) (string, error) {
	if conv.ChannelKey == MainKey {
		return "", nil
	}
	title := strings.TrimSpace(conv.Title)
	if delivery, err := q.SessionDeliveryTask(ctx, conv.ID); err == nil {
		key := tasksvc.FormatKey(delivery.Number)
		if title == "" || title == strings.TrimSpace(delivery.Title) {
			return "[" + key + "]", nil
		}
		return fmt.Sprintf("[%s · %s]", key, title), nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if title != "" {
		return "[" + title + "]", nil
	}
	return fmt.Sprintf("[Session #%d]", conv.ID), nil
}

// renderQuestion tells the user to reply when the channel can receive a quoted answer.
func renderQuestion(q sqlc.Question, options []string, botID, label string, main, quotable bool) string {
	var b strings.Builder
	if label != "" {
		b.WriteString(label)
		b.WriteString(" ")
	}
	b.WriteString(q.Text)
	b.WriteString("\n")
	for i, option := range options {
		fmt.Fprintf(&b, "\n%c. %s", rune('A'+i), option)
	}
	path := fmt.Sprintf("/b/%s/s/%d", botID, q.SessionID)
	if main {
		path = "/b/" + botID
	}
	if quotable {
		b.WriteString("\n\nReply to this message to answer, or answer in the dex web app: " + path)
	} else {
		b.WriteString("\n\nThis question is open. Answer it in the dex web app: " + path)
	}
	return b.String()
}

// withQuestion adds the question that this input asked to its answer. The channel reply outbox
// sends the answer, so a channel user sees the question without a second delivery path.
func (s *Service) withQuestion(ctx context.Context, id string, event engine.Outcome) (engine.Outcome, error) {
	row, err := s.q.GetQuestionBySource(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && row.Status == "dismissed") || event.Status != "done" {
		return event, nil
	}
	if err != nil {
		return event, err
	}
	q, err := questionOf(row)
	if err != nil {
		return event, err
	}
	conv, err := s.q.GetSession(ctx, row.SessionID)
	if err != nil {
		return event, err
	}
	sub, err := s.q.GetSubmission(ctx, id)
	if err != nil {
		return event, err
	}
	route, err := s.resolveChannelRoute(ctx, s.q, sub)
	if err != nil {
		return event, err
	}
	label, err := questionLabel(ctx, s.q, conv)
	if err != nil {
		return event, err
	}
	rendered := renderQuestion(row, q.Options, row.BotID, label, conv.ChannelKey == MainKey, s.channelRoute(route.peer).Quote)
	if event.Answer != "" {
		rendered = event.Answer + "\n\n" + rendered
	}
	event.Answer = rendered
	return event, nil
}
