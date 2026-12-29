// Package automation runs prompts on a schedule. The web UI manages automations, and later a bot
// tool will.
//
// Each automation stores its next scheduled time (next_due_at). Check runs the automations whose
// time has come; the scheduler calls it every minute, so the schedule lives in the database, not
// in the scheduling library. When dex did not run at a scheduled time, Check runs only the newest
// missed time, and only when it is at most an hour old; it skips the others.
package automation

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/scheduler"
	"github.com/vaayne/dex/internal/session"
)

// A missed time older than this is skipped.
const grace = time.Hour

// The longest prompt, in characters, as for a message.
const maxPrompt = 32000

// ErrInvalid wraps the reason why an automation is not valid.
var ErrInvalid = errors.New("invalid automation")

// ErrNotFound means that the automation does not exist.
var ErrNotFound = errors.New("automation not found")

// Input is what the user sets.
type Input struct {
	Notification    *Notification `json:"notification,omitempty"`
	Cwd             string        `json:"cwd"`
	Name            string        `json:"name"`
	Prompt          string        `json:"prompt"`
	Schedule        Schedule      `json:"schedule"`
	TimeZone        string        `json:"timeZone"`
	Session         string        `json:"session"` // new, reuse, or session
	TargetSessionID int64         `json:"targetSessionId,omitzero"`
	Enabled         bool          `json:"enabled"`
	// RunnerID is Local or an SSH Runner ID. An empty ID follows the Bot's Runner.
	RunnerID string `json:"runnerId"`
}

// Automation is an automation with its next times and its last run.
type Automation struct {
	Input
	ID        string  `json:"id"`
	BotID     string  `json:"botId"`
	NextRuns  []int64 `json:"nextRuns"` // at most 3, Unix milliseconds
	LastRun   *Run    `json:"lastRun,omitempty"`
	CreatedAt int64   `json:"createdAt"`
	UpdatedAt int64   `json:"updatedAt"`
}

// Run is one run of an automation.
type Run struct {
	AdmittedAt       *int64 `json:"admittedAt,omitzero"`
	SettledAt        *int64 `json:"settledAt,omitzero"`
	Outcome          string `json:"outcome"`
	Summary          string `json:"summary"`
	ChangeKey        string `json:"changeKey,omitempty"`
	Duplicate        bool   `json:"duplicate"`
	ID               string `json:"id"`
	DueAt            int64  `json:"dueAt,omitzero"` // 0 for a run that the user started
	CreatedAt        int64  `json:"createdAt"`
	Status           string `json:"status"` // running, done, failed, or skipped
	Reason           string `json:"reason,omitempty"`
	NotificationNote string `json:"notificationNote,omitempty"`
	SessionID        int64  `json:"sessionId,omitzero"` // 0 when the run has no message
	// RunnerID and Cwd are where the run started: the effective Runner, never empty
	// for a run with a message.
	RunnerID string `json:"runnerId,omitempty"`
	Cwd      string `json:"cwd,omitempty"`
}

// Service manages automations for all bots.
type Service struct {
	// Changes is set before use. A Service bound to a tool transaction leaves it nil.
	Changes *change.Broker

	q          *sqlc.Queries
	db         *sql.DB
	account    *session.AccountAutomationExecution
	user       string
	enqueue    func(context.Context, session.AutomationInput) (session.AutomationInputResult, error)
	now        func() time.Time
	wakeOutbox func(context.Context, string)
	// probe opens the SSH Runner before the run starts; nil skips the check.
	probe  func(ctx context.Context, botID, runnerID string) error
	status func(ctx context.Context, botID, runnerID string) string
	// resolveProject checks a project path on a Runner of the bot, which can be remote.
	resolveProject func(ctx context.Context, botID, runnerID, path string) (string, error)
}

// ConfigureProjects sets the check of a project path on the Runner that runs the Automation.
func (s *Service) ConfigureProjects(resolve func(ctx context.Context, botID, runnerID, path string) (string, error)) {
	s.resolveProject = resolve
}

// ConfigureProbe sets the check that an SSH Runner is reachable before a run. A run on an
// unreachable host is skipped, so it never starts a session that cannot use its machine.
func (s *Service) ConfigureProbe(probe func(ctx context.Context, botID, runnerID string) error) {
	s.probe = probe
}

// ConfigureRunnerStatus lets a bound Automation detect an offline target without opening it.
func (s *Service) ConfigureRunnerStatus(status func(context.Context, string, string) string) {
	s.status = status
}

