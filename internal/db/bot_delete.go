package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/recally-io/dex/internal/db/sqlc"
)

var (
	ErrBotMissing = errors.New("bot not found")
	ErrDefaultBot = errors.New("the default bot cannot be deleted")
	ErrBotBusy    = errors.New("the bot has active work; stop its sessions, processes, and runs first")
	botIDPattern  = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func ValidateBotID(id string) error {
	if !botIDPattern.MatchString(id) {
		return errors.New("invalid bot ID")
	}
	return nil
}

func MCPGrantKey(scopeID, serverName string) [32]byte {
	return sha256.Sum256([]byte(scopeID + "\x00" + serverName))
}

func RequireBotExists(ctx context.Context, q *sqlc.Queries, id string) error {
	exists, err := q.BotExists(ctx, id)
	if err == nil && !exists {
		return ErrBotMissing
	}
	return err
}

func SessionBotExists(ctx context.Context, q *sqlc.Queries, id int64) error {
	exists, err := q.SessionBotExists(ctx, id)
	if err == nil && !exists {
		return ErrBotMissing
	}
	return err
}

func CheckDeleteBot(ctx context.Context, q *sqlc.Queries, id string) error {
	if id == "default" {
		return ErrDefaultBot
	}
	if err := RequireBotExists(ctx, q, id); err != nil {
		return err
	}
	busy, err := q.BotDeleteBusy(ctx, id)
	if err == nil && busy {
		return ErrBotBusy
	}
	return err
}

// WriteActiveChannel serializes a channel setting write with deletion.
func WriteActiveChannel(ctx context.Context, conn *sql.DB, botID string, write func(*sqlc.Queries) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return err
	}
	if err := RequireBotExists(ctx, q, botID); err != nil {
		return err
	}
	if err := write(q); err != nil {
		return err
	}
	return tx.Commit()
}

func CanStartChannel(ctx context.Context, q *sqlc.Queries, botID string) bool {
	err := RequireBotExists(context.WithoutCancel(ctx), q, botID)
	if err != nil && !errors.Is(err, ErrBotMissing) {
		slog.WarnContext(ctx, "check bot before starting channel", "bot", botID, "err", err)
	}
	return err == nil
}

type DeleteBotOptions struct {
	BotID                string
	Now                  time.Time
	PreMigration         bool
	RecordPendingCleanup bool
	ExcludeQuestionID    string
}

type DeletedBot struct {
	BotID                   string
	Name                    string
	RunnerID                string
	RunnerSandboxID         string
	LegacyVaultFiles        []string
	DismissedMainSessionIDs []int64
	UnblockedTaskIDs        []string
}

