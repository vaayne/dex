package main

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/recally-io/dex/internal/artifact"
	"github.com/recally-io/dex/internal/bot"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/host/service"
	"github.com/recally-io/dex/internal/privatepath"
	"github.com/recally-io/dex/internal/vault"
)

func purgeArchivedCommand(ctx context.Context, args []string) error {
	f := flags("purge-archived-bots")
	dir := f.String("data-dir", "", "Offline workspace directory (default: configured data directory)")
	execute := f.Bool("execute", false, "Permanently purge the archived Bots after preflight")
	verify := f.Bool("verify", false, "Verify a clean workspace without writing to it")
	asJSON := f.Bool("json", false, "Print the inventory as JSON")
	if err := parse(f, args); err != nil {
		return err
	}
	if *execute && *verify {
		return fmt.Errorf("%w: specify one of --execute and --verify", errUsage)
	}
	if *dir == "" {
		m, err := service.New()
		if err != nil {
			return err
		}
		cfg, err := m.Read()
		if errors.Is(err, os.ErrNotExist) {
			cfg, err = service.Defaults()
		}
		if err != nil {
			return err
		}
		*dir = cfg.DataDir
	}
	return purgeArchivedBots(ctx, *dir, *execute, *verify, *asJSON, os.Stdout)
}

type purgeBotReport struct {
	ID              string                     `json:"id"`
	Name            string                     `json:"name"`
	At              int64                      `json:"archivedAt"`
	RunnerSandbox   string                     `json:"runnerSandbox,omitempty"`
	Rows            map[string]int             `json:"rows"`
	Files           map[string]purgeFileReport `json:"files"`
	LegacyArtifacts []string                   `json:"legacyArtifacts,omitempty"`
}

type purgeFileReport struct {
	Count int   `json:"count"`
	Bytes int64 `json:"bytes"`
}

type purgeReport struct {
	State             string           `json:"state"`
	Private           []purgeBotReport `json:"private"`
	Shared            map[string]int   `json:"shared"`
	SharedPaths       []string         `json:"sharedPaths"`
	CrossBot          map[string]int   `json:"crossBot"`
	ExternalPreserved []string         `json:"externalPreserved"`
	Warnings          []string         `json:"warnings,omitempty"`
}

func (r purgeReport) print(out io.Writer, asJSON bool) error {
	if asJSON {
		data, err := json.Marshal(r, jsontext.WithIndent("  "))
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, string(data))
		return err
	}
	_, err := fmt.Fprintf(out, "Workspace: %s\nPrivate data to remove: %+v\nShared data preserved: %v %v\nCross-Bot references to repair: %v\nExternal paths (PRESERVED): %q\nWarnings: %v\n",
		r.State, r.Private, r.Shared, r.SharedPaths, r.CrossBot, r.ExternalPreserved, r.Warnings)
	return err
}

