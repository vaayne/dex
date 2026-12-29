package session

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	tasksvc "github.com/vaayne/dex/internal/task"
)

const (
	maxTitleBytes   = 240
	maxMessageBytes = 128000
	listLimit       = 20
	// A tool returns each text cut at this many characters. session_read reads the rest.
	textLimit = 4000
	// The last answer in a session list is cut at this many characters.
	listAnswerLimit = 300
	snippetLimit    = 150
	maxSearchWords  = 6
)

// ConfigureSessions sets the resolver for model selections.
func (s *Service) ConfigureSessions(resolve func(context.Context, Settings) (Settings, error)) {
	s.resolveSettings = resolve
}

// turnID is the ID of the input that one tool call sends. A replay of the call computes the same
// ID, so the stored input is the replay guard.
func turnID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

func sessionRef(c sqlc.Session, bot string, pending int64) Ref {
	state := "idle"
	if pending > 0 {
		state = "running"
	}
	return Ref{ID: strconv.FormatInt(c.ID, 10), Title: c.Title, State: state, Bot: bot, BotID: c.BotID}
}

func (s *Service) ref(ctx context.Context, q *sqlc.Queries, c sqlc.Session) (Ref, error) {
	pending, err := q.PendingCount(ctx, c.ID)
	if err != nil {
		return Ref{}, err
	}
	bot, err := q.GetBot(ctx, c.BotID)
	return sessionRef(c, bot.Name, pending), err
}

// childOf returns the child of parent that the model named.
func (s *Service) childOf(ctx context.Context, q *sqlc.Queries, parent sqlc.Session, id string) (sqlc.Session, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return sqlc.Session{}, ErrNotFound
	}
	return childByID(ctx, q, parent.ID, n)
}

func childByID(ctx context.Context, q *sqlc.Queries, parentID, id int64) (sqlc.Session, error) {
	c, err := q.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (!c.ParentID.Valid || c.ParentID.Int64 != parentID)) {
		return c, ErrNotFound
	}
	return c, err
}

// ChildBotID resolves a saved child reference that does not name its owning bot.
func (s *Service) ChildBotID(ctx context.Context, parentID, id int64) (string, error) {
	c, err := childByID(ctx, s.q, parentID, id)
	return c.BotID, err
}

var errRepeatedTurn = errors.New("a call with this key stored its turn already")

// resolveBot finds the bot that the model named by ID or by name. A name is not unique, so an
// ambiguous name is an error that lists the IDs.
func resolveBot(ctx context.Context, q *sqlc.Queries, name string) (sqlc.Bot, error) {
	bot, err := q.GetBot(ctx, name)
	if err == nil || !errors.Is(err, sql.ErrNoRows) {
		return bot, err
	}
	bots, err := q.ListBots(ctx)
	if err != nil {
		return bot, err
	}
	var named []sqlc.Bot
	for _, b := range bots {
		if strings.EqualFold(b.Name, name) {
			named = append(named, b)
		}
	}
	switch len(named) {
	case 0:
		return bot, fmt.Errorf("%w: no bot has the ID or the name %q", errSessionInvalid, name)
	case 1:
		return named[0], nil
	}
	ids := make([]string, len(named))
	for i, b := range named {
		ids[i] = b.ID
	}
	return bot, fmt.Errorf("%w: %d bots have the name %q, use one of the IDs %s", errSessionInvalid, len(named), name, strings.Join(ids, ", "))
}

// allBots is the value of the bot argument of session_list and session_search for every bot.
const allBots = "all"

// botFilter returns the bots that a list or a search covers: the caller's bot when the argument is
// empty, every bot for "all", or the one that the argument names.
func botFilter(ctx context.Context, q *sqlc.Queries, current, name string) (botID string, all bool, err error) {
	switch name = strings.TrimSpace(name); name {
	case "":
		return current, false, nil
	case allBots:
		return "", true, nil
	}
	bot, err := resolveBot(ctx, q, name)
	return bot.ID, false, err
}