// New returns a Service. Call Check every minute.
func New(q *sqlc.Queries, sessions *session.Service, now func() time.Time) *Service {
	s := &Service{q: q, now: now}
	if sessions != nil {
		s.enqueue = sessions.EnqueueAutomation
		s.wakeOutbox = sessions.WakeAutomationOutbox
	}
	return s
}

// ConfigureAccounts binds scheduling and HTTP writes to account authorization.
func (s *Service) ConfigureAccounts(db *sql.DB, execution *session.AccountAutomationExecution) {
	s.db, s.account = db, execution
}

// ForUser uses the same service with a request's authenticated principal.
func (s *Service) ForUser(user string) *Service {
	req := *s
	req.user = user
	return &req
}

func (s *Service) owner() string { return cmp.Or(s.user, "owner") }

func (s *Service) changed() {
	user := ""
	if s.account != nil {
		user = s.owner()
	}
	s.Changes.PublishFor(user, change.TopicAutomations, change.TopicBots, change.TopicBoard)
}

func (s *Service) write(ctx context.Context, apply func(*Service) error) error {
	if s.account == nil {
		return apply(s)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	req := *s
	req.q, req.Changes = s.q.WithTx(tx), nil
	if err := req.q.LockOperations(ctx); err != nil {
		return err
	}
	if err := apply(&req); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.changed()
	return nil
}

func (s *Service) checkInput(ctx context.Context, botID string, in Input) error {
	if s.account != nil && (in.Cwd != "" || in.RunnerID != "" ||
		in.Notification != nil && (in.Notification.Mode != "none" || in.Notification.TargetID != "")) {
		return s.account.Host(ctx, s.q, s.owner(), botID)
	}
	return nil
}

func (s *Service) pin(ctx context.Context, row *sqlc.Automation) error {
	if s.account == nil {
		return nil
	}
	conv, err := session.AccountAutomationTarget(ctx, s.q, *row, s.account.Denied)
	if err != nil {
		return err
	}
	row.AccountGrant, _, err = s.account.Pin(ctx, s.q, *row, conv)
	if errors.Is(err, session.ErrAutomationNoModel) || errors.Is(err, session.ErrAutomationRunnerRemoved) {
		return nil
	}
	return err
}

func invalid(reason string) error { return fmt.Errorf("%w: %s", ErrInvalid, reason) }

// clean validates in and returns it with a clean schedule, and its time zone.
func clean(in Input) (Input, *time.Location, error) {
	switch in.Session {
	case "session":
		if in.TargetSessionID <= 0 {
			return in, nil, invalid("choose a target session")
		}
		in.Cwd, in.RunnerID = "", ""
	case "new", "reuse":
		if in.TargetSessionID != 0 {
			return in, nil, invalid("only session mode accepts a target session")
		}
		// Create and Update check the path on the Runner, see project.
		in.Cwd = strings.TrimSpace(in.Cwd)
	default:
		return in, nil, invalid("the session must be new, reuse, or session")
	}
	if n := in.Notification; n != nil {
		if (n.Mode != "none" && n.Mode != "default" && n.Mode != "target") || (n.Mode == "target") != (n.TargetID != "") {
			return in, nil, invalid("invalid notification route")
		}
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Name == "" || utf8.RuneCountInString(in.Name) > 100 {
		return in, nil, invalid("the name must have 1 to 100 characters")
	}
	if in.Prompt == "" || utf8.RuneCountInString(in.Prompt) > maxPrompt {
		return in, nil, invalid("the prompt must have 1 to 32000 characters")
	}
	loc, err := location(in.TimeZone)
	if err != nil {
		return in, nil, err
	}
	in.Schedule, err = in.Schedule.clean()
	if err != nil {
		return in, nil, invalid(err.Error())
	}
	return in, loc, nil
}

func location(name string) (*time.Location, error) {
	// LoadLocation takes "" and "Local" as the computer's zone, which can change.
	if name == "" || name == "Local" {
		return nil, invalid("choose a time zone")
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, invalid("unknown time zone " + name)
	}
	return loc, nil
}

// Preview returns at most 3 times of a schedule after now.
func (s *Service) Preview(sched Schedule, timeZone string) ([]int64, error) {
	loc, err := location(timeZone)
	if err != nil {
		return nil, err
	}
	sched, err = sched.clean()
	if err != nil {
		return nil, invalid(err.Error())
	}
	now := s.now()
	return millis(sched.upcoming(now, now, loc, 3)), nil
}

func millis(times []time.Time) []int64 {
	out := make([]int64, len(times))
	for i, t := range times {
		out[i] = t.UnixMilli()
	}
	return out
}

func (s *Service) checkTarget(ctx context.Context, botID string, in Input) error {
	if in.Session != "session" {
		return nil
	}
	if s.account != nil {
		conv, err := s.q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
			UserID: s.owner(), BotID: botID, SessionID: in.TargetSessionID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return invalid("target session not found")
		}
		if err != nil {
			return err
		}
		ok, err := session.AutomationTargetEligible(ctx, s.q, conv, botID)
		if err != nil {
			return err
		}
		if !ok {
			return invalid("this session cannot run an automation")
		}
		return nil
	}
	_, err := session.AutomationTarget(ctx, s.q, botID, targetID(in))
	if errors.Is(err, session.ErrAutomationTarget) {
		return invalid(err.Error())
	}
	return err
}

func targetID(in Input) sql.NullInt64 {
	return sql.NullInt64{Int64: in.TargetSessionID, Valid: in.TargetSessionID != 0}
}

// Create stores a new automation.
func (s *Service) Create(ctx context.Context, botID string, in Input) (Automation, error) {
	var out Automation
	err := s.write(ctx, func(sc *Service) error {
		var err error
		out, err = sc.create(ctx, botID, in)
		return err
	})
	return out, err
}

func (s *Service) create(ctx context.Context, botID string, in Input) (Automation, error) {
	if err := s.checkInput(ctx, botID, in); err != nil {
		return Automation{}, err
	}
	in, loc, err := clean(in)
	if err != nil {
		return Automation{}, err
	}
	if err := s.checkTarget(ctx, botID, in); err != nil {
		return Automation{}, err
	}
	if in.RunnerID, err = s.checkRunner(ctx, in.RunnerID, ""); err != nil {
		return Automation{}, err
	}
	if in.Cwd, err = s.project(ctx, botID, in, sqlc.Automation{}); err != nil {
		return Automation{}, err
	}
	now := s.now()
	row := sqlc.Automation{
		UserID: s.owner(),
		ID:     uuid.NewV7().String(), BotID: botID, CreatedAt: now.UnixMilli(), UpdatedAt: now.UnixMilli(), NotificationRoute: "none",
	}
	if err := s.applyNotification(ctx, &row, in.Notification); err != nil {
		return Automation{}, err
	}
	if err := fill(&row, in, loc, now); err != nil {
		return Automation{}, err
	}
	if err := s.pin(ctx, &row); err != nil {
		return Automation{}, err
	}
	err = s.q.CreateAutomation(ctx, sqlc.CreateAutomationParams(row))
	if err != nil {
		return Automation{}, err
	}
	s.changed()
	return s.view(ctx, row)
}

// Update restarts the clock only when the schedule, zone or enabled flag changes.
func (s *Service) Update(ctx context.Context, botID string, id string, in Input) (Automation, error) {
	var out Automation
	err := s.write(ctx, func(sc *Service) error {
		var err error
		out, err = sc.update(ctx, botID, id, in)
		return err
	})
	return out, err
}

func (s *Service) update(ctx context.Context, botID string, id string, in Input) (Automation, error) {
	if err := s.checkInput(ctx, botID, in); err != nil {
		return Automation{}, err
	}
	in, loc, err := clean(in)
	if err != nil {
		return Automation{}, err
	}
	row, err := s.get(ctx, botID, id)
	if err != nil {
		return Automation{}, err
	}
	if err := s.checkTarget(ctx, botID, in); err != nil {
		return Automation{}, err
	}
	if in.RunnerID, err = s.checkRunner(ctx, in.RunnerID, row.RunnerID); err != nil {
		return Automation{}, err
	}
	if in.Cwd, err = s.project(ctx, botID, in, row); err != nil {
		return Automation{}, err
	}
	if err := s.applyNotification(ctx, &row, in.Notification); err != nil {
		return Automation{}, err
	}
	now := s.now()
	row.UpdatedAt = now.UnixMilli()
	if err := fill(&row, in, loc, now); err != nil {
		return Automation{}, err
	}
	if err := s.pin(ctx, &row); err != nil {
		return Automation{}, err
	}
	n, err := s.q.UpdateAutomation(ctx, sqlc.UpdateAutomationParams{
		Cwd: row.Cwd, Name: row.Name, Prompt: row.Prompt, Schedule: row.Schedule, TimeZone: row.TimeZone,
		Session: row.Session, Enabled: row.Enabled, NextDueAt: row.NextDueAt, NotificationRoute: row.NotificationRoute, NotificationTarget: row.NotificationTarget,
		RunnerID: row.RunnerID, TargetSessionID: row.TargetSessionID, UpdatedAt: row.UpdatedAt, ID: row.ID, BotID: botID, UserID: s.owner(), AccountGrant: row.AccountGrant,
	})
	if err != nil {
		return Automation{}, err
	}
	if n == 0 {
		return Automation{}, ErrNotFound
	}
	s.changed()
	return s.view(ctx, row)
}

// checkRunner resolves and validates an Automation's Runner selection. It allows
// an empty ID, LocalID, or a saved SSH Runner (by ID or unique name). An Automation
// can use E2B or Outbound only if it follows the Bot's Runner. The current ID
// stays valid for editing or pausing the Automation after its Runner is removed.
func (s *Service) checkRunner(ctx context.Context, id, current string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || id == current {
		return id, nil
	}
	res, err := runner.ResolveRunner(ctx, s.q, id)
	if err != nil {
		if errors.Is(err, runner.ErrNotFound) || errors.Is(err, runner.ErrAmbiguous) {
			return "", invalid(err.Error())
		}
		return "", err
	}
	if res.Kind == runner.KindLocal {
		return runner.LocalID, nil
	}
	if res.ID == current {
		return res.ID, nil
	}
	if res.Kind != runner.KindSSH {
		return "", invalid(fmt.Sprintf("%s is a %s Runner; select Local or an SSH Runner", res.Name, res.Kind))
	}
	return res.ID, nil
}

// project returns the cwd of in, checked on the Runner that runs the Automation. An empty
// Runner ID selects the Bot's Runner. A saved cwd on the same Runner stays valid without a
// check, so an offline Runner does not block an edit or a pause.
func (s *Service) project(ctx context.Context, botID string, in Input, saved sqlc.Automation) (string, error) {
	if in.Cwd == "" || (in.Cwd == saved.Cwd && in.RunnerID == saved.RunnerID) {
		return in.Cwd, nil
	}
	resolve := s.resolveProject
	if resolve == nil && s.account != nil {
		resolve = func(ctx context.Context, bot, runner, path string) (string, error) {
			return s.account.Project(ctx, s.owner(), bot, runner, path)
		}
	}
	cwd, err := resolve(ctx, botID, in.RunnerID, in.Cwd)
	if errors.Is(err, runner.ErrInvalidPath) {
		return "", fmt.Errorf("%w: %w", ErrInvalid, err)
	}
	return cwd, err
}

func (s *Service) applyNotification(ctx context.Context, row *sqlc.Automation, n *Notification) error {
	if n == nil {
		return nil
	}
	if n.Mode == "target" {
		if _, err := s.q.GetConfiguredChannelAddress(ctx, sqlc.GetConfiguredChannelAddressParams{ID: n.TargetID, BotID: row.BotID}); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return invalid("notification target not found")
			}
			return err
		}
	}
	row.NotificationRoute = n.Mode
	row.NotificationTarget = sql.NullString{String: n.TargetID, Valid: n.TargetID != ""}
	return nil
}

