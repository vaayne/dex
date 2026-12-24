package event_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
)

func TestUserKeepsSourceReferencesWhenOldDisplayFieldsExpire(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _, conn, _ := openEventStore(t, filepath.Join(t.TempDir(), "control.sqlite"))
	seedBatchBot(t, conn)
	q := sqlc.New(conn)
	now := time.Now()

	// Given an unreferenced event and a frozen batch with structured display fields.
	old := batchEvent("old")
	old.Title, old.URL = "Issue title", "https://example.test/issue/1"
	old.AuthorLogin, old.AuthorAssociation = "tester", "MEMBER"
	old.Revision, old.TrustedMonitor = "rev-1", true
	batched := old
	batched.ReceiptKey, batched.ChangeKey = "frozen", "frozen"
	fresh := old
	fresh.ReceiptKey, fresh.ChangeKey = "fresh", "fresh"
	receipts, err := s.AcceptBatch(ctx, []event.Event{old, batched, fresh}, nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := q.GetEvent(ctx, receipts[0].EventID)
	if err != nil || first.Title != old.Title || first.Summary != old.Summary || first.SourceUrl != old.URL ||
		first.AuthorLogin != old.AuthorLogin || first.AuthorAssociation != old.AuthorAssociation ||
		first.Namespace != "source:"+old.SubscriptionID || first.SubscriptionID.String != old.SubscriptionID || first.TrustedBotID.String != old.BotID {
		t.Fatalf("structured intake: %+v, %v", first, err)
	}
	second, err := q.GetEvent(ctx, receipts[1].EventID)
	if err != nil || !first.ReceivedSeq.Valid || !second.ReceivedSeq.Valid || second.ReceivedSeq.Int64 <= first.ReceivedSeq.Int64 {
		t.Fatalf("received sequence: %+v then %+v, %v", first.ReceivedSeq, second.ReceivedSeq, err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO event_batches (id, subscription_id, event_ids, last_event_seq, created_at)
		VALUES ('frozen', ?, json_array(?), ?, ?)`, old.SubscriptionID, second.ID, second.ReceivedSeq.Int64, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE events SET received_at = ? WHERE id IN (?, ?)`,
		now.Add(-31*24*time.Hour).UnixMilli(), first.ID, second.ID); err != nil {
		t.Fatal(err)
	}

	// When retention clears expired display fields.
	if n, err := s.ClearExpiredBodies(ctx, now); err != nil || n != 1 {
		t.Fatalf("expired display records = %d, %v; want 1", n, err)
	}

	// Then the old event still matches its change and keeps the Monitor keys.
	pruned, err := q.GetEvent(ctx, first.ID)
	if err != nil || pruned.Title != "" || pruned.Summary != "" || pruned.SourceUrl != "" ||
		pruned.AuthorLogin != "" || pruned.AuthorAssociation != "" || pruned.ReceivedSeq != first.ReceivedSeq ||
		pruned.TrustedBotID != first.TrustedBotID || pruned.Revision != first.Revision || pruned.Objects != first.Objects {
		t.Fatalf("expired record: %+v, %v", pruned, err)
	}
	old.ReceiptKey = "redelivery"
	if got, err := s.Accept(ctx, old); err != nil || !got.Duplicate || got.EventID != first.ID {
		t.Fatalf("expired event lost its deduplication key: %+v, %v", got, err)
	}
	for _, receipt := range receipts[1:] {
		row, err := q.GetEvent(ctx, receipt.EventID)
		if err != nil || row.Summary != old.Summary {
			t.Fatalf("kept record missing its display fields: %+v, %v", row, err)
		}
	}
}