// repeatedTurn finds the conversation of a turn that a replayed tool call stored already.
func repeatedTurn(ctx context.Context, q *sqlc.Queries, caller engine.TaskContext, parent sqlc.Session) (sqlc.Session, bool, error) {
	prior, err := q.GetSubmission(ctx, turnID(caller.Key))
	if errors.Is(err, sql.ErrNoRows) {
		return sqlc.Session{}, false, nil
	}
	if err != nil {
		return sqlc.Session{}, false, err
	}
	if prior.Source != db.SourceParent || prior.ParentRequestID.String != caller.SourceRequestID {
		return sqlc.Session{}, false, ErrOperationID
	}
	if prior.SessionSenderID.Valid {
		if prior.SessionSenderID.Int64 != parent.ID {
			return sqlc.Session{}, false, ErrOperationID
		}
		target, err := q.GetSession(ctx, prior.SessionID)
		return target, err == nil, err
	}
	child, err := childByID(ctx, q, parent.ID, prior.SessionID)
	return child, err == nil, err
}

// storeChildTurn is the receipt boundary for session_new, session_send and
// session_fork. Re-read the parent under the writer after any Runner work.
func storeChildTurn(ctx context.Context, q *sqlc.Queries, r engine.TaskContext, child sqlc.Session, message, whenBusy string, now int64, taskRunnerNew bool) (*tasksvc.Ledger, error) {
	parent, source, err := liveToolSource(ctx, q, r)
	if err != nil {
		return nil, err
	}
	if !taskRunnerNew {
		if err := checkSessionDelegation(runner.WithSession(ctx, parent.ID), q, r.BotID, child); err != nil {
			return nil, err
		}
	}
	if runner.ReservedDockerRunnerID(child.RunnerID) {
		if err := checkSessionDelegation(runner.WithSession(ctx, child.ID), q, child.BotID, child); err != nil {
			return nil, err
		}
	}
	if !child.ParentID.Valid || child.ParentID.Int64 != parent.ID {
		return nil, ErrNotFound
	}
	if whenBusy == "steer" {
		if ok, err := acceptsIndependentInput(ctx, q, parent); err != nil || !ok {
			return nil, cmp.Or(err, ErrTaskConflict)
		}
	}
	turn := turnID(r.Key)
	if err := insertParentTurn(ctx, q, turn, child.ID, source.ID, message, whenBusy, now); err != nil {
		return nil, err
	}
	ledger := tasksvc.NewLedger(q)
	if err := bindTaskChild(ctx, q, ledger, parent, child, source.ID, turn, now); err != nil {
		return nil, err
	}
	if taskRunnerNew && parent.ChannelKey == MainKey {
		lease, err := q.TaskRunnerLeaseByRunner(ctx, child.RunnerID)
		if err != nil {
			return nil, err
		}
		task, err := q.GetTask(ctx, lease.TaskID)
		if err != nil {
			return nil, err
		}
		return ledger, ledger.LinkSession(ctx, tasksvc.System, task, child.ID, now)
	}
	return ledger, nil
}

func insertParentTurn(ctx context.Context, q *sqlc.Queries, turn string, childID int64, source, message, whenBusy string, now int64) error {
	created, err := q.CreateParentTurn(ctx, sqlc.CreateParentTurnParams{
		ID: turn, SessionID: childID, Content: message, WhenBusy: whenBusy,
		ParentRequestID: sql.NullString{String: source, Valid: true}, CreatedAt: now,
	})
	if err == nil && created == 0 {
		return errRepeatedTurn
	}
	return err
}

func (s *Service) childTurnCommitted(child sqlc.Session, ledger *tasksvc.Ledger) {
	s.tasks.Notify(ledger)
	s.signal(child.ParentID.Int64)
	s.WakeSession(child.ID)
}