func purgeArchivedBots(ctx context.Context, dataDir string, execute, verify, asJSON bool, out io.Writer) error {
	dataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	lock, err := openPurgeLock(root, false)
	if err != nil {
		return err
	}
	defer func() {
		if lock != nil {
			_ = lock.Close()
		}
	}()
	if _, err := root.Lstat("control.sqlite"); errors.Is(err, os.ErrNotExist) {
		if err := verifyPurge(ctx, root, nil, false); err != nil {
			return err
		}
		return (purgeReport{State: "no control database; no private data"}).print(out, asJSON)
	} else if err != nil {
		return err
	}

	read, cleanup, err := purgeSnapshot(root)
	if err != nil {
		return err
	}
	defer cleanup()
	migrated, err := checkPurgeSchema(ctx, read)
	if err != nil {
		return err
	}
	if migrated || verify {
		if err := verifyPurge(ctx, root, read, migrated); err != nil {
			return err
		}
		state := "verified clean"
		if migrated {
			state = "already migrated; verified clean"
		}
		return (purgeReport{State: state}).print(out, asJSON)
	}
	report, _, err := inspectPurge(ctx, root, read)
	if err != nil {
		return err
	}
	if !execute {
		return report.print(out, asJSON)
	}
	if lock == nil {
		lock, err = openPurgeLock(root, true)
		if err != nil {
			return err
		}
	}
	// Re-read the schema and inventory while holding the workspace lock. The first inspection
	// deliberately did not create the lock or change sidecars on an incompatible schema.
	conn, err := sql.Open("sqlite", purgeDSN(filepath.Join(dataDir, "control.sqlite"), "mode=rw&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"))
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if migrated, err := checkPurgeSchema(ctx, conn); err != nil || migrated {
		if err != nil {
			return err
		}
		return errors.New("workspace migrated while waiting for the offline lock")
	}
	report, targets, err := inspectPurge(ctx, root, conn)
	if err != nil {
		return err
	}
	if err := report.print(out, asJSON); err != nil {
		return err
	}
	if err := foreignKeysClean(ctx, conn); err != nil {
		return err
	}
	if len(targets) == 0 {
		return verifyPurge(ctx, root, conn, false)
	}
	now := time.Now()
	if err := rehearsePurge(ctx, conn, targets, now); err != nil {
		return fmt.Errorf("offline transaction rehearsal: %w", err)
	}

	arts := artifact.New(dataDir, nil)
	for _, item := range report.Private {
		if len(item.LegacyArtifacts) != 0 {
			if err := arts.UpgradeBot(item.ID); err != nil {
				return fmt.Errorf("preserve legacy Artifacts for %s: %w", item.ID, err)
			}
		}
	}
	if slices.Contains(report.Warnings, legacyVaultWarning) {
		store, err := vault.Open(ctx, conn, dataDir)
		if err != nil {
			return err
		}
		if err := store.ImportLegacy(ctx); err != nil {
			return err
		}
	}
	if err := purgeTx(ctx, conn, true, func(tx *sql.Tx) error { return db.PrepareArchivePurge(ctx, tx) }); err != nil {
		return err
	}
	for _, target := range targets {
		if err := bot.RemoveBotHome(dataDir, target.BotID); err != nil {
			return err
		}
		if err := engine.RemoveBotMemory(ctx, dataDir, target.BotID); err != nil {
			return err
		}
		if err := bot.RemoveBotLegacyVaultFiles(dataDir, target.LegacyVaultFiles); err != nil {
			return err
		}
		if err := purgeTx(ctx, conn, true, func(tx *sql.Tx) error {
			_, err := db.DeleteBotData(ctx, tx, db.DeleteBotOptions{BotID: target.BotID, Now: now, PreMigration: true})
			return err
		}); err != nil {
			return err
		}
	}
	if err := verifyPurge(ctx, root, conn, false); err != nil {
		return err
	}
	if !asJSON {
		_, err = fmt.Fprintln(out, "Purge verified. Start Dex to apply the migration.")
	}
	return err
}

func openPurgeLock(root *os.Root, create bool) (*os.File, error) {
	const name = ".dex.lock"
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) && !create {
		return nil, nil
	}
	if err == nil && !info.Mode().IsRegular() {
		return nil, errors.New("workspace lock is not a regular file")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	mode := os.O_RDONLY
	if create {
		mode = os.O_CREATE | os.O_RDWR
	}
	lock, err := root.OpenFile(name, mode|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("workspace is in use; stop Dex first: %w", err), lock.Close())
	}
	return lock, nil
}

func purgeDSN(path, query string) string {
	return (&url.URL{Scheme: "file", Path: path, RawQuery: query}).String()
}

func purgeSnapshot(root *os.Root) (_ *sql.DB, _ func(), err error) {
	dir, err := os.MkdirTemp("", "dex-purge-ro-*")
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(dir)
		}
	}()
	dest, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = dest.Close() }()
	for _, name := range []string{"control.sqlite", "control.sqlite-wal", "control.sqlite-shm"} {
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) && name != "control.sqlite" {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, nil, fmt.Errorf("%s must be a regular file", name)
		}
		if err := copyPurgeFile(root, dest, name); err != nil {
			return nil, nil, err
		}
	}
	conn, err := sql.Open("sqlite", purgeDSN(filepath.Join(dir, "control.sqlite"), "mode=ro&_pragma=foreign_keys(1)"))
	if err != nil {
		return nil, nil, err
	}
	return conn, func() { _ = conn.Close(); _ = os.RemoveAll(dir) }, nil
}