// fill sets the fields of row from in, and the next time after now. An interval counts from now.
func fill(row *sqlc.Automation, in Input, loc *time.Location, now time.Time) error {
	sched, err := json.Marshal(in.Schedule)
	if err != nil {
		return err
	}
	sameSchedule := row.Schedule == string(sched) && row.TimeZone == in.TimeZone && (row.Enabled == 1) == in.Enabled
	if !sameSchedule && in.Enabled && in.Schedule.Kind == "once" && !time.UnixMilli(in.Schedule.At).After(now) {
		return invalid("the time is in the past")
	}
	row.Cwd, row.RunnerID, row.TargetSessionID = in.Cwd, in.RunnerID, targetID(in)
	row.Name, row.Prompt, row.Schedule, row.TimeZone, row.Session = in.Name, in.Prompt, string(sched), in.TimeZone, in.Session
	if sameSchedule {
		return nil
	}
	row.Enabled, row.NextDueAt = 0, sql.NullInt64{}
	if in.Enabled {
		row.Enabled = 1
		if next, ok := in.Schedule.next(now, now, loc); ok {
			row.NextDueAt = sql.NullInt64{Int64: next.UnixMilli(), Valid: true}
		}
	}
	return nil
}

// Delete removes an automation and its runs. Its sessions stay.
func (s *Service) Delete(ctx context.Context, botID string, id string) error {
	return s.write(ctx, func(sc *Service) error { return sc.delete(ctx, botID, id) })
}