func checkMessage(message string) error {
	if strings.TrimSpace(message) == "" || len(message) > maxMessageBytes {
		return fmt.Errorf("%w: the message has 1 to %d bytes", errSessionInvalid, maxMessageBytes)
	}
	return nil
}

func (s *Service) ToolSessionNew(ctx context.Context, r engine.TaskContext, a NewArgs) (Ref, error) {
	caller, source, err := ToolSource(ctx, s.q, r)
	if err != nil {
		return Ref{}, err
	}
	if eventInputOrigin(caller, source) == EventReportOrigin {
		return s.newEventResearch(ctx, r, caller, source, a)
	}

	parent := caller
	if err := s.checkSessionParent(ctx, parent, source, r); err != nil {
		return Ref{}, err
	}
	if strings.TrimSpace(a.Title) == "" || len(a.Title) > maxTitleBytes {
		return Ref{}, fmt.Errorf("%w: the title has 1 to %d bytes", errSessionInvalid, maxTitleBytes)
	}
	if err := checkMessage(a.Message); err != nil {
		return Ref{}, err
	}
	if c, ok, err := repeatedTurn(ctx, s.q, r, parent); err != nil || ok {
		if err != nil {
			return Ref{}, err
		}
		return s.ref(ctx, s.q, c)
	}
	target, err := s.q.GetBot(ctx, parent.BotID)
	if err != nil {
		return Ref{}, err
	}
	if name := strings.TrimSpace(a.Bot); name != "" {
		if target, err = resolveBot(ctx, s.q, name); err != nil {
			return Ref{}, err
		}
	}
	// A child in the same bot starts from the settings and the project of its parent. A child in
	// another bot starts from the model and workdir of that bot.
	inherited := parent
	if target.ID != parent.BotID {
		inherited = sqlc.Session{}
	}
	inheritedOptions := sessionOptions(target, inherited)
	settings := Settings{Provider: inheritedOptions.Model.Provider, ModelID: inheritedOptions.Model.ModelID, ThinkingLevel: cmp.Or(a.ThinkingLevel, inheritedOptions.ThinkingLevel)}
	if a.Provider != "" || a.ModelID != "" {
		if a.Provider == "" || a.ModelID == "" {
			return Ref{}, fmt.Errorf("%w: give provider and modelId together", errSessionInvalid)
		}
		if settings.Provider != a.Provider || settings.ModelID != a.ModelID {
			settings.ThinkingLevel = a.ThinkingLevel
		}
		settings.Provider, settings.ModelID = a.Provider, a.ModelID
	}
	if settings.ModelID == "" {
		return Ref{}, ErrNoModel
	}
	if (a.Provider != "" || a.ThinkingLevel != "") && s.resolveSettings != nil {
		var err error
		settings, err = s.resolveSettings(ctx, settings)
		if err != nil {
			return Ref{}, err
		}
	}
	// A child in the same bot runs in the environment of its parent unless it selects another one;
	// a child in another bot runs in the environment of that bot. The cwd of the parent stays in
	// the environment of the parent.
	environment := inherited.RunnerID
	if strings.TrimSpace(a.RunnerID) != "" {
		var err error
		if environment, err = checkRunner(ctx, s.q, a.RunnerID); err != nil {
			return Ref{}, err
		}
	}
	cwd := inherited.Cwd
	if source, err := s.q.GetBot(ctx, parent.BotID); err != nil {
		return Ref{}, err
	} else if effectiveRunner(target, environment) != effectiveRunner(source, parent.RunnerID) {
		cwd = ""
	}
	ctx = runner.WithSession(ctx, parent.ID)
	var scope sqlc.Task
	var config sqlc.TaskEphemeralConfig
	if a.TaskKey != "" || a.RunnerID == "" || environment == parent.RunnerID {
		scope, config, err = s.taskRunnerChildScope(ctx, s.q, r, parent, source, a.TaskKey, target.ID)
	}
	if err != nil {
		return Ref{}, err
	}
	useTaskRunner := config.TaskID != "" && (a.RunnerID == "" || environment == parent.RunnerID)
	if a.TaskKey != "" && !useTaskRunner {
		return Ref{}, fmt.Errorf("%w: choose a Task workspace or a Runner", errSessionInvalid)
	}
	if useTaskRunner {
		if a.Cwd != "" && a.Cwd != config.Workdir {
			return Ref{}, fmt.Errorf("%w: use the configured Task workspace directory %s", errSessionInvalid, config.Workdir)
		}
		row, err := s.tasks.EnsureTaskRunner(ctx, scope)
		if err != nil {
			return Ref{}, err
		}
		environment, cwd = row.RunnerID, config.Workdir
	} else {
		if err := runner.CheckRunnerAccess(ctx, s.q, parent.BotID, effectiveRunner(target, environment)); err != nil {
			return Ref{}, err
		}
		if a.Cwd != "" {
			switch {
			case s.engine != nil:
				if cwd, err = s.engine.ResolveProjectPath(ctx, target.ID, environment, a.Cwd); err != nil {
					return Ref{}, err
				}
			case s.accountAutomation != nil && s.accountAutomation.Project != nil:
				if cwd, err = s.accountAutomation.Project(ctx, parent.UserID, target.ID, environment, a.Cwd); err != nil {
					return Ref{}, err
				}
			default:
				cwd = strings.TrimSpace(a.Cwd)
			}
		}
	}
	return s.sendChildTurn(ctx, r, parent, a.Message, "followUp", useTaskRunner, func(q *sqlc.Queries, now int64) (sqlc.Session, error) {
		if useTaskRunner {
			current, err := s.checkTaskRunnerChild(ctx, q, r, a.TaskKey, target.ID)
			if err != nil {
				return sqlc.Session{}, err
			}
			lease, err := q.GetTaskRunnerLease(ctx, sqlc.GetTaskRunnerLeaseParams{TaskID: scope.ID, Generation: scope.Generation})
			if err != nil || current.ID != scope.ID || current.Generation != scope.Generation || lease.RunnerID != environment {
				return sqlc.Session{}, errors.Join(runner.ErrRunnerDenied, err)
			}
		}
		child, err := q.CreateRelatedSession(ctx, sqlc.CreateRelatedSessionParams{
			UserID: parent.UserID,
			BotID:  target.ID, ChannelKey: sessionPrefix + uuid.NewV7().String(), Title: a.Title,
			ModelProvider: settings.Provider, ModelID: settings.ModelID, ThinkingLevel: settings.ThinkingLevel, Cwd: cwd, RunnerID: environment,
			ParentID: sql.NullInt64{Int64: parent.ID, Valid: true}, CreatedAt: now,
		})
		if err != nil || !useTaskRunner {
			return child, err
		}
		err = q.GrantTaskRunnerSession(ctx, sqlc.GrantTaskRunnerSessionParams{TaskID: scope.ID,
			Generation: scope.Generation, SessionID: child.ID, BotID: child.BotID,
		})
		return child, err
	})
}