func copyPurgeFile(root, dest *os.Root, name string) error {
	in, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func checkPurgeSchema(ctx context.Context, conn *sql.DB) (bool, error) {
	versions, purge, err := db.ControlMigrationVersions()
	if err != nil {
		return false, err
	}
	if purge == 0 {
		return false, errors.New("archive-removal migration is not embedded")
	}
	rows, err := conn.QueryContext(ctx, `SELECT version_id, is_applied FROM goose_db_version ORDER BY id`)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	applied := map[int64]bool{}
	for rows.Next() {
		var ver int64
		var active bool
		if err := rows.Scan(&ver, &active); err != nil {
			return false, err
		}
		applied[ver] = active
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	for ver, active := range applied {
		if ver != 0 && active && !slices.Contains(versions, ver) {
			return false, fmt.Errorf("unknown applied migration %d; use a matching Dex version", ver)
		}
	}
	var missing []int64
	for _, v := range versions {
		if v < purge && !applied[v] {
			missing = append(missing, v)
		}
	}
	if len(missing) != 0 {
		return false, fmt.Errorf("missing migration versions %v; start Dex once to apply earlier migrations up to the offline purge guard", missing)
	}
	for _, table := range []string{"bots", "sessions", "tasks", "task_entries", "vault_entries", "acp_bindings", "plugin_sources"} {
		var exists bool
		if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE name = ? AND type = 'table')`, table).Scan(&exists); err != nil {
			return false, err
		}
		if !exists {
			return false, fmt.Errorf("workspace is missing required table %s", table)
		}
	}
	var hasColumn bool
	if err := conn.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pragma_table_info('bots') WHERE name = 'archived_at')`).Scan(&hasColumn); err != nil {
		return false, err
	}
	if hasColumn == applied[purge] {
		return false, errors.New("bot schema does not match the migration record")
	}
	return applied[purge], nil
}

type purgeReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func foreignKeysClean(ctx context.Context, conn purgeReader) error {
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		var table, parent string
		var id sql.NullInt64
		var index int
		if err := rows.Scan(&table, &id, &parent, &index); err != nil {
			return err
		}
		return fmt.Errorf("invalid foreign key in %s (parent %s)", table, parent)
	}
	return rows.Err()
}

func purgeTx(ctx context.Context, conn *sql.DB, commit bool, work func(*sql.Tx) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := work(tx); err != nil {
		return err
	}
	if commit {
		return tx.Commit()
	}
	return tx.Rollback()
}

func rehearsePurge(ctx context.Context, conn *sql.DB, targets []db.DeletedBot, now time.Time) error {
	return purgeTx(ctx, conn, false, func(tx *sql.Tx) error {
		if err := db.PrepareArchivePurge(ctx, tx); err != nil {
			return err
		}
		for _, target := range targets {
			if _, err := db.DeleteBotData(ctx, tx, db.DeleteBotOptions{BotID: target.BotID, Now: now, PreMigration: true}); err != nil {
				return err
			}
		}
		return foreignKeysClean(ctx, tx)
	})
}

const legacyVaultWarning = "legacy Vault files will be imported before removing private files"

