package db_test

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
	"github.com/vaayne/dex/internal/db"
)

func TestUserKeepsRSSHistoryAcrossEventSubscriptionRename(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "control.sqlite")
	raw, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, migrationFS(t, func(string) bool { return true }))
	if err != nil {
		t.Fatal(err)
	}

	// Given an RSS subscription on the previous schema with saved poll and sorting state.
	const previous = 20261224130000
	if _, err := provider.UpTo(ctx, previous); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, created_at) VALUES ('bot', 'Bot', '', '', 1);
		INSERT INTO plugins (name, enabled) VALUES ('rss', 1);
		INSERT INTO sources (id, plugin_name, name, enabled, config, generation, bot_id, mode,
			interval_seconds, preferences, consumed_seq, last_run, poll_cursor, polled_at)
		VALUES ('feed', 'rss', 'News', 1, '{"url":"https://example.test/rss"}', 7, 'bot', 'scheduled',
			60, 'Product releases', 4, 20, '["rss-guid"]', 18);
		INSERT INTO vault_entries (kind, owner, name, ciphertext, updated_at)
		VALUES ('credential', '', 'plugin-source/feed', x'CAFE', 1);
		INSERT INTO sessions (id, bot_id, channel_key, created_at) VALUES (1, 'bot', 'event:feed', 1);
		INSERT INTO submissions (id, session_id, content, status, source, created_at)
		VALUES ('sort', 1, '{}', 'pending', 'event', 3);
		INSERT INTO events (id, source_id, namespace, change_key, event_type, objects, revision, content,
			source_url, occurred_at, received_at, disposition, received_seq, title, summary)
		VALUES ('post', 'feed', 'source:feed', 'rss-guid', 'item.published', '[{"type":"feed_item","key":"rss-guid"}]', '', '',
			'https://example.test/post', 10, 11, 'unmatched', 5, 'Release', 'Release notes');
		INSERT INTO event_receipts (namespace, receipt_key, event_id) VALUES ('source:feed', 'rss-guid', 'post');
		INSERT INTO source_batches (id, source_id, event_ids, last_event_seq, submission_id, created_at)
		VALUES ('frozen', 'feed', '["post"]', 5, 'sort', 21);
	`); err != nil {
		t.Fatal(err)
	}

	for _, step := range []struct {
		name, subscriptions, batches, subscriptionID, generation, revoked string
		rollback                                                          bool
	}{
		{"upgrade", "event_subscriptions", "event_batches", "subscription_id", "7", "8", false},
		{"rollback", "sources", "source_batches", "source_id", "8", "9", true},
		{"upgrade again", "event_subscriptions", "event_batches", "subscription_id", "9", "10", false},
	} {
		t.Run(step.name, func(t *testing.T) {
			ctx := t.Context()
			// When Dex starts on the new schema or the migration rolls back.
			if step.rollback {
				if _, err := provider.DownTo(ctx, previous); err != nil {
					t.Fatal(err)
				}
			} else {
				conn, err := db.Open(ctx, path)
				if err != nil {
					t.Fatal(err)
				}
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}
			}

			// Then the subscription can resume with its history, credentials and open batch.
			assertTaskBoardRows(t, raw, `SELECT json_array(p.enabled, s.enabled, json(s.config), s.mode, s.interval_seconds,
				s.preferences, s.consumed_seq, s.last_run, json(s.poll_cursor), s.polled_at)
				FROM `+step.subscriptions+` s JOIN plugins p ON p.name = s.plugin_name WHERE s.id = 'feed'`,
				`[1,1,{"url":"https://example.test/rss"},"scheduled",60,"Product releases",4,20,["rss-guid"],18]`)
			assertTaskBoardRows(t, raw, `SELECT v.name || ':' || hex(v.ciphertext) FROM vault_entries v JOIN `+step.subscriptions+` s
				ON v.name = 'plugin-source/' || s.id WHERE v.kind = 'credential' AND v.owner = ''`, "plugin-source/feed:CAFE")
			assertTaskBoardRows(t, raw, `SELECT json_array(e.event_type, e.title, e.summary, e.source_url, e.received_seq, json(b.event_ids), b.last_event_seq, c.channel_key)
				FROM events e JOIN event_receipts r ON r.event_id = e.id AND r.namespace = e.namespace
				JOIN `+step.batches+` b ON b.`+step.subscriptionID+` = e.`+step.subscriptionID+`
				JOIN submissions i ON i.id = b.submission_id JOIN sessions c ON c.id = i.session_id
				WHERE e.namespace = 'source:feed' AND r.receipt_key = 'rss-guid' AND b.settled_at IS NULL`,
				`["item.published","Release","Release notes","https://example.test/post",5,["post"],5,"event:feed"]`)
			assertTaskBoardRows(t, raw, `SELECT CAST(generation AS TEXT) FROM `+step.subscriptions, step.generation)
			if _, err := raw.ExecContext(ctx, `UPDATE plugins SET enabled = 0 WHERE name = 'rss';
				UPDATE plugins SET enabled = 1 WHERE name = 'rss';`); err != nil {
				t.Fatal(err)
			}
			assertTaskBoardRows(t, raw, `SELECT CAST(generation AS TEXT) FROM `+step.subscriptions, step.revoked)
			assertIntactSchema(t, raw)
		})
	}
}