func (s *Service) ToolSessionSend(ctx context.Context, r engine.TaskContext, a SendArgs) (Ref, error) {
	parent, err := s.sessionParent(ctx, r)
	if err != nil {
		return Ref{}, err
	}
	if err := checkMessage(a.Message); err != nil {
		return Ref{}, err
	}
	whenBusy := "followUp"
	switch a.Mode {
	case "", "queue":
	case "steer":
		whenBusy = "steer"
	default:
		return Ref{}, fmt.Errorf("%w: mode is queue or steer", errSessionInvalid)
	}
	if _, err := s.childOf(ctx, s.q, parent, a.ID); errors.Is(err, ErrNotFound) {
		return s.sendIndependent(ctx, r, a)
	} else if err != nil {
		return Ref{}, err
	}
	return s.sendChildTurn(ctx, r, parent, a.Message, whenBusy, false, func(q *sqlc.Queries, _ int64) (sqlc.Session, error) {
		child, err := s.childOf(ctx, q, parent, a.ID)
		if err == nil && isolatedEventSession(child.ChannelKey) {
			err = eventScopeError()
		}
		return child, err
	})
}

func (s *Service) sendChildTurn(ctx context.Context, r engine.TaskContext, parent sqlc.Session, message, whenBusy string, taskRunnerNew bool, destination func(*sqlc.Queries, int64) (sqlc.Session, error)) (Ref, error) {
	var child sqlc.Session
	var committed *tasksvc.Ledger
	defer func() {
		if committed != nil {
			s.childTurnCommitted(child, committed)
		}
	}()
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	tx, q, err := s.writeTransaction(ctx)
	if err != nil {
		return Ref{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if prior, ok, err := repeatedTurn(ctx, q, r, parent); err != nil || ok {
		if err != nil {
			return Ref{}, err
		}
		return s.ref(ctx, q, prior)
	}
	now := s.now().UnixMilli()
	child, err = destination(q, now)
	if err != nil {
		return Ref{}, err
	}
	ledger, err := storeChildTurn(ctx, q, r, child, message, whenBusy, now, taskRunnerNew)
	if err != nil {
		return Ref{}, err
	}
	bot, err := q.GetBot(ctx, child.BotID)
	if err != nil {
		return Ref{}, err
	}
	if err := tx.Commit(); err != nil {
		return Ref{}, err
	}
	committed = ledger
	return sessionRef(child, bot.Name, 1), nil
}

func (s *Service) ToolSessionFork(ctx context.Context, r engine.TaskContext, a ForkArgs) (Ref, error) {
	parent, err := s.sessionParent(ctx, r)
	if err != nil {
		return Ref{}, err
	}
	if err := checkMessage(a.Message); err != nil {
		return Ref{}, err
	}
	if a.ID == "" || selfTarget(parent, a.ID) {
		return Ref{}, errActionSelf
	}
	replay := func(q *sqlc.Queries) (sqlc.Session, bool, error) {
		return repeatedTurn(ctx, q, r, parent)
	}
	if c, ok, err := replay(s.q); err != nil || ok {
		if err != nil {
			return Ref{}, err
		}
		return s.ref(ctx, s.q, c)
	}
	target, err := s.toolControlTarget(ctx, s.q, r, a.ID)
	if err != nil {
		return Ref{}, err
	}
	child := target.session
	targetRunner := child.RunnerID
	if strings.TrimSpace(a.RunnerID) != "" {
		var err error
		if targetRunner, err = checkRunner(ctx, s.q, a.RunnerID); err != nil {
			return Ref{}, err
		}
	}
	var ledger *tasksvc.Ledger
	fork, err := s.fork(ctx, child, a.Entry, false, targetRunner, func(ctx context.Context, q *sqlc.Queries, fork sqlc.Session) error {
		if err := s.recheckControl(r, a.ID, target)(ctx, q); err != nil {
			return err
		}
		if !fork.ParentID.Valid {
			if err := checkSessionDelegation(ctx, q, r.BotID, fork); err != nil {
				return err
			}
			caller, source, err := liveToolSource(ctx, q, r)
			if err != nil {
				return err
			}
			if err := s.queueIndependentTurn(ctx, q, caller, source, fork, r.Key, a.Message); err != nil {
				return err
			}
			if target.task.ID != "" {
				n, err := q.BindManagedForkInput(ctx, sqlc.BindManagedForkInputParams{
					ID: turnID(r.Key), TaskID: target.task.ID, Generation: target.task.Generation,
				})
				if err != nil || n != 1 {
					return cmp.Or(err, ErrTaskConflict)
				}
			}
			return nil
		}
		var err error
		ledger, err = storeChildTurn(ctx, q, r, fork, a.Message, "followUp", s.now().UnixMilli(), false)
		return err
	})
	if errors.Is(err, errRepeatedTurn) {
		c, ok, err := repeatedTurn(ctx, s.q, r, parent)
		if err != nil || !ok {
			return Ref{}, cmp.Or(err, ErrNotFound)
		}
		return s.ref(ctx, s.q, c)
	}
	if err != nil {
		return Ref{}, err
	}
	if fork.ParentID.Valid {
		s.childTurnCommitted(fork, ledger)
	} else {
		s.WakeSession(fork.ID)
	}
	return s.ref(ctx, s.q, fork)
}

// readable returns a session that a tool may read: any session of any bot except a dream.
func (s *Service) readable(ctx context.Context, id string) (sqlc.Session, error) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return sqlc.Session{}, ErrNotFound
	}
	c, err := s.q.GetSession(ctx, n)
	if errors.Is(err, sql.ErrNoRows) {
		return c, ErrNotFound
	}
	if err != nil {
		return c, err
	}
	if dreaming, err := InDream(ctx, s.q, c); err != nil || dreaming {
		return c, cmp.Or(err, ErrNotFound)
	}
	return c, nil
}