func inspectPurge(ctx context.Context, root *os.Root, conn *sql.DB) (purgeReport, []db.DeletedBot, error) {
	r := purgeReport{State: "preflight", Shared: map[string]int{}, CrossBot: map[string]int{}, SharedPaths: []string{"memory/MEMORY.md", "other Bots' private data", "artifacts/", "vault/dex.age", "vault/credentials.age", "vault/identity.txt"}}
	var targets []db.DeletedBot
	rows, err := conn.QueryContext(ctx, `SELECT id, name, archived_at, runner_sandbox_id FROM bots WHERE archived_at IS NOT NULL ORDER BY id`)
	if err != nil {
		return r, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		item := purgeBotReport{Rows: map[string]int{}, Files: map[string]purgeFileReport{}}
		if err := rows.Scan(&item.ID, &item.Name, &item.At, &item.RunnerSandbox); err != nil {
			return r, nil, err
		}
		r.Private = append(r.Private, item)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return r, nil, err
	}
	for _, segments := range [][]string{{"agents"}, {"artifacts"}, {"memory", "agents"}, {"vault"}} {
		if err := privatepath.CheckDir(root, segments...); err != nil && !errors.Is(err, os.ErrNotExist) {
			return r, nil, err
		}
	}
	external := map[string]bool{}
	attributed := map[string]bool{}
	for i := range r.Private {
		item := &r.Private[i]
		target, err := db.InspectBotDeletion(ctx, conn, item.ID)
		if err != nil {
			return r, nil, err
		}
		targets = append(targets, target)
		for _, dir := range [][]string{{"agents", item.ID}, {"memory", "agents", item.ID}, {"agents", item.ID, "artifacts"}} {
			err := privatepath.CheckDir(root, dir...)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return r, nil, err
			}
			path := filepath.Join(dir...)
			counts, err := inventoryTree(root, path)
			if err != nil {
				return r, nil, err
			}
			item.Files[path] = counts
			if len(dir) == 3 && dir[0] == "agents" {
				entries, err := fs.ReadDir(root.FS(), path)
				if err != nil {
					return r, nil, err
				}
				for _, e := range entries {
					if !e.Type().IsRegular() {
						return r, nil, fmt.Errorf("unrecognized legacy Artifact at %s/%s", path, e.Name())
					}
					item.LegacyArtifacts = append(item.LegacyArtifacts, e.Name())
				}
			}
		}
		for _, name := range target.LegacyVaultFiles {
			attributed[name] = true
			path := filepath.Join("vault", name)
			if info, err := root.Lstat(path); err == nil {
				if !info.Mode().IsRegular() {
					return r, nil, fmt.Errorf("unsafe Vault entry %s", path)
				}
				item.Files[path] = purgeFileReport{Count: 1, Bytes: info.Size()}
			} else if !errors.Is(err, os.ErrNotExist) {
				return r, nil, err
			}
		}
		if err := inventoryPurgeRows(ctx, conn, item, &r, external, target); err != nil {
			return r, nil, err
		}
	}
	for path := range external {
		r.ExternalPreserved = append(r.ExternalPreserved, path)
	}
	slices.Sort(r.ExternalPreserved)
	shared := map[string]string{
		"active Bots":                            `SELECT count(*) FROM bots WHERE archived_at IS NULL`,
		"preserved previously archived Sessions": `SELECT count(*) FROM sessions c JOIN bots b ON b.id=c.bot_id WHERE b.archived_at IS NULL AND c.archived_at IS NOT NULL`,
		"providers":                              `SELECT count(*) FROM providers`, "runners": `SELECT count(*) FROM runners`, "plugins": `SELECT count(*) FROM plugins`, "events": `SELECT count(*) FROM events`,
		"shared Vault entries": `SELECT count(*) FROM vault_entries WHERE kind IN ('dex','credential') AND name NOT IN (SELECT t.token FROM telegram_settings t JOIN bots b ON b.id=t.bot_id WHERE b.archived_at IS NOT NULL AND instr(t.token,'::vault:') > 0)`,
	}
	for name, query := range shared {
		var n int
		if err := conn.QueryRowContext(ctx, query).Scan(&n); err != nil {
			return r, nil, err
		}
		r.Shared[name] = n
	}
	files, err := fs.ReadDir(root.FS(), "vault")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return r, nil, err
	}
	var rev int
	if err := conn.QueryRowContext(ctx, `SELECT rev FROM vault_revision WHERE id=1`).Scan(&rev); err != nil {
		return r, nil, err
	}
	haveAge := false
	for _, file := range files {
		name := file.Name()
		if name == "identity.txt" || strings.HasSuffix(name, ".age") {
			if !file.Type().IsRegular() {
				return r, nil, fmt.Errorf("unsafe Vault entry %q", name)
			}
		}
		if strings.HasSuffix(name, ".age") {
			haveAge = true
		}
		if strings.HasPrefix(name, "mcp-") && strings.HasSuffix(name, ".age") && !attributed[name] {
			r.Warnings = append(r.Warnings, "unattributed MCP Vault file preserved: "+name)
		}
	}
	if rev == 0 && haveAge {
		r.Warnings = append(r.Warnings, legacyVaultWarning)
	}
	if len(targets) != 0 {
		if _, err := purgeGitStatus(ctx, root); err != nil {
			return r, nil, err
		}
	}
	return r, targets, nil
}

