package tools

import (
	"errors"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	tasksvc "github.com/recally-io/dex/internal/task"
)

func TestUserEventConditionUsesTrustedCurrentHeadAndRejectsStaleAcceptance(t *testing.T) {
	t.Parallel()
	s, conn := openTools(t)
	ctx := t.Context()
	now := time.Now()
	s.now = func() time.Time { return now }
	row, err := s.tasks.CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{
		AssigneeBotID: "assignee", Title: "Verify required CI", Status: tasksvc.StatusInProgress,
	})
	if err != nil {
		t.Fatal(err)
	}
	key := tasksvc.FormatKey(row.Number)
	const ns, condition = "repo/fixture", "required_checks_passed"
	object := tasksvc.Object{Type: "pull", Key: "42"}
	if err := s.tasks.LinkObject(ctx, "assignee", row.ID, ns, object); err != nil {
		t.Fatal(err)
	}
	other := tasksvc.Object{Type: "pull", Key: "43"}
	if err := s.tasks.LinkObject(ctx, "assignee", row.ID, ns, other); err != nil {
		t.Fatal(err)
	}
	producer := event.New(conn, s.tasks)
	observe := func(receipt, head string, at int64, trusted, snapshot bool) event.Receipt {
		t.Helper()
		headAt := int64(0)
		if snapshot {
			headAt = at
		}
		e, err := producer.Accept(ctx, event.Event{
			Namespace: ns, ReceiptKey: receipt, ChangeKey: receipt, Type: condition, Revision: head,
			OccurredAt: at, HeadObservedAt: headAt, Objects: []event.Object{event.Object(object)}, ResolveWait: trusted, Content: "Upstream check result",
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}

	// One already observed authorized fact is sufficient; record-only input does not supersede it.
	observe("initial", "old-head", 100, true, true)
	observe("record-only", "untrusted-head", 101, false, false)
	c := scopedToolCall(t.Context(), t, conn, row, tasksvc.RoleDelivery, "wait-ci")
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockTaskWriter(ctx); err != nil {
		t.Fatal(err)
	}
	conv, source, err := caller(ctx, q, c)
	if err != nil {
		t.Fatal(err)
	}
	row, err = q.GetTask(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	ledger := tasksvc.NewLedger(q)
	if _, err := ledger.RegisterWait(ctx, tasksvc.BotForInput(conv, source), tasksvc.OriginTaskWake, row, tasksvc.Wait{
		Namespace: ns, Type: condition, Object: object, Revision: "pre-observed-stale-head", Deadline: now.Add(time.Hour).UnixMilli(),
	}, now.UnixMilli()); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("first registration ignored the previously observed head: %v", err)
	}
	row, err = ledger.RegisterWait(ctx, tasksvc.BotForInput(conv, source), tasksvc.OriginTaskWake, row, tasksvc.Wait{
		Namespace: ns, Type: condition, Object: object, Revision: "old-head", Deadline: now.Add(time.Hour).UnixMilli(),
	}, now.UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := tasksvc.ComputeBlockers(ctx, q, row); err != nil || len(got) != 0 {
		t.Fatalf("the existing trusted observation must resolve the exact-head condition: %+v, %v", got, err)
	}
	if _, err := ledger.RegisterWait(ctx, tasksvc.BotForInput(conv, source), tasksvc.OriginTaskWake, row, tasksvc.Wait{
		Namespace: ns, Type: condition, Object: other, Revision: "different-head", Deadline: now.Add(time.Hour).UnixMilli(),
	}, now.UnixMilli()); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("incompatible acceptance target was accepted: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s.tasks.Notify(ledger)
	c.Key += "/evidence"
	e, err := s.Post(ctx, c, TaskPostArgs{ID: key, Content: "Required checks inspected"})
	if err != nil {
		t.Fatal(err)
	}
	if first := observe("new-head", "new-head", 200, true, true); first.ResolvedWaits != 1 || !first.Alerted {
		t.Fatalf("single trusted observation did not resolve the updated head: %+v", first)
	}
	if earlier := observe("later-old-revision-completion", "old-head", 210, true, false); earlier.ResolvedWaits != 0 || earlier.Alerted {
		t.Fatalf("later completion from the old revision changed the current wait: %+v", earlier)
	}
	if stale := observe("older-snapshot", "old-head", 110, true, true); stale.ResolvedWaits != 0 || stale.Alerted {
		t.Fatalf("a delayed old snapshot changed the current wait: %+v", stale)
	}
	if duplicate := observe("new-head", "new-head", 200, true, true); !duplicate.Duplicate || duplicate.Alerted {
		t.Fatalf("duplicate changed the current wait: %+v", duplicate)
	}
	// GitHub snapshot timestamps can tie. Keep the gate blocked rather than
	// using the order in which two conflicting deliveries reached Dex.
	if tied := observe("ambiguous-snapshot", "old-head", 200, true, true); tied.ResolvedWaits != 0 || !tied.Alerted {
		t.Fatalf("conflicting observations did not invalidate evidence: %+v", tied)
	}
	if late := observe("exact-but-ambiguous", "new-head", 215, true, false); late.ResolvedWaits != 0 || late.Alerted {
		t.Fatalf("ordinary evidence resolved an ambiguous head: %+v", late)
	}
	if confirmed := observe("later-snapshot", "new-head", 220, true, true); confirmed.ResolvedWaits != 1 || !confirmed.Alerted {
		t.Fatalf("newer authoritative snapshot did not clear the ambiguity: %+v", confirmed)
	}
	current, err := sqlc.New(conn).GetTask(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	a := TaskUpdateArgs{ID: key, Status: "done", Result: "Verified CI", Evidence: []int64{e.Seq}, ExpectedRevision: current.Revision, CheckedRevision: "old-head"}
	c.Key += "/stale"
	if _, err := s.Update(ctx, c, a); !errors.Is(err, tasksvc.ErrConflict) {
		t.Fatalf("stale required checks established acceptance: %v", err)
	}
	c.Key += "/stale-evidence"
	a.CheckedRevision = "new-head"
	if _, err := s.Update(ctx, c, a); !errors.Is(err, tasksvc.ErrInvalid) {
		t.Fatalf("evidence from the old head satisfied current acceptance: %v", err)
	}
	c.Key += "/fresh-evidence"
	fresh, err := s.Post(ctx, c, TaskPostArgs{ID: key, Content: "Checks verified on new-head"})
	if err != nil {
		t.Fatal(err)
	}
	current, err = sqlc.New(conn).GetTask(ctx, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	c.Key += "/current"
	a.CheckedRevision, a.ExpectedRevision, a.Evidence = "new-head", current.Revision, []int64{fresh.Seq}
	if done, err := s.Update(ctx, c, a); err != nil || done.Status != "done" {
		t.Fatalf("verified the current head: %+v, %v", done, err)
	}
}

func TestUserKeepsAllRequiredSourceConditionsOnTheSameHead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, first, second    string
		prior, closed, expired bool
	}{
		{name: "CI first", first: "ci", second: "review"},
		{name: "review first", first: "review", second: "ci"},
		{name: "evidence arrives before the snapshot", first: "ci", second: "review", prior: true},
		{name: "stopped required monitor", first: "ci", second: "review", closed: true},
		{name: "expired required monitor", first: "ci", second: "review", expired: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, conn := openTools(t)
			ctx := t.Context()
			at := time.Now().Add(-time.Minute).UnixMilli()
			const namespace = "checks/fixture"
			object := tasksvc.Object{Type: "pull", Key: "42"}
			row, err := s.tasks.CreateTask(ctx, tasksvc.Owner, tasksvc.OriginUser, tasksvc.CreateTaskParams{AssigneeBotID: "assignee", Title: "Verify both required conditions", Status: tasksvc.StatusInProgress})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.tasks.LinkObject(ctx, "assignee", row.ID, namespace, object); err != nil {
				t.Fatal(err)
			}
			producer := event.New(conn, s.tasks)
			observe := func(key, kind, head string, when, proof int64) event.Receipt {
				t.Helper()
				r, err := producer.Accept(ctx, event.Event{Namespace: namespace, ReceiptKey: key, ChangeKey: key, Type: kind, Revision: head, OccurredAt: when,
					HeadObservedAt: proof, Objects: []event.Object{event.Object(object)}, ResolveWait: true})
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			call := scopedToolCall(ctx, t, conn, row, tasksvc.RoleDelivery, "required")
			register := func(kind, head string, deadline int64, stop bool) error {
				t.Helper()
				tx, err := conn.BeginTx(ctx, nil)
				if err != nil {
					return err
				}
				defer func() { _ = tx.Rollback() }()
				q := sqlc.New(tx)
				if err := q.LockTaskWriter(ctx); err != nil {
					return err
				}
				current, err := q.GetTask(ctx, row.ID)
				if err != nil {
					return err
				}
				conv, source, err := caller(ctx, q, call)
				if err != nil {
					return err
				}
				ledger := tasksvc.NewLedger(q)
				wait := tasksvc.Wait{Namespace: namespace, Type: kind, Object: object, Revision: head, Deadline: deadline}
				if _, err := ledger.RegisterWait(ctx, tasksvc.BotForInput(conv, source), tasksvc.OriginTaskWake, current, wait, at); err != nil {
					return err
				}
				if stop {
					w, err := q.FindEventMonitor(ctx, sqlc.FindEventMonitorParams{TaskID: current.ID, Generation: current.Generation, Namespace: namespace,
						ObjectType: object.Type, ObjectKey: object.Key, EventType: kind})
					if err != nil {
						return err
					}
					if _, err := q.StopEventMonitor(ctx, sqlc.StopEventMonitorParams{ID: w.ID, SessionID: current.ResponsibleSessionID, At: at}); err != nil {
						return err
					}
				}
				if err := tx.Commit(); err != nil {
					return err
				}
				s.tasks.Notify(ledger)
				return nil
			}
			deadline := at + time.Hour.Milliseconds()
			observe("head-a", "head", "a", at, at)
			observe("first-a", tc.first, "a", at+1, 0)
			if !tc.closed && !tc.expired {
				observe("second-a", tc.second, "a", at+2, 0)
			}
			if err := register(tc.first, "a", deadline, false); err != nil {
				t.Fatal(err)
			}
			limit := deadline
			if tc.expired {
				limit = at + 300
			}
			if err := register(tc.second, "a", limit, tc.closed); err != nil {
				t.Fatal(err)
			}
			assertBlockers := func(kind string) {
				t.Helper()
				q := sqlc.New(conn)
				current, err := q.GetTask(ctx, row.ID)
				if err != nil {
					t.Fatal(err)
				}
				blockers, err := tasksvc.ComputeBlockers(ctx, q, current)
				if err != nil || kind == "" && len(blockers) != 0 || kind != "" && (len(blockers) != 1 || blockers[0].EventType != kind) {
					t.Fatalf("expected missing condition %q, got %+v: %v", kind, blockers, err)
				}
			}
			if !tc.closed && !tc.expired {
				assertBlockers("")
			}
			key := tasksvc.FormatKey(row.Number)
			readTask := func() sqlc.Task {
				t.Helper()
				current, err := sqlc.New(conn).GetTask(ctx, row.ID)
				if err != nil {
					t.Fatal(err)
				}
				return current
			}
			var oldEvidence []int64
			snapshotKind := tc.first
			if tc.prior {
				for _, kind := range []string{tc.first, tc.second} {
					if r := observe("early-b-"+kind, kind, "b", at+10, 0); r.ResolvedWaits != 0 || r.Alerted {
						t.Fatal("ordinary evidence moved the head")
					}
				}
				// B's Source evidence arrived, but A is still current when the Bot verifies it.
				call.Key += "/verify-a"
				note, err := s.Post(ctx, call, TaskPostArgs{ID: key, Content: "Both conditions verified on A"})
				if err != nil {
					t.Fatal(err)
				}
				call.Key += "/review-a"
				if review, err := s.Update(ctx, call, TaskUpdateArgs{ID: key, Status: "in_review", Result: "Verified A", Evidence: []int64{note.Seq},
					CheckedRevision: "a", ExpectedRevision: readTask().Revision}); err != nil || review.Status != "in_review" {
					t.Fatalf("A was not submitted for review: %+v, %v", review, err)
				}
				entries, err := sqlc.New(conn).ListTaskEntries(ctx, row.ID)
				if err != nil {
					t.Fatal(err)
				}
				oldEvidence = append(oldEvidence, note.Seq)
				for _, e := range entries {
					if e.Kind == tasksvc.KindNote && e.Tag == tasksvc.TagDecision {
						oldEvidence = append(oldEvidence, e.Seq)
					}
				}
				if len(oldEvidence) != 2 {
					t.Fatal("missing the A acceptance entry")
				}
				snapshotKind = "head" // Neither B condition relies on this event as its own evidence.
			}
			firstB := observe("first-b", snapshotKind, "b", at+20, at+20)
			want := int64(1)
			if tc.prior {
				want++
			}
			if firstB.ResolvedWaits != want || !firstB.Alerted {
				t.Fatalf("head transition and exact evidence: %+v", firstB)
			}
			if tc.prior {
				assertBlockers("")
			} else {
				assertBlockers(tc.second)
			}
			for _, kind := range []string{tc.first, tc.second} {
				if r := observe("late-"+kind+"-a", kind, "a", at+40, 0); r.ResolvedWaits != 0 || r.Alerted {
					t.Fatal("a late completion rolled back head B")
				}
			}
			if err := register("additional", "a", deadline, false); !errors.Is(err, tasksvc.ErrConflict) {
				t.Fatalf("registration revived a stale target: %v", err)
			}
			if !tc.prior {
				want := int64(1)
				if tc.closed || tc.expired {
					want = 0
				}
				if got := observe("second-b", tc.second, "b", at+35, 0); got.ResolvedWaits != want {
					t.Fatalf("exact B evidence: %+v", got)
				}
			}
			if tc.closed || tc.expired {
				assertBlockers(tc.second)
				return
			}
			assertBlockers("")
			for _, seq := range oldEvidence {
				call.Key += "/reject-a"
				if _, err := s.Update(ctx, call, TaskUpdateArgs{ID: key, Status: "done", Result: "Verified", Evidence: []int64{seq},
					CheckedRevision: "b", ExpectedRevision: readTask().Revision}); !errors.Is(err, tasksvc.ErrInvalid) {
					t.Fatalf("B accepted Bot evidence from before the head change (seq %d): %v", seq, err)
				}
			}
			call.Key += "/evidence"
			e, err := s.Post(ctx, call, TaskPostArgs{ID: key, Content: "Both conditions verified on B"})
			if err != nil {
				t.Fatal(err)
			}
			if tc.prior {
				if got := observe("head-b-reconfirmed", "head", "b", at+50, at+50); got.ResolvedWaits != 0 || got.Alerted {
					t.Fatalf("same-head confirmation changed effective evidence: %+v", got)
				}
			}
			call.Key += "/accept"
			if result, err := s.Update(ctx, call, TaskUpdateArgs{ID: key, Status: "done", Result: "Verified", Evidence: []int64{e.Seq},
				CheckedRevision: "b", ExpectedRevision: readTask().Revision}); err != nil || result.Status != "done" {
				t.Fatalf("one shared current head must be acceptable: %+v %v", result, err)
			}
		})
	}
}