func (s *Service) ToolSessionList(ctx context.Context, r engine.TaskContext, a ListArgs) ([]Info, error) {
	caller, source, err := ToolSource(ctx, s.q, r)
	if err != nil {
		return nil, err
	}
	if eventInputOrigin(caller, source) != "" {
		return nil, eventScopeError()
	}
	switch a.Scope {
	case "", "children", "all":
	default:
		return nil, fmt.Errorf("%w: scope is children or all", errSessionInvalid)
	}
	botID, all, err := botFilter(ctx, s.q, caller.BotID, a.Bot)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListSessions(ctx, sqlc.ListSessionsParams{BotID: botID, AllBots: boolInt(all), AllSessions: boolInt(a.Scope == "all"), ParentID: sql.NullInt64{Int64: caller.ID, Valid: true}, MaxRows: listLimit})
	if err != nil {
		return nil, err
	}
	isolated, err := s.isolatedEventSessionIDs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(rows))
	for _, row := range rows {
		if isolated[row.ID] {
			continue
		}
		info := Info{
			Ref:      sessionRef(sqlc.Session{ID: row.ID, Title: row.Title, BotID: row.BotID}, row.BotName, row.Pending),
			Provider: row.ModelProvider, ModelID: row.ModelID,
		}
		if row.ParentID.Valid {
			info.Parent = strconv.FormatInt(row.ParentID.Int64, 10)
		}
		latest, err := s.q.LatestTurn(ctx, row.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if err == nil {
			turn := turnView(latest.ID, latest.Origin, latest.Status, latest.Reason.String, "", latest.Answer.String, latest.CreatedAt, latest.SettledAt, listAnswerLimit)
			info.LastTurn = &turn
		}
		out = append(out, info)
	}
	return out, nil
}