func inventoryTree(root *os.Root, path string) (purgeFileReport, error) {
	var result purgeFileReport
	err := fs.WalkDir(root.FS(), path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		result.Count++
		result.Bytes += info.Size()
		return nil
	})
	return result, err
}

func inventoryPurgeRows(ctx context.Context, conn *sql.DB, item *purgeBotReport, report *purgeReport, external map[string]bool, target db.DeletedBot) error {
	const sessions = `(SELECT id FROM sessions WHERE bot_id=?1)`
	const tasks = `(SELECT id FROM tasks WHERE assignee_bot_id=?1)`
	private := map[string]string{ //nolint:gosec // Constant SQL counts credential rows; it does not contain credential values.
		"sessions": `SELECT count(*) FROM sessions WHERE bot_id=?1`, "submissions": `SELECT count(*) FROM submissions WHERE session_id IN ` + sessions,
		"tasks": `SELECT count(*) FROM tasks WHERE assignee_bot_id=?1`, "Automations": `SELECT count(*) FROM automations WHERE bot_id=?1`,
		"Automation runs": `SELECT count(*) FROM automation_runs WHERE automation_id IN (SELECT id FROM automations WHERE bot_id=?1)`,
		"dreams":          `SELECT count(*) FROM dreams WHERE bot_id=?1`, "MCP Servers": `SELECT count(*) FROM mcp_servers WHERE bot_id=?1`,
		"Bot Vault entries":            `SELECT count(*) FROM vault_entries WHERE kind='agent' AND owner=?1`,
		"managed Telegram credentials": `SELECT count(*) FROM vault_entries WHERE kind='credential' AND owner='' AND name IN (SELECT token FROM telegram_settings WHERE bot_id=?1 AND instr(token,'::vault:') > 0)`,
		"configured channels":          `SELECT (SELECT count(*) FROM telegram_settings WHERE bot_id=?1)+(SELECT count(*) FROM feishu_settings WHERE bot_id=?1)+(SELECT count(*) FROM wechat_settings WHERE bot_id=?1)`,
		"Bot plugins":                  `SELECT count(*) FROM bot_plugins WHERE bot_id=?1`,
		"stale background processes":   `SELECT count(*) FROM background_commands WHERE session_id IN ` + sessions + ` AND state IN ('starting','running','unknown')`,
		"stale external runs":          `SELECT count(*) FROM task_external_runs WHERE state='running' AND (bot_id=?1 OR task_id IN ` + tasks + `)`,
	}
	for name, query := range private {
		var n int
		if err := conn.QueryRowContext(ctx, query, item.ID).Scan(&n); err != nil {
			return err
		}
		item.Rows[name] = n
	}
	for _, file := range target.LegacyVaultFiles[1:] {
		var n int
		key := strings.TrimSuffix(strings.TrimPrefix(file, "mcp-"), ".age")
		if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM vault_entries WHERE kind='mcp' AND owner='' AND name=?`, key).Scan(&n); err != nil {
			return err
		}
		item.Rows["MCP grants"] += n
	}
	if item.Rows["stale background processes"] != 0 || item.Rows["stale external runs"] != 0 || item.RunnerSandbox != "" {
		report.Warnings = append(report.Warnings, "Bot "+item.ID+": no sandbox or process will be contacted or signaled; scoped external run tokens are removed")
	}
	cross := map[string]string{
		"child or fork Sessions": `SELECT count(*) FROM sessions WHERE bot_id<>?1 AND (parent_id IN ` + sessions + ` OR forked_from IN ` + sessions + `)`,
		"submissions":            `SELECT count(*) FROM submissions WHERE session_id NOT IN ` + sessions + ` AND (result_child_id IN ` + sessions + ` OR parent_request_id IN (SELECT id FROM submissions WHERE session_id IN ` + sessions + `))`,
		"Tasks":                  `SELECT count(*) FROM tasks WHERE assignee_bot_id<>?1 AND (reviewer_kind='bot' AND reviewer_id=?1 OR parent_task_id IN ` + tasks + ` OR authorized_by_root_id IN ` + tasks + `)`,
		"Task dependencies":      `SELECT count(*) FROM task_dependencies WHERE task_id IN ` + tasks + ` OR depends_on_task_id IN ` + tasks,
		"Task Sessions":          `SELECT count(*) FROM task_sessions WHERE bot_id=?1 AND task_id NOT IN ` + tasks,
		"Task external runs":     `SELECT count(*) FROM task_external_runs WHERE bot_id=?1 AND task_id NOT IN ` + tasks,
		"Plugin Sources":         `SELECT count(*) FROM plugin_sources WHERE task_bot_id=?1`,
		"questions":              `SELECT count(*) FROM questions WHERE action_bot_id=?1 AND status IN ('open','answered') AND session_id NOT IN ` + sessions,
	}
	for name, query := range cross {
		var n int
		if err := conn.QueryRowContext(ctx, query, item.ID).Scan(&n); err != nil {
			return err
		}
		report.CrossBot[name] += n
	}
	rows, err := conn.QueryContext(ctx, `SELECT cwd FROM sessions WHERE bot_id=?1 AND cwd<>'' UNION SELECT cwd FROM automations WHERE bot_id=?1 AND cwd<>''
 UNION SELECT workspace_path FROM task_external_runs WHERE workspace_path<>'' AND (bot_id=?1 OR task_id IN `+tasks+`)`, item.ID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			return err
		}
		external[path] = true
	}
	return rows.Err()
}

func verifyPurge(ctx context.Context, root *os.Root, conn *sql.DB, migrated bool) error {
	bots := map[string]bool{}
	if conn != nil {
		if err := foreignKeysClean(ctx, conn); err != nil {
			return err
		}
		if !migrated {
			var count int
			if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM bots WHERE archived_at IS NOT NULL`).Scan(&count); err != nil {
				return err
			}
			if count != 0 {
				return fmt.Errorf("%d archived Bots still exist", count)
			}
		} else {
			var count int
			if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM bot_deletions`).Scan(&count); err != nil {
				return err
			}
			if count != 0 {
				return fmt.Errorf("%d pending Bot deletions remain", count)
			}
		}
		rows, err := conn.QueryContext(ctx, `SELECT id FROM bots`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			bots[id] = true
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
	}
	for _, segments := range [][]string{{"agents"}, {"memory", "agents"}, {"vault"}} {
		err := privatepath.CheckDir(root, segments...)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		dir := filepath.Join(segments...)
		entries, err := fs.ReadDir(root.FS(), dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			id := entry.Name()
			if dir == "vault" {
				agent, ok := strings.CutPrefix(id, "agent-")
				if !ok {
					continue
				}
				id, ok = strings.CutSuffix(agent, ".age")
				if !ok {
					continue
				}
			} else if !entry.IsDir() {
				return fmt.Errorf("unexpected entry %q", filepath.Join(dir, entry.Name()))
			}
			if !bots[id] {
				if conn == nil {
					return fmt.Errorf("cannot verify %q without control.sqlite", filepath.Join(dir, entry.Name()))
				}
				return fmt.Errorf("unowned private path %q", filepath.Join(dir, entry.Name()))
			}
		}
	}
	status, err := purgeGitStatus(ctx, root)
	if err != nil {
		return err
	}
	for record := range strings.SplitSeq(status, "\x00") {
		if len(record) < 4 {
			continue
		}
		name, ok := strings.CutPrefix(record[3:], "agents/")
		if !ok {
			continue
		}
		id, _, _ := strings.Cut(name, "/")
		if !bots[id] {
			return fmt.Errorf("pending Git changes for missing Bot: %q", record[3:])
		}
	}
	return nil
}

func purgeGitStatus(ctx context.Context, root *os.Root) (string, error) {
	if err := privatepath.CheckDir(root, "memory", ".git"); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("cannot verify memory Git state: %w", err)
	}
	cmd := exec.CommandContext(ctx, git, "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+os.DevNull, "status", "--porcelain=v1", "-z", "--no-renames", "--", "agents/") //nolint:gosec // git resolves on PATH; all arguments are fixed.
	cmd.Dir = filepath.Join(root.Name(), "memory")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "GIT_") })
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("cannot inspect memory Git status: %w", err)
	}
	return string(out), nil
}