type botDeleteDB interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func collectDeleteRows[T any](ctx context.Context, conn botDeleteDB, query string, args ...any) ([]T, error) {
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []T
	for rows.Next() {
		var item T
		if err := rows.Scan(&item); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

// InspectBotDeletion reads the cleanup identifiers in either schema. It never returns secrets or
// arbitrary paths from the database.
func InspectBotDeletion(ctx context.Context, conn botDeleteDB, id string) (DeletedBot, error) {
	d := DeletedBot{BotID: id}
	if err := ValidateBotID(id); err != nil {
		return d, err
	}
	if id == "default" {
		return d, ErrDefaultBot
	}
	err := conn.QueryRowContext(ctx, `SELECT name, runner_id, runner_sandbox_id FROM bots WHERE id = ?`, id).
		Scan(&d.Name, &d.RunnerID, &d.RunnerSandboxID)
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrBotMissing
	}
	if err != nil {
		return d, err
	}
	d.LegacyVaultFiles = []string{"agent-" + id + ".age"}
	names, err := collectDeleteRows[string](ctx, conn, `SELECT name FROM mcp_servers WHERE bot_id = ? ORDER BY name`, id)
	for _, name := range names {
		key := MCPGrantKey(id, name)
		d.LegacyVaultFiles = append(d.LegacyVaultFiles, "mcp-"+hex.EncodeToString(key[:])+".age")
	}
	return d, err
}

// PrepareArchivePurge preserves the legacy Session ID maximum and records detached children
// until the one-time migration can install the final constraints. Call it under the writer.
func PrepareArchivePurge(ctx context.Context, tx *sql.Tx) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS session_id_watermark (id INTEGER PRIMARY KEY CHECK (id = 1), last_id INTEGER NOT NULL) STRICT`,
		`INSERT INTO session_id_watermark (id, last_id) VALUES (1, coalesce((SELECT max(id) FROM sessions), 0))
		 ON CONFLICT (id) DO UPDATE SET last_id = max(last_id, excluded.last_id)`,
		`CREATE TABLE IF NOT EXISTS purge_child_sessions (session_id INTEGER PRIMARY KEY) STRICT`,
	} {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

// DeleteBotData only changes control data. The caller owns the transaction and rolls it back on
// every error. Online callers must also hold the runtime reservation and run CheckDeleteBot in
// this transaction. The offline caller must hold the workspace lock and prepare the purge schema.
func DeleteBotData(ctx context.Context, tx *sql.Tx, opts DeleteBotOptions) (DeletedBot, error) {
	var fk int
	if err := tx.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return DeletedBot{}, err
	}
	if fk != 1 {
		return DeletedBot{}, errors.New("bot deletion requires SQLite foreign keys")
	}
	id, now := opts.BotID, opts.Now.UnixMilli()
	d, err := InspectBotDeletion(ctx, tx, id)
	if err != nil {
		return d, err
	}
	q := sqlc.New(tx)
	if opts.PreMigration {
		var eligible bool
		err := tx.QueryRowContext(ctx, `SELECT archived_at IS NOT NULL AND NOT EXISTS (
			SELECT 1 FROM submissions i JOIN sessions s ON s.id = i.session_id WHERE s.bot_id = ?1 AND i.status = 'pending'
		) FROM bots WHERE id = ?1`, id).Scan(&eligible)
		if err != nil {
			return d, err
		}
		if !eligible {
			return d, errors.New("offline purge requires an archived bot with no pending inputs")
		}
	} else if err := CheckDeleteBot(ctx, q, id); err != nil {
		return d, err
	}
	if err := detachBotSessions(ctx, tx, opts); err != nil {
		return d, err
	}
	d.DismissedMainSessionIDs, err = dismissBotQuestions(ctx, tx, opts)
	if err != nil {
		return d, err
	}
	if opts.PreMigration {
		// The migration will no longer see the discarded archive question as active.
		// Restore the surviving Main's front question while the same writer is held.
		for _, mainID := range d.DismissedMainSessionIDs {
			if _, err := q.PromoteQueuedQuestion(ctx, mainID); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return d, err
			}
		}
	}
	d.UnblockedTaskIDs, err = detachBotTasks(ctx, tx, d, now)
	if err != nil {
		return d, err
	}
	if err := removeBotTasks(ctx, tx, opts); err != nil {
		return d, err
	}
	if err := removeBotVaultEntries(ctx, tx, q, d); err != nil {
		return d, err
	}
	if err := removeBotRecords(ctx, tx, id); err != nil {
		return d, err
	}
	if opts.RecordPendingCleanup {
		data, err := json.Marshal(d.LegacyVaultFiles)
		if err != nil {
			return d, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO bot_deletions (bot_id, runner_id, runner_sandbox_id, legacy_vault_files, created_at)
			VALUES (?, ?, ?, ?, ?)`, id, d.RunnerID, d.RunnerSandboxID, string(data), now)
		if err != nil {
			return d, err
		}
	}
	return d, nil
}

const botSessions = `(SELECT id FROM sessions WHERE bot_id = ?1)`
const botSubmissions = `(SELECT id FROM submissions WHERE session_id IN ` + botSessions + `)`
const botTasks = `(SELECT id FROM tasks WHERE assignee_bot_id = ?1)`

func execDeleteStatements(ctx context.Context, tx *sql.Tx, id string, statements ...string) error {
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return fmt.Errorf("delete bot data (%s): %w", stmt, err)
		}
	}
	return nil
}

func detachBotSessions(ctx context.Context, tx *sql.Tx, opts DeleteBotOptions) error {
	id := opts.BotID
	if opts.PreMigration {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO purge_child_sessions (session_id)
			SELECT id FROM sessions WHERE bot_id <> ?1 AND parent_id IN `+botSessions, id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE task_sessions SET state = 'cancelled', ended_at = ?2
			WHERE state = 'running' AND session_id IN (SELECT id FROM sessions WHERE bot_id <> ?1 AND parent_id IN `+botSessions+`)`,
			id, opts.Now.UnixMilli()); err != nil {
			return err
		}
	}
	return execDeleteStatements(ctx, tx, id,
		`UPDATE sessions SET parent_id = NULL WHERE bot_id <> ?1 AND parent_id IN `+botSessions,
		`UPDATE sessions SET forked_from = NULL WHERE bot_id <> ?1 AND forked_from IN `+botSessions,
		`UPDATE submissions SET result_child_id = NULL WHERE session_id NOT IN `+botSessions+` AND result_child_id IN `+botSessions,
		`UPDATE submissions SET parent_request_id = NULL WHERE session_id NOT IN `+botSessions+` AND parent_request_id IN `+botSubmissions,
		`DELETE FROM fork_receipts WHERE source_id IN `+botSessions+` OR fork_id IN `+botSessions,
		`UPDATE plugin_sources SET task_bot_id = '', generation = generation + 1 WHERE task_bot_id = ?1`,
	)
}