func (s *Service) ToolSessionRead(ctx context.Context, r engine.TaskContext, a ReadArgs) (Page, error) {
	caller, source, err := ToolSource(ctx, s.q, r)
	if err != nil {
		return Page{}, err
	}
	conv, err := s.readable(ctx, a.ID)
	if err != nil {
		return Page{}, err
	}
	if isolatedEventSession(caller.ChannelKey) {
		return Page{}, ErrNotFound
	}
	if isolatedEventSession(conv.ChannelKey) || eventInputOrigin(caller, source) == EventReportOrigin {
		if !researchResultScope(ctx, s.q, caller, source, conv) {
			return Page{}, ErrNotFound
		}
		if err := checkLiveToolInput(ctx, s.q, caller, source); err != nil {
			return Page{}, err
		}
	}
	return s.readSession(ctx, conv, a)
}

func (s *Service) readSession(ctx context.Context, conv sqlc.Session, a ReadArgs) (Page, error) {
	ref, err := s.ref(ctx, s.q, conv)
	if err != nil {
		return Page{}, err
	}
	page := Page{Ref: ref}
	if ref.State == "running" {
		page.Activity = &Activity{}
		if conv.ExecutionID.Valid {
			key := engine.Ref{BotID: conv.BotID, ID: conv.ExecutionID.Int64}
			var activities map[engine.Ref]engine.Activity
			switch {
			case s.engine != nil:
				activities = s.engine.Activity([]engine.Ref{key})
			case s.accountTasks != nil && s.accountTasks.Activity != nil:
				activities = s.accountTasks.Activity(ctx, conv.UserID, []engine.Ref{key})
			}
			if activity, ok := activities[key]; ok {
				page.Activity.Available = true
				page.Activity.LastObservedAt = activity.LastActivityAt
				page.Activity.RunningTools = activity.RunningTools
			}
		}
	}
	if a.Turn != "" {
		return s.readText(ctx, conv, page, a)
	}
	limit := cmp.Or(a.Limit, 10)
	if limit < 1 || limit > 50 {
		return Page{}, fmt.Errorf("%w: limit is 1 to 50", errSessionInvalid)
	}
	if a.Before != "" {
		before, err := s.q.GetTurn(ctx, a.Before)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && before.SessionID != conv.ID) {
			return Page{}, fmt.Errorf("%w: before is not a turn of this session", errSessionInvalid)
		}
		if err != nil {
			return Page{}, err
		}
	}
	rows, err := s.q.ListTurns(ctx, sqlc.ListTurnsParams{SessionID: conv.ID, Before: a.Before, MaxRows: int64(limit) + 1})
	if err != nil {
		return Page{}, err
	}
	if len(rows) > limit {
		rows = rows[:limit]
		page.Next = rows[limit-1].ID
	}
	for _, row := range rows {
		page.Turns = append(page.Turns, turnView(row.ID, row.Origin, row.Status, row.Reason.String, row.Content, row.Answer.String, row.CreatedAt, row.SettledAt, textLimit))
	}
	return page, nil
}

