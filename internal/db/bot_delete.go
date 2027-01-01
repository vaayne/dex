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
	"strings"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
)

var (
	ErrBotMissing = errors.New("bot not found")
	ErrDefaultBot = errors.New("built-in bots cannot be deleted")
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

var ErrCoordinatorReadOnly = errors.New("the shared Coordinator is read-only. Edit instructions in the Project settings")

// A legacy Bot can have this ID. The first Project and its Coordinator commit together.
func IsCoordinator(ctx context.Context, q *sqlc.Queries, id string) (bool, error) {
	if id != "coordinator" {
		return false, nil
	}
	return q.HasProjects(ctx)
}

func CheckBotWrite(ctx context.Context, q *sqlc.Queries, id string) error {
	shared, err := IsCoordinator(ctx, q, id)
	if err != nil {
		return err
	}
	if shared {
		return ErrCoordinatorReadOnly
	}
	return nil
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
	if id == "default" || id == "coordinator" {
		return ErrDefaultBot
	}
	if err := RequireBotExists(ctx, q, id); err != nil {
		return err
	}
	if err := CheckBotWorkDependencies(ctx, q, id); err != nil {
		return err
	}
	busy, err := q.BotDeleteBusy(ctx, id)
	if err == nil && busy {
		return ErrBotBusy
	}
	return err
}

// CheckBotWorkDependencies also protects recovery after the public Bot row is gone.
func CheckBotWorkDependencies(ctx context.Context, q *sqlc.Queries, id string) error {
	work, err := q.BotWorkDependencies(ctx, id)
	if err != nil {
		return err
	}
	if len(work) > 0 {
		return fmt.Errorf("%w: %s", ErrBotBusy, strings.Join(work, ", "))
	}
	return nil
}

// WriteActiveChannel serializes a channel setting write with deletion.
func WriteActiveChannel(ctx context.Context, conn *sql.DB, channelID, platform string, write func(*sqlc.Queries) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := sqlc.New(tx)
	if err := q.LockBotWriter(ctx); err != nil {
		return err
	}
	if _, err := ChannelTarget(ctx, q, channelID, platform); errors.Is(err, ErrChannelTarget) {
		return ErrBotMissing
	} else if err != nil {
		return err
	}
	if err := write(q); err != nil {
		return err
	}
	return tx.Commit()
}

func CanStartChannel(ctx context.Context, q *sqlc.Queries, channelID, platform string) bool {
	_, err := ChannelTarget(context.WithoutCancel(ctx), q, channelID, platform)
	if err != nil && !errors.Is(err, ErrChannelTarget) {
		slog.WarnContext(ctx, "check destination before starting channel", "channel", channelID, "err", err)
	}
	return err == nil
}

type DeleteBotOptions struct {
	BotID             string
	Now               time.Time
	ExcludeQuestionID string
}

type DeletedBot struct {
	BotID            string
	Name             string
	LegacyVaultFiles []string
	Channels         []sqlc.ListBotChannelsRow
	ConversationIDs  []int64
}

func collectDeleteRows[T any](ctx context.Context, conn *sql.Tx, query string, args ...any) ([]T, error) {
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

func inspectBotDeletion(ctx context.Context, conn *sql.Tx, id string) (DeletedBot, error) {
	d := DeletedBot{BotID: id}
	if err := ValidateBotID(id); err != nil {
		return d, err
	}
	if id == "default" || id == "coordinator" {
		return d, ErrDefaultBot
	}
	err := conn.QueryRowContext(ctx, `SELECT name FROM bots WHERE id = ?`, id).
		Scan(&d.Name)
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

// DeleteBotData runs under the caller’s writer transaction and runtime reservation.
func DeleteBotData(ctx context.Context, tx *sql.Tx, opts DeleteBotOptions) (DeletedBot, error) {
	var fk int
	if err := tx.QueryRowContext(ctx, `PRAGMA foreign_keys`).Scan(&fk); err != nil {
		return DeletedBot{}, err
	}
	if fk != 1 {
		return DeletedBot{}, errors.New("bot deletion requires SQLite foreign keys")
	}
	id, now := opts.BotID, opts.Now.UnixMilli()
	d, err := inspectBotDeletion(ctx, tx, id)
	if err != nil {
		return d, err
	}
	q := sqlc.New(tx)
	if err := CheckDeleteBot(ctx, q, id); err != nil {
		return d, err
	}
	if err := detachBotSessions(ctx, tx, id); err != nil {
		return d, err
	}
	if err := dismissBotQuestions(ctx, tx, opts); err != nil {
		return d, err
	}
	if err := execDeleteStatements(ctx, tx, id,
		`DELETE FROM task_sessions WHERE session_id IN `+botSessions,
		`DELETE FROM task_inputs WHERE submission_id IN `+botSubmissions,
	); err != nil {
		return d, err
	}
	d.Channels, err = q.ListBotChannels(ctx, id)
	if err != nil {
		return d, err
	}
	if err := removeBotVaultEntries(ctx, tx, d); err != nil {
		return d, err
	}
	if err := removeBotExecution(ctx, tx, id, &d); err != nil {
		return d, err
	}
	if err := removeBotRecords(ctx, tx, id); err != nil {
		return d, err
	}
	data, err := json.Marshal(d.LegacyVaultFiles)
	if err != nil {
		return d, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO bot_deletions (bot_id, legacy_vault_files, created_at)
			VALUES (?, ?, ?)`, id, string(data), now)
	return d, err
}

func jsonIDArray(ids []int64) (string, error) {
	if len(ids) == 0 {
		return "[]", nil
	}
	data, err := json.Marshal(ids)
	return string(data), err
}

// removeBotExecution removes Dex-owned execution records inside the same
// business transaction. Conversation ownership is captured first; only the
// deleted Bot's rows and its session-scoped compact receipts are removed.
func removeBotExecution(ctx context.Context, tx *sql.Tx, id string, d *DeletedBot) error {
	conversations, err := collectDeleteRows[int64](ctx, tx, `SELECT conversation_id FROM conversation_owners WHERE bot_id = ?1
	 UNION SELECT execution_id FROM sessions WHERE bot_id = ?1 AND execution_id IS NOT NULL`, id)
	if err != nil {
		return err
	}
	d.ConversationIDs = conversations
	convJSON, err := jsonIDArray(conversations)
	if err != nil {
		return err
	}
	taskIDs, err := collectDeleteRows[int64](ctx, tx,
		`SELECT id FROM exec_tasks WHERE conversation_id IN (SELECT value FROM json_each(?1))`, convJSON)
	if err != nil {
		return err
	}
	taskJSON, err := jsonIDArray(taskIDs)
	if err != nil {
		return err
	}
	docs, err := collectDeleteRows[int64](ctx, tx, `SELECT id FROM exec_documents
		WHERE (scope_kind = 'conversation' AND owner_id IN (SELECT value FROM json_each(?1)))
		OR (scope_kind = 'task' AND owner_id IN (SELECT value FROM json_each(?2)))`, convJSON, taskJSON)
	if err != nil {
		return err
	}
	prefix := fmt.Sprintf("%d:%s", len(id), id)
	receipts, err := collectDeleteRows[int64](ctx, tx, `SELECT id FROM exec_documents
		WHERE scope_kind = 'session' AND kind = 'dex.compact.receipt'
		AND substr(key_value, 1, ?) = ?`, len(prefix), prefix)
	if err != nil {
		return err
	}
	related, err := collectDeleteRows[int64](ctx, tx, `SELECT id FROM exec_entries WHERE conversation_id IN (SELECT value FROM json_each(?1))
		UNION SELECT id FROM exec_tasks WHERE conversation_id IN (SELECT value FROM json_each(?1))
		UNION SELECT id FROM exec_submissions WHERE conversation_id IN (SELECT value FROM json_each(?1))`, convJSON)
	if err != nil {
		return err
	}
	records := make(map[int64]bool)
	for _, ids := range [][]int64{conversations, taskIDs, docs, receipts, related} {
		for _, value := range ids {
			records[value] = true
		}
	}
	recordIDs := make([]int64, 0, len(records))
	for value := range records {
		recordIDs = append(recordIDs, value)
	}
	recordJSON, err := jsonIDArray(recordIDs)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM exec_record_ids WHERE id IN (SELECT value FROM json_each(?1))`, recordJSON); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM conversation_owners WHERE bot_id = ?`, id)
	return err
}

const botSessions = `(SELECT id FROM sessions WHERE bot_id = ?1)`
const botSubmissions = `(SELECT id FROM submissions WHERE session_id IN ` + botSessions + `)`

func execDeleteStatements(ctx context.Context, tx *sql.Tx, id string, statements ...string) error {
	for _, stmt := range statements {
		if _, err := tx.ExecContext(ctx, stmt, id); err != nil {
			return fmt.Errorf("delete bot data (%s): %w", stmt, err)
		}
	}
	return nil
}

func detachBotSessions(ctx context.Context, tx *sql.Tx, id string) error {
	return execDeleteStatements(ctx, tx, id,
		`UPDATE sessions SET parent_id = NULL WHERE bot_id <> ?1 AND parent_id IN `+botSessions,
		`UPDATE sessions SET forked_from = NULL WHERE bot_id <> ?1 AND forked_from IN `+botSessions,
		`UPDATE submissions SET result_child_id = NULL WHERE session_id NOT IN `+botSessions+` AND result_child_id IN `+botSessions,
		`UPDATE submissions SET parent_request_id = NULL WHERE session_id NOT IN `+botSessions+` AND parent_request_id IN `+botSubmissions,
	)
}

func dismissBotQuestions(ctx context.Context, tx *sql.Tx, opts DeleteBotOptions) error {
	_, err := tx.ExecContext(ctx, `UPDATE questions SET status = 'dismissed', settled_at = ?3
		WHERE action_bot_id = ?1 AND id <> ?2 AND status IN ('open', 'answered') AND session_id NOT IN `+botSessions,
		opts.BotID, opts.ExcludeQuestionID, opts.Now.UnixMilli())
	return err
}

func removeBotVaultEntries(ctx context.Context, tx *sql.Tx, d DeletedBot) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM vault_entries WHERE kind='credential' AND owner=''
 AND name IN (SELECT token FROM telegram_settings WHERE channel_id IN (SELECT id FROM channels WHERE platform='telegram' AND target_session_id IN `+botSessions+`))
 AND instr(name,'::vault:')>0 AND NOT EXISTS (SELECT 1 FROM telegram_manager WHERE credential_ref=vault_entries.name)`, d.BotID); err != nil {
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
		`DELETE FROM channels WHERE target_session_id IN `+botSessions,
		`DELETE FROM question_messages WHERE question_id IN (SELECT id FROM questions WHERE session_id IN `+botSessions+`)`,
		`DELETE FROM questions WHERE session_id IN `+botSessions,
		`DELETE FROM outbox_files WHERE submission_id IN `+botSubmissions,
		`DELETE FROM outbox_messages WHERE session_id IN `+botSessions+` OR source_submission_id IN `+botSubmissions,
		`DELETE FROM monitors WHERE bot_id = ?1 OR session_id IN `+botSessions+` OR source_submission_id IN `+botSubmissions+` OR root_request_id IN `+botSubmissions,
		`DELETE FROM cli_attempts WHERE submission_id IN `+botSubmissions,
		`DELETE FROM cli_bindings WHERE session_id IN `+botSessions,
		`DELETE FROM main_turn_stops WHERE session_id IN `+botSessions,
		`DELETE FROM session_actions WHERE session_id IN `+botSessions,
		`DELETE FROM telegram_queue_acknowledgements WHERE submission_id IN `+botSubmissions,
		`DELETE FROM operations WHERE bot_id = ?1 OR session_id IN `+botSessions+` OR source_request_id IN `+botSubmissions,
		`DELETE FROM dreams WHERE bot_id = ?1 OR id IN `+botSubmissions,
		`DELETE FROM submissions WHERE session_id IN `+botSessions,
		`DELETE FROM sessions WHERE bot_id = ?1`,
		`DELETE FROM vault_entries WHERE kind = 'credential' AND owner = ''
			AND name IN (SELECT 'plugin-source/' || id FROM event_subscriptions WHERE bot_id = ?1)`,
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

// RequireExecutionProfile accepts a retained storage key for scheduled work.
func RequireExecutionProfile(ctx context.Context, q *sqlc.Queries, id string) error {
	_, err := q.ActiveProfileByKey(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrBotMissing
	}
	return err
}