func (s *Service) delete(ctx context.Context, botID string, id string) error {
	row, err := s.get(ctx, botID, id)
	if err != nil {
		return err
	}
	if s.account != nil {
		if err := s.pin(ctx, &row); err != nil {
			return err
		}
	}
	if err := s.q.ArchiveAutomationOwnedSessions(ctx, id); err != nil {
		return err
	}
	if err := s.q.DeleteAutomationRuns(ctx, id); err != nil {
		return err
	}
	// The run deletion is already committed even if the next write fails.
	defer s.changed()
	return s.q.DeleteAutomation(ctx, sqlc.DeleteAutomationParams{ID: id, BotID: botID, UserID: s.owner()})
}

// Get returns an automation, or ErrNotFound.
func (s *Service) Get(ctx context.Context, botID string, id string) (Automation, error) {
	row, err := s.get(ctx, botID, id)
	if err != nil {
		return Automation{}, err
	}
	return s.view(ctx, row)
}

func (s *Service) get(ctx context.Context, botID string, id string) (sqlc.Automation, error) {
	row, err := s.q.GetAutomation(ctx, sqlc.GetAutomationParams{ID: id, BotID: botID, UserID: s.owner()})
	if errors.Is(err, sql.ErrNoRows) {
		return row, ErrNotFound
	}
	return row, err
}