func dismissBotQuestions(ctx context.Context, tx *sql.Tx, opts DeleteBotOptions) ([]int64, error) {
	const scoped = `q.action_bot_id = ?1 AND q.id <> ?2 AND q.status IN ('open', 'answered') AND q.session_id NOT IN ` + botSessions
	ids, err := collectDeleteRows[int64](ctx, tx, `SELECT DISTINCT q.session_id FROM questions q JOIN sessions c ON c.id = q.session_id
		WHERE q.queued = 0 AND c.channel_key = 'main' AND `+scoped+` ORDER BY q.session_id`, opts.BotID, opts.ExcludeQuestionID)
	if err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, `UPDATE questions AS q SET status = 'dismissed', settled_at = ?3 WHERE `+scoped,
		opts.BotID, opts.ExcludeQuestionID, opts.Now.UnixMilli())
	return ids, err
}

func detachBotTasks(ctx context.Context, tx *sql.Tx, d DeletedBot, now int64) ([]string, error) {
	id := d.BotID
	// An orphan loses its sibling scope. Remove dependencies in both directions,
	// even if both endpoints survive, before moving the child out of that scope.
	const orphanTasks = `(SELECT id FROM tasks WHERE assignee_bot_id <> ?1 AND parent_task_id IN ` + botTasks + `)`
	const lostEdges = `task_id IN ` + botTasks + ` OR depends_on_task_id IN ` + botTasks +
		` OR task_id IN ` + orphanTasks + ` OR depends_on_task_id IN ` + orphanTasks
	affected, err := collectDeleteRows[string](ctx, tx, `SELECT t.id FROM tasks t WHERE t.assignee_bot_id <> ?1 AND (
		t.parent_task_id IN `+botTasks+` OR t.authorized_by_root_id IN `+botTasks+` OR t.id IN (
			SELECT task_id FROM task_dependencies WHERE `+lostEdges+`
			UNION SELECT depends_on_task_id FROM task_dependencies WHERE `+lostEdges+`
		)) ORDER BY t.id`, id)
	if err != nil {
		return nil, err
	}
	unblocked, err := collectDeleteRows[string](ctx, tx, `SELECT DISTINCT t.id FROM tasks t JOIN task_dependencies d ON d.task_id = t.id
		WHERE t.assignee_bot_id <> ?1 AND t.status NOT IN ('done', 'cancelled') AND (`+lostEdges+`) ORDER BY t.id`, id)
	if err != nil {
		return nil, err
	}
	if err := execDeleteStatements(ctx, tx, id,
		`DELETE FROM task_dependencies WHERE `+lostEdges,
		`UPDATE tasks SET parent_task_id = NULL WHERE id IN `+orphanTasks,
		`UPDATE tasks SET authorized_by_root_id = NULL WHERE assignee_bot_id <> ?1 AND authorized_by_root_id IN `+botTasks,
	); err != nil {
		return nil, err
	}
	reviewers, err := collectDeleteRows[string](ctx, tx, `UPDATE tasks SET reviewer_kind = 'owner', reviewer_id = ''
		WHERE assignee_bot_id <> ?1 AND reviewer_kind = 'bot' AND reviewer_id = ?1 RETURNING id`, id)
	if err != nil {
		return nil, err
	}
	for _, taskID := range reviewers {
		if err := recordDeleteTaskChange(ctx, tx, taskID, "assign", fmt.Sprintf("Reviewer moved to Owner because Bot %q (%s) was deleted.", d.Name, id), now); err != nil {
			return nil, err
		}
	}
	for _, taskID := range affected {
		if err := recordDeleteTaskChange(ctx, tx, taskID, "note", fmt.Sprintf("Updated Task parent, authorization, or dependencies after deleting Bot %q (%s).", d.Name, id), now); err != nil {
			return nil, err
		}
	}
	primary, err := collectDeleteRows[string](ctx, tx, `SELECT task_id FROM task_sessions WHERE is_primary = 1
		AND (bot_id = ?1 OR session_id IN `+botSessions+`) AND task_id NOT IN `+botTasks, id)
	if err != nil {
		return nil, err
	}
	if err := execDeleteStatements(ctx, tx, id,
		`DELETE FROM task_sessions WHERE bot_id = ?1 OR session_id IN `+botSessions,
		`DELETE FROM task_external_runs WHERE bot_id = ?1`,
	); err != nil {
		return nil, err
	}
	for _, taskID := range primary {
		if _, err := tx.ExecContext(ctx, `UPDATE task_sessions SET is_primary = 1 WHERE id = (
			SELECT id FROM task_sessions WHERE task_id = ? ORDER BY started_at, id LIMIT 1)`, taskID); err != nil {
			return nil, err
		}
	}
	return unblocked, filterDeletedTaskWakes(ctx, tx, id, now)
}