// readText returns one page of the text of a turn that a result or a read cut.
func (s *Service) readText(ctx context.Context, conv sqlc.Session, page Page, a ReadArgs) (Page, error) {
	turn, err := s.q.GetTurn(ctx, a.Turn)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && turn.SessionID != conv.ID) {
		return Page{}, fmt.Errorf("%w: turn is not a turn of this session", errSessionInvalid)
	}
	if err != nil {
		return Page{}, err
	}
	var text string
	switch a.Field {
	case "", "answer":
		text = turn.Answer.String
	case "input":
		text = turn.Content
	default:
		return Page{}, fmt.Errorf("%w: field is answer or input", errSessionInvalid)
	}
	runes := []rune(text)
	if a.Offset < 0 || a.Offset > len(runes) {
		return Page{}, fmt.Errorf("%w: offset is outside the text", errSessionInvalid)
	}
	end := min(a.Offset+textLimit, len(runes))
	page.Text, page.NextOffset, page.HasMore = string(runes[a.Offset:end]), end, end < len(runes)
	return page, nil
}

func cutRunes(text string, limit int) (string, bool) {
	if utf8.RuneCountInString(text) <= limit {
		return text, false
	}
	return string([]rune(text)[:limit]), true
}

// turnOutcome names how a turn ended from its receipt.
func turnOutcome(status, reason string) string {
	switch status {
	case "pending":
		return "running"
	case "done":
		return "done"
	}
	switch reason {
	case "stopped", "aborted":
		return "stopped"
	case "withdrawn", "interrupted":
		return reason
	}
	return "failed"
}

func turnView(id, origin, status, reason, input, answer string, createdAt int64, settledAt sql.NullInt64, limit int) Turn {
	turn := Turn{Turn: id, At: createdAt, Origin: origin, Outcome: turnOutcome(status, reason)}
	if settledAt.Valid {
		turn.EndedAt = &settledAt.Int64
	}
	if status != "done" {
		turn.Reason = reason
	}
	var cut bool
	if turn.Input, cut = cutRunes(input, limit); cut {
		turn.Cut = append(turn.Cut, "input")
	}
	if turn.Answer, cut = cutRunes(answer, limit); cut {
		turn.Cut = append(turn.Cut, "answer")
	}
	return turn
}