// ListTargetCandidates returns the bot's sessions that can be an Automation target.
func (s *Service) ListTargetCandidates(ctx context.Context, botID string) ([]sqlc.Session, error) {
	rows, err := s.q.ListAutomationTargetCandidates(ctx, sqlc.ListAutomationTargetCandidatesParams{BotID: botID, UserID: s.owner()})
	if err != nil {
		return nil, err
	}
	hostAllowed := false
	if s.account != nil {
		err := s.account.Host(ctx, s.q, s.owner(), botID)
		if err != nil && !errors.Is(err, s.account.Denied) {
			return nil, err
		}
		hostAllowed = err == nil
	}
	targets := rows[:0]
	for _, row := range rows {
		if s.account != nil && (!hostAllowed && (row.Cwd != "" || row.RunnerID != "") ||
			row.ChannelKey != session.MainKey && !strings.HasPrefix(row.ChannelKey, "chat:")) {
			continue
		}
		ok, err := session.AutomationTargetEligible(ctx, s.q, row, botID)
		if err != nil {
			return nil, err
		}
		if ok {
			targets = append(targets, row)
		}
	}
	return targets, nil
}

// List returns all automations, oldest first.
func (s *Service) List(ctx context.Context, botID string) ([]Automation, error) {
	rows, err := s.q.ListAutomations(ctx, sqlc.ListAutomationsParams{BotID: botID, UserID: s.owner()})
	if err != nil {
		return nil, err
	}
	out := make([]Automation, len(rows))
	for i, row := range rows {
		if out[i], err = s.view(ctx, row); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListAll returns automations across all active bots, or for botID when non-empty, oldest first.
func (s *Service) ListAll(ctx context.Context, botID string) ([]Automation, error) {
	if botID != "" {
		return s.List(ctx, botID)
	}
	rows, err := s.q.ListAllAutomations(ctx, s.owner())
	if err != nil {
		return nil, err
	}
	out := make([]Automation, len(rows))
	for i, row := range rows {
		if out[i], err = s.view(ctx, row); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, row sqlc.Automation) (Automation, error) {
	a := Automation{
		Notification: &Notification{Mode: row.NotificationRoute, TargetID: row.NotificationTarget.String},
		Cwd:          row.Cwd, Name: row.Name, Prompt: row.Prompt, TimeZone: row.TimeZone, Session: row.Session, Enabled: row.Enabled == 1, RunnerID: row.RunnerID, TargetSessionID: row.TargetSessionID.Int64,
		ID: row.ID, BotID: row.BotID, NextRuns: []int64{}, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
	if err := json.Unmarshal([]byte(row.Schedule), &a.Schedule); err != nil {
		return a, fmt.Errorf("automation %s: %w", row.ID, err)
	}
	if row.NextDueAt.Valid {
		loc, err := time.LoadLocation(row.TimeZone)
		if err != nil {
			return a, err
		}
		first := time.UnixMilli(row.NextDueAt.Int64)
		// The times after the next one; a time that passed while dex did not run shows as is.
		a.NextRuns = append([]int64{first.UnixMilli()}, millis(a.Schedule.upcoming(first, first, loc, 2))...)
	}
	runs, err := s.Runs(ctx, row.BotID, row.ID, 1)
	if err != nil {
		return a, err
	}
	if len(runs) > 0 {
		a.LastRun = &runs[0]
	}
	return a, nil
}

// Runs returns the newest runs of an automation, at most limit.
func (s *Service) Runs(ctx context.Context, botID string, id string, limit int64) ([]Run, error) {
	if _, err := s.get(ctx, botID, id); err != nil {
		return nil, err
	}
	rows, err := s.q.ListAutomationRuns(ctx, sqlc.ListAutomationRunsParams{AutomationID: id, RowLimit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]Run, len(rows))
	for i, r := range rows {
		out[i] = Run{Outcome: r.Outcome, Summary: r.Summary, ChangeKey: r.ChangeKey, Duplicate: r.Duplicate == 1, ID: r.ID, DueAt: r.DueAt.Int64, CreatedAt: r.CreatedAt, Status: r.Status, Reason: r.Reason.String, NotificationNote: r.NotificationNote, SessionID: r.SessionID.Int64, RunnerID: r.RunnerID, Cwd: r.Cwd}
		if r.AdmittedAt.Valid {
			out[i].AdmittedAt = new(r.AdmittedAt.Int64)
		}
		if r.SettledAt.Valid {
			out[i].SettledAt = new(r.SettledAt.Int64)
		}
		if r.Status != "started" {
			continue
		}
		switch r.MessageStatus.String {
		case "pending":
			out[i].Status = "running"
			if s.account != nil {
				out[i].Outcome, out[i].Summary, out[i].ChangeKey, out[i].Duplicate = "", "", "", false
			}
		case "done":
			out[i].Status = "done"
		case "unanswered":
			out[i].Status, out[i].Reason = "failed", r.MessageReason.String
		default:
			// A crash between the run and its message.
			out[i].Status, out[i].Reason = "failed", "dex stopped before it stored the message"
		}
	}
	return out, nil
}

// RunNow runs an automation outside its schedule.
func (s *Service) RunNow(ctx context.Context, botID string, id string) (Run, error) {
	row, err := s.get(ctx, botID, id)
	if err != nil {
		return Run{}, err
	}
	input, err := s.preflight(ctx, row, false)
	if err != nil {
		return Run{}, err
	}
	return s.admit(ctx, input, sql.NullInt64{})
}

// Check runs each automation whose next time has come, and moves its next time past now.
func (s *Service) Check(ctx context.Context) error {
	now := s.now()
	due, err := s.q.ListDueAutomations(ctx, sql.NullInt64{Int64: now.UnixMilli(), Valid: true})
	if err != nil {
		return err
	}
	return scheduler.DispatchDue(ctx, due, func(ctx context.Context, row sqlc.Automation) error {
		if err := s.check(ctx, row, now); err != nil {
			return fmt.Errorf("automation %s: %w", row.ID, err)
		}
		return nil
	})
}

func (s *Service) check(ctx context.Context, row sqlc.Automation, now time.Time) error {
	var sched Schedule
	if err := json.Unmarshal([]byte(row.Schedule), &sched); err != nil {
		return err
	}
	sched, err := sched.clean()
	if err != nil {
		return err
	}
	loc, err := location(row.TimeZone)
	if err != nil {
		return err
	}
	// A saved due time is an aligned interval anchor, even after a metadata edit.
	anchor := time.UnixMilli(row.NextDueAt.Int64)
	latest := sched.latest(anchor, now, anchor, loc)
	input := session.AutomationInput{Expected: row, Skip: session.RoutineSkipMissed}
	if now.Sub(latest) <= grace {
		input, err = s.preflight(ctx, row, true)
		if err != nil {
			return err
		}
	}
	// The run comes before the next time: a crash between them repeats the check, which finds the
	// run and does not store it again.
	_, err = s.admit(ctx, input, sql.NullInt64{Int64: latest.UnixMilli(), Valid: true})
	// A schedule or Bot removed during the claim no longer runs.
	if errors.Is(err, session.ErrAutomationChanged) || errors.Is(err, db.ErrBotMissing) {
		return nil
	}
	if err != nil && (s.account == nil || !errors.Is(err, s.account.Denied)) {
		return err
	}
	next, ok := sched.next(now, anchor, loc)
	// A concurrent schedule edit owns its new cursor.
	updated, err := s.q.SetAutomationNextDue(ctx, sqlc.SetAutomationNextDueParams{
		NextDueAt: sql.NullInt64{Int64: next.UnixMilli(), Valid: ok}, ID: row.ID,
		ExpectedDueAt: row.NextDueAt, ExpectedUpdatedAt: row.UpdatedAt,
		ExpectedSchedule: row.Schedule, ExpectedTimeZone: row.TimeZone,
	})
	if err != nil {
		return err
	}
	if updated > 0 {
		s.ForUser(row.UserID).changed()
	}
	return nil
}

// admit writes the exact preflight snapshot, including skipped runs and their alerts.
func (s *Service) admit(ctx context.Context, input session.AutomationInput, due sql.NullInt64) (Run, error) {
	run := Run{ID: uuid.NewV7().String(), DueAt: due.Int64, CreatedAt: s.now().UnixMilli(), Status: "started"}
	input.Run = sqlc.CreateAutomationRunParams{ID: run.ID, DueAt: due, CreatedAt: run.CreatedAt, Status: run.Status}
	result, err := s.enqueue(ctx, input)
	if !due.Valid && errors.Is(err, session.ErrAutomationChanged) {
		// A scheduled run checks again next minute; a manual run tells the caller.
		err = fmt.Errorf("%w: the automation changed during its check; run it again", engine.ErrBusy)
	}
	switch {
	case result.Created && result.SessionID == 0:
		run.Status, run.Reason = "skipped", result.Skip
	case result.Created:
		run.Status, run.SessionID = "running", result.SessionID
	}
	return run, err
}

// Preflight performs network I/O outside the input transaction. Never open a
// Sandbox or Outbound Machine here: that would start the run's work.
func (s *Service) preflight(ctx context.Context, row sqlc.Automation, scheduled bool) (session.AutomationInput, error) {
	target := session.AutomationInput{Expected: row}
	var project session.ScheduledProject
	if s.account == nil {
		var err error
		_, project, target.Skip, err = session.ResolveAutomation(ctx, s.q, row)
		if err != nil || target.Skip != "" {
			return target, err
		}
	} else {
		conv, err := session.AccountAutomationTarget(ctx, s.q, row, s.account.Denied)
		if err == nil {
			var grant string
			grant, project, err = s.account.Pin(ctx, s.q, row, conv)
			target.PreflightGrant = grant
		}
		switch {
		case errors.Is(err, s.account.Denied), errors.Is(err, sql.ErrNoRows), errors.Is(err, session.ErrNotFound),
			errors.Is(err, session.ErrAutomationNoModel), errors.Is(err, session.ErrAutomationRunnerRemoved):
			// The writer settles inaccessible or unavailable targets against current state.
			return session.AutomationInput{Expected: row}, nil
		case err != nil:
			return target, err
		case scheduled && target.PreflightGrant != row.AccountGrant:
			return session.AutomationInput{Expected: row}, nil
		}
	}
	target.Target = project
	if project.Kind == runner.KindSSH && s.probe != nil {
		if err := s.probe(ctx, row.BotID, project.RunnerID); err != nil {
			// Never store host details or credentials from a probe error.
			if ctx.Err() != nil {
				return session.AutomationInput{}, ctx.Err()
			}
			target.Skip = session.RoutineUnavailableRunner(project.Name)
			return target, nil
		}
	}
	if row.Session == "session" && s.status != nil && s.status(ctx, row.BotID, project.RunnerID) != "available" {
		target.Skip = session.RoutineUnavailableRunner(project.RunnerID)
	}
	return target, nil
}

// BoardSettings reads the model bindings without schedules or run history.
func (s *Service) BoardSettings(ctx context.Context, user string) ([]sqlc.ListBoardAutomationsRow, error) {
	return s.q.ListBoardAutomations(ctx, user)
}