func recordDeleteTaskChange(ctx context.Context, tx *sql.Tx, taskID, kind, content string, now int64) error {
	var seq int64
	err := tx.QueryRowContext(ctx, `UPDATE tasks SET revision = revision + 1, next_entry_seq = next_entry_seq + 1,
		updated_at = max(updated_at, ?2) WHERE id = ?1 RETURNING next_entry_seq - 1`, taskID, now).Scan(&seq)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_entries (task_id, seq, kind, actor_kind, content, created_at)
		VALUES (?, ?, ?, 'system', ?, ?)`, taskID, seq, kind, content, now)
	return err
}

func filterDeletedTaskWakes(ctx context.Context, tx *sql.Tx, id string, now int64) error {
	const deletedKeys = `(SELECT 'T-' || number FROM tasks WHERE assignee_bot_id = ?1)`
	ids, err := collectDeleteRows[string](ctx, tx, `UPDATE submissions AS s SET content = json_set(content, '$.items', (
		SELECT json_group_array(json(item.value)) FROM json_each(s.content, '$.items') item
		WHERE item.value ->> 'taskKey' NOT IN `+deletedKeys+`
	)) WHERE s.session_id NOT IN `+botSessions+` AND s.kind = 'task_wake' AND s.status = 'pending' AND s.admitted_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM task_wake_admission_snapshots snap WHERE snap.submission_id = s.id)
	AND EXISTS (SELECT 1 FROM json_each(s.content, '$.items') WHERE value ->> 'taskKey' IN `+deletedKeys+`)
	RETURNING id`, id)
	if err != nil {
		return err
	}
	for _, submissionID := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM task_inputs WHERE submission_id = ?`, submissionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE submissions SET status = 'unanswered', reason = 'withdrawn', settled_at = ?2
			WHERE id = ?1 AND json_array_length(content, '$.items') = 0`, submissionID, now); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO task_inputs (submission_id, task_id)
			SELECT s.id, t.id FROM submissions s JOIN sessions c ON c.id = s.session_id
			JOIN tasks t ON t.assignee_bot_id = c.bot_id AND 'T-' || t.number = s.content ->> '$.items[0].taskKey'
			WHERE s.id = ? AND json_array_length(s.content, '$.items') = 1`, submissionID); err != nil {
			return err
		}
	}
	// A snapshot is an exact replay receipt, even if admission did not complete before a crash.
	return execDeleteStatements(ctx, tx, id, `UPDATE task_wake_admission_snapshots SET task_id = NULL WHERE task_id IN `+botTasks)
}