// asciiLower lowercases ASCII letters only, as SQLite lower() does, so a match in SQL is a match here.
func asciiLower(text string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, text)
}

func (s *Service) ToolSessionSearch(ctx context.Context, r engine.TaskContext, a SearchArgs) ([]Match, error) {
	caller, source, err := ToolSource(ctx, s.q, r)
	if err != nil {
		return nil, err
	}
	if eventInputOrigin(caller, source) != "" {
		return nil, eventScopeError()
	}
	words := strings.Fields(asciiLower(a.Query))
	if len(words) == 0 || len(words) > maxSearchWords {
		return nil, fmt.Errorf("%w: the query has 1 to %d words", errSessionInvalid, maxSearchWords)
	}
	if a.Limit < 0 || a.Limit > 50 {
		return nil, fmt.Errorf("%w: limit is 1 to 50", errSessionInvalid)
	}
	botID, all, err := botFilter(ctx, s.q, caller.BotID, a.Bot)
	if err != nil {
		return nil, err
	}
	params := sqlc.SearchTurnsParams{BotID: botID, AllBots: boolInt(all), ExcludedTurnID: r.SourceRequestID, MaxRows: int64(cmp.Or(a.Limit, 20))}
	for i, slot := range []*string{&params.W1, &params.W2, &params.W3, &params.W4, &params.W5, &params.W6} {
		if i < len(words) {
			*slot = words[i]
		}
	}
	switch a.Session {
	case "":
		params.SessionID = caller.ID
	case "all":
		// The bot filter still applies when there is no session filter.
	default:
		if params.SessionID, err = strconv.ParseInt(a.Session, 10, 64); err != nil || params.SessionID <= 0 {
			return nil, fmt.Errorf("%w: session must be a session ID or all", errSessionInvalid)
		}
	}
	if a.Since != "" {
		since, err := time.Parse(time.RFC3339, a.Since)
		if err != nil {
			if since, err = time.Parse(time.DateOnly, a.Since); err != nil {
				return nil, fmt.Errorf("%w: since is an RFC 3339 time or a date", errSessionInvalid)
			}
		}
		params.Since = since.UnixMilli()
	}
	rows, err := s.q.SearchTurns(ctx, params)
	if err != nil {
		return nil, err
	}
	isolated, err := s.isolatedEventSessionIDs(ctx)
	if err != nil {
		return nil, err
	}
	matches := make([]Match, 0, len(rows))
	for _, row := range rows {
		if isolated[row.SessionID] {
			continue
		}
		match := Match{Session: strconv.FormatInt(row.SessionID, 10), Title: row.Title, Bot: row.BotName, BotID: row.BotID, Turn: row.ID, At: row.CreatedAt}
		match.Field, match.Snippet = firstMatch(words, row.Content, row.Answer.String)
		matches = append(matches, match)
	}
	return matches, nil
}

// firstMatch finds the first word in the input, then in the answer, and cuts a snippet around it.
func firstMatch(words []string, input, answer string) (field, snippet string) {
	for _, candidate := range []struct{ field, text string }{{"input", input}, {"answer", answer}} {
		lower := asciiLower(candidate.text)
		for _, word := range words {
			at := strings.Index(lower, word)
			if at < 0 {
				continue
			}
			runes := []rune(candidate.text)
			start := max(0, utf8.RuneCountInString(candidate.text[:at])-snippetLimit/3)
			end := min(len(runes), start+snippetLimit)
			snippet = string(runes[start:end])
			if start > 0 {
				snippet = "…" + snippet
			}
			if end < len(runes) {
				snippet += "…"
			}
			return candidate.field, snippet
		}
	}
	return "", ""
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
