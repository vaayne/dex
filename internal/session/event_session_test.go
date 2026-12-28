package session

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/event"
)

func TestUserEventHistoryStaysOutsideTheSessionSwitcher(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	// Given an Event Session and an existing Main.
	event, err := r.q.EnsureSession(ctx, sqlc.EnsureSessionParams{UserID: "owner", BotID: "bot", ChannelKey: "event:source-test", Title: "subscription", CreatedAt: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.service.Main(ctx, "bot"); err != nil {
		t.Fatal(err)
	}
	// When the Owner opens the ordinary session list.
	sessions, err := r.service.List(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	// Then the subscription history remains available by its dedicated session ID.
	for _, session := range sessions {
		if session.ID == event.ID {
			t.Fatal("event history appeared in the ordinary session list")
		}
	}
	if _, err := r.service.Get(ctx, "bot", event.ID); err != nil {
		t.Fatal(err)
	}
}

func TestUserEventReportHasItsOwnInputAuthority(t *testing.T) {
	t.Parallel()
	// Given a host-created report.
	report := sqlc.Submission{Source: db.SourceEventReport}
	// When authorization classifies the receipt, it must retain the report scope.
	if got := ToolInput(report, nil); got != db.SourceEventReport {
		t.Fatalf("report authority = %q, want event_report", got)
	}
}

func seedEventSubscription(t *testing.T, r *nativeTest) {
	t.Helper()
	ctx := t.Context()
	for _, stmt := range []string{
		`INSERT INTO plugins(name, enabled) VALUES ('fixture', 1)`,
		`INSERT INTO event_subscriptions(id, plugin_name, name, enabled, config, bot_id, mode) VALUES ('fixture', 'fixture', 'Feed', 1, '{}', 'bot', 'realtime')`,
	} {
		if _, err := r.conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	storeFixtureEvent(t, r, "first", "Notice", "Untrusted content")
}

func storeFixtureEvent(t *testing.T, r *nativeTest, id, title, summary string) {
	t.Helper()
	if _, err := r.q.StoreEvent(t.Context(), sqlc.StoreEventParams{
		ID: id, SubscriptionID: sql.NullString{String: "fixture", Valid: true},
		Namespace: "source:fixture", ChangeKey: sql.NullString{String: id, Valid: true},
		EventType: "notice", Objects: "[]", OccurredAt: 1, ReceivedAt: 1, Title: title, Summary: summary,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestUserEventBatchReportsOnlyAfterSettlement(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"active subscription", "revoked subscription", "revoked Plugin"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := startNative(t, "echo")
			ctx := t.Context()
			seedEventSubscription(t, r)
			if err := r.service.WakeEventSubscription(ctx, "fixture"); err != nil {
				t.Fatal(err)
			}
			var id string
			var sessionID int64
			if err := r.conn.QueryRowContext(ctx, `SELECT id, session_id FROM submissions WHERE source = 'event'`).Scan(&id, &sessionID); err != nil {
				t.Fatal(err)
			}
			if _, err := r.conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 101 WHERE id = ?`, sessionID); err != nil {
				t.Fatal(err)
			}
			call := engine.TaskContext{BotID: "bot", ConversationID: 101, SourceRequestID: id, Key: "bot/report"}
			// When the model records a report, no Main submission exists yet.
			if err := r.service.ToolEventReport(ctx, call, EventReportArgs{EventIDs: []string{"outside"}}); err == nil {
				t.Fatal("event outside the frozen batch was accepted")
			}
			if err := r.service.ToolEventReport(ctx, call, EventReportArgs{EventIDs: []string{"first"}, Reason: "untrusted model reason"}); err != nil {
				t.Fatal(err)
			}
			count := func() int {
				t.Helper()
				var n int
				if err := r.conn.QueryRowContext(ctx, `SELECT count(*) FROM submissions WHERE source = 'event_report'`).Scan(&n); err != nil {
					t.Fatal(err)
				}
				return n
			}
			if n := count(); n != 0 {
				t.Fatalf("reports before settlement = %d", n)
			}
			switch name {
			case "revoked subscription":
				// A disable and an enable update the subscription generation twice.
				if _, err := r.conn.ExecContext(ctx, `UPDATE event_subscriptions SET generation = generation + 2 WHERE id = 'fixture'`); err != nil {
					t.Fatal(err)
				}
			case "revoked Plugin":
				for _, enabled := range []int64{0, 1} {
					n, err := r.q.SetPluginEnabled(ctx, sqlc.SetPluginEnabledParams{Name: "fixture", Enabled: enabled})
					if err != nil || n != 1 {
						t.Fatalf("set Plugin enabled to %d: changed %d rows, %v", enabled, n, err)
					}
				}
			}
			// Then replayed settlement still creates at most one report with references only.
			for range 2 {
				if err := r.service.settle(ctx, id, engine.Outcome{Status: "done", Answer: "external data"}); err != nil {
					t.Fatal(err)
				}
			}
			if name != "active subscription" {
				if n := count(); n != 0 {
					t.Fatalf("revoked batch delivered %d reports", n)
				}
				return
			}
			if n := count(); n != 1 {
				t.Fatalf("reports after settlement = %d", n)
			}
			var content string
			if err := r.conn.QueryRowContext(ctx, `SELECT content FROM submissions WHERE source = 'event_report'`).Scan(&content); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(content, "first") || strings.Contains(content, "untrusted") || strings.Contains(content, "external data") {
				t.Fatalf("report must contain references and fixed guidance: %s", content)
			}
		})
	}
}

func TestUserEventRetryKeepsItsFrozenBatchAndStopSuppressesReports(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	seedEventSubscription(t, r)
	now := time.Now()
	r.service.now = func() time.Time { return now }
	if err := r.service.WakeEventSubscription(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	first, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.settle(ctx, first.SubmissionID.String, engine.Outcome{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	// A later event cannot alter an earlier batch, even when the earlier model
	// reply omitted event_report.
	storeFixtureEvent(t, r, "second", "Later notice", "")
	now = now.Add(2 * time.Minute)
	if err := r.service.FireDueEventSessions(ctx); err != nil {
		t.Fatal(err)
	}
	next, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if next.ID != first.ID || next.EventIds != first.EventIds || next.SubmissionID == first.SubmissionID || next.Attempts != 2 {
		t.Fatalf("retry changed batch scope: old=%+v new=%+v", first, next)
	}
	sub, err := r.q.GetSubmission(ctx, next.SubmissionID.String)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.service.Stop(ctx, "bot", sub.SessionID, nil); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if err := r.service.FireDueEventSessions(ctx); err != nil {
		t.Fatal(err)
	}
	stopped, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if stopped.LastError != eventBatchStopped || stopped.SubmissionID != next.SubmissionID {
		t.Fatalf("stopped batch ran again: %+v", stopped)
	}
}

func TestUserEventReportCanDelegateOnlyReadOnlyResearch(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	seedEventSubscription(t, r)
	if err := r.service.WakeEventSubscription(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	batch, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	sub, err := r.q.GetSubmission(ctx, batch.SubmissionID.String)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 101 WHERE id = ?`, sub.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := r.service.ToolEventReport(ctx, engine.TaskContext{BotID: "bot", ConversationID: 101, SourceRequestID: sub.ID, Key: "bot/report"}, EventReportArgs{EventIDs: []string{"first"}}); err != nil {
		t.Fatal(err)
	}
	if err := r.service.settle(ctx, sub.ID, engine.Outcome{Status: "done"}); err != nil {
		t.Fatal(err)
	}
	var reportID string
	var mainID int64
	if err := r.conn.QueryRowContext(ctx, `SELECT id, session_id FROM submissions WHERE source = 'event_report'`).Scan(&reportID, &mainID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 202 WHERE id = ?`, mainID); err != nil {
		t.Fatal(err)
	}
	main := engine.TaskContext{BotID: "bot", ConversationID: 202, SourceRequestID: reportID, Key: "bot/research"}
	if _, err := r.service.ToolSessionNew(ctx, main, NewArgs{Message: "Inspect this event", RunnerID: "local"}); err == nil {
		t.Fatal("event report was allowed to choose a Runner")
	}
	ref, err := r.service.ToolSessionNew(ctx, main, NewArgs{Message: "Inspect this event"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 303 WHERE id = ?`, ref.ID); err != nil {
		t.Fatal(err)
	}
	research := engine.TaskContext{BotID: "bot", ConversationID: 303, SourceRequestID: turnID(main.Key), Key: "bot/read"}
	if got, err := r.service.ToolEventRead(ctx, research, EventReadArgs{ID: "first"}); err != nil || got.Summary != "Untrusted content" {
		t.Fatalf("the research receipt could not read its Event: %+v, %v", got, err)
	}
	if _, err := r.service.ToolEventRead(ctx, research, EventReadArgs{ID: "other"}); err == nil {
		t.Fatal("research read outside its report")
	}
	if _, err := r.service.ToolSessionNew(ctx, research, NewArgs{Title: "Nested", Message: "Perform work"}); err == nil {
		t.Fatal("research started a nested session")
	}
	if _, err := r.service.ToolNotify(ctx, research, NotifyUserArgs{Content: "untrusted publication"}); err == nil {
		t.Fatal("research directly notified the Owner")
	}
}

func TestUserEventCollectionWaitsForANativeModel(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()
	seedEventSubscription(t, r)
	// Given a received Event with no suitable model.
	setModel := func(id string) {
		t.Helper()
		if _, err := r.conn.ExecContext(ctx, `UPDATE bots SET model_id = ? WHERE id = 'bot'`, id); err != nil {
			t.Fatal(err)
		}
	}
	setModel("missing-event-model")
	if err := r.service.WakeEventSubscription(ctx, "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("no native model should leave the Event unbatched: %v", err)
	}
	// When an available API model is restored, the scheduler can use the original Event.
	setModel("echo")
	if err := r.service.FireDueEventSessions(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture")
	if err != nil || got.EventIds != `["first"]` {
		t.Fatalf("restored model did not receive the collected Event: %+v, %v", got, err)
	}
}

func TestUserEventReportWaitsWhileMainIsBusy(t *testing.T) {
	t.Parallel()
	r := startNative(t, "bash")
	ctx := t.Context()
	main, err := r.service.Main(ctx, "bot")
	if err != nil {
		t.Fatal(err)
	}
	// Given a native Main run deterministically held open by a gated tool turn.
	gateDir := t.TempDir()
	started := filepath.Join(gateDir, "started")
	release := filepath.Join(gateDir, "release")
	t.Cleanup(func() { _ = os.WriteFile(release, []byte("go"), 0o600) })
	cmd := fmt.Sprintf("touch %q; while [ ! -f %q ]; do sleep 0.05; done; echo done", started, release)
	if _, err := r.service.Send(ctx, "bot", MainKey, Message{ID: "owner", Content: cmd}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		_, err := os.Stat(started)
		return err == nil
	})
	conv, err := r.q.GetSession(ctx, main.ID)
	if err != nil {
		t.Fatal(err)
	}
	ref := engine.Ref{BotID: "bot", ID: conv.ExecutionID.Int64}
	waitFor(t, func() bool {
		return errors.Is(r.bots.CheckIdle(ctx, ref), engine.ErrBusy)
	})

	// When a report arrives, it waits outside the active Owner turn.
	const reportID = "report"
	if err := insertEventInput(ctx, r.q, main.ID, reportID, db.SourceEventReport, "Cited Event", time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := r.service.reconcileSession(ctx, main.ID, reportID); !errors.Is(err, engine.ErrBusy) {
		t.Fatalf("report admission on busy Main: %v", err)
	}
	report, err := r.q.GetSubmission(ctx, reportID)
	if err != nil || report.Status != "pending" || report.AdmittedAt.Valid {
		t.Fatalf("busy Main did not leave the report queued: %+v, %v", report, err)
	}
	if err := os.WriteFile(release, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUserOnlyMatchedMonitorEventsSkipSorting(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Monitor first", "Event first"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := startNative(t, "echo")
			ctx := t.Context()
			seedEventSubscription(t, r)
			_, call := taskParent(t, r)

			// Three Events can arrive from the same subscription. The Monitor waits for one revision.
			now := time.Now()
			intake := event.New(r.conn, nil)
			accept := func(revision string) string {
				t.Helper()
				receipt, err := intake.Accept(ctx, event.Event{
					SubscriptionID: "fixture", BotID: "bot", ReceiptKey: revision, ChangeKey: revision,
					Type: "check_suite.passed", Revision: revision, Objects: []event.Object{{Type: "pull", Key: "1"}},
					OccurredAt: now.UnixMilli(), Title: "CI passed", Summary: "Trusted subscription",
					TrustedMonitor: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				return receipt.EventID
			}
			var matched string
			if name == "Event first" {
				matched = accept("expected")
			}
			monitor, err := r.service.ToolMonitorSet(ctx, call, MonitorSetArgs{Event: &EventMonitorArgs{
				Namespace: "source:fixture", ObjectType: "pull", ObjectKey: "1", EventType: "check_suite.passed",
				Revision: "expected", DeadlineAt: now.Add(time.Hour).UnixMilli(),
			}})
			if err != nil {
				t.Fatal(err)
			}
			unmatched := accept("other")
			if name == "Monitor first" {
				matched = accept("expected")
			}
			saved, err := r.q.GetMonitor(ctx, strings.TrimPrefix(monitor.ID, "schedule-"))
			if err != nil || saved.MatchedEventID.String != matched {
				t.Fatalf("Monitor did not record the expected match: %q, %v", saved.MatchedEventID.String, err)
			}
			if err := r.service.WakeEventSubscription(ctx, "fixture"); err != nil {
				t.Fatal(err)
			}
			batch, err := r.q.GetOpenEventSubscriptionBatch(ctx, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			if err := json.Unmarshal([]byte(batch.EventIds), &ids); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(ids, []string{"first", unmatched}) {
				t.Fatalf("sorting batch = %v, want the ordinary Event and trusted unmatched Event %s; matched Event was %s", ids, unmatched, matched)
			}
		})
	}
}