func removeBotTasks(ctx context.Context, tx *sql.Tx, opts DeleteBotOptions) error {
	id := opts.BotID
	if err := execDeleteStatements(ctx, tx, id,
		`DELETE FROM task_inputs WHERE task_id IN `+botTasks+` OR submission_id IN `+botSubmissions,
		`DELETE FROM task_wake_admission_snapshots WHERE submission_id IN `+botSubmissions,
		`DELETE FROM task_sessions WHERE task_id IN `+botTasks,
		`DELETE FROM task_external_runs WHERE task_id IN `+botTasks,
		`DELETE FROM task_objects WHERE task_id IN `+botTasks,
		`DELETE FROM task_waits WHERE task_id IN `+botTasks,
	); err != nil {
		return err
	}
	if opts.PreMigration {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER task_entries_no_delete`); err != nil {
			return err
		}
		if err := execDeleteStatements(ctx, tx, id, `DELETE FROM task_entries WHERE task_id IN `+botTasks); err != nil {
			return err
		}
	}
	if err := execDeleteStatements(ctx, tx, id, `DELETE FROM tasks WHERE assignee_bot_id = ?1`); err != nil {
		return err
	}
	if opts.PreMigration {
		_, err := tx.ExecContext(ctx, `CREATE TRIGGER task_entries_no_delete BEFORE DELETE ON task_entries
			BEGIN SELECT RAISE(ABORT, 'retract a Task entry with a tombstone'); END`)
		return err
	}
	return nil
}

func removeBotVaultEntries(ctx context.Context, tx *sql.Tx, q *sqlc.Queries, d DeletedBot) error {
	tg, err := q.GetTelegramSettings(ctx, d.BotID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_entries WHERE kind = 'credential' AND owner = ''
		AND name = ?1 AND instr(?1, '::vault:') > 0 AND NOT EXISTS (SELECT 1 FROM telegram_manager WHERE credential_ref = ?1)`, tg.Token); err != nil {
		return err
	}
	for _, file := range d.LegacyVaultFiles[1:] {
		key := file[len("mcp-") : len(file)-len(".age")]
		if _, err := tx.ExecContext(ctx, `DELETE FROM vault_entries WHERE kind = 'mcp' AND owner = '' AND name = ?`, key); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM vault_entries WHERE kind = 'agent' AND owner = ?`, d.BotID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n > 0 {
		_, err := tx.ExecContext(ctx, `UPDATE vault_revision SET rev = rev + 1 WHERE id = 1`)
		return err
	}
	return nil
}

func removeBotRecords(ctx context.Context, tx *sql.Tx, id string) error {
	if err := execDeleteStatements(ctx, tx, id,
		`DELETE FROM wechat_runtime WHERE (bot_id, owner) IN (SELECT wechat_bot_id, owner FROM wechat_settings WHERE bot_id = ?1)`,
		`DELETE FROM telegram_settings WHERE bot_id = ?1`,
		`DELETE FROM feishu_settings WHERE bot_id = ?1`,
		`DELETE FROM wechat_settings WHERE bot_id = ?1`,
		`DELETE FROM telegram_managed_setups WHERE bot_id = ?1`,
		`DELETE FROM telegram_album_members WHERE bot_id = ?1`,
		`DELETE FROM telegram_effects WHERE bot_id = ?1`,
		`DELETE FROM telegram_callbacks WHERE bot_id = ?1`,
		`DELETE FROM channel_webhook_queue WHERE bot_id = ?1`,
		`DELETE FROM channel_commands WHERE bot_id = ?1`,
		`DELETE FROM automation_notification_targets WHERE bot_id = ?1`,
		`DELETE FROM automation_tool_operations WHERE bot_id = ?1 OR session_id IN `+botSessions+` OR source_request_id IN `+botSubmissions,
		`DELETE FROM automation_runs WHERE automation_id IN (SELECT id FROM automations WHERE bot_id = ?1)`,
		`DELETE FROM automations WHERE bot_id = ?1`,
		`DELETE FROM question_messages WHERE bot_id = ?1 OR question_id IN (SELECT id FROM questions WHERE session_id IN `+botSessions+`)`,
		`DELETE FROM questions WHERE session_id IN `+botSessions,
		`DELETE FROM web_notifications WHERE bot_id = ?1 OR session_id IN `+botSessions,
		`DELETE FROM outbox_files WHERE bot_id = ?1`,
		`DELETE FROM outbox_messages WHERE bot_id = ?1 OR session_id IN `+botSessions+` OR source_submission_id IN `+botSubmissions,
		`DELETE FROM monitors WHERE bot_id = ?1 OR session_id IN `+botSessions+` OR source_submission_id IN `+botSubmissions+` OR root_request_id IN `+botSubmissions,
		`DELETE FROM background_commands WHERE session_id IN `+botSessions+` OR source_request_id IN `+botSubmissions,
		`DELETE FROM compact_receipts WHERE session_id IN `+botSessions,
		`DELETE FROM acp_attempts WHERE submission_id IN `+botSubmissions,
		`DELETE FROM acp_bindings WHERE session_id IN `+botSessions,
		`DELETE FROM main_turn_stops WHERE session_id IN `+botSessions,
		`DELETE FROM telegram_queue_acknowledgements WHERE submission_id IN `+botSubmissions,
		`DELETE FROM task_tool_operations WHERE bot_id = ?1 OR session_id IN `+botSessions+` OR source_request_id IN `+botSubmissions,
		`DELETE FROM dreams WHERE bot_id = ?1 OR id IN `+botSubmissions,
		`DELETE FROM submissions WHERE session_id IN `+botSessions,
		`DELETE FROM sessions WHERE bot_id = ?1`,
		`DELETE FROM bot_plugins WHERE bot_id = ?1`,
		`DELETE FROM mcp_servers WHERE bot_id = ?1`,
	); err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `DELETE FROM bots WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrBotMissing
	}
	return nil
}
