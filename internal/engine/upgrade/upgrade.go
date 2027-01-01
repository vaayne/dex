// Package upgrade imports split Bot databases before application startup.
package upgrade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

const controlFile = "control.sqlite"
const stateFile = "state.sqlite"

func syncPath(path string) error {
	f, err := os.Open(path) //nolint:gosec // Sync only files and directories in the locked data directory.
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func openExisting(path string) (*sql.DB, error) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=foreign_keys(1)"}
	c, err := sql.Open("sqlite", u.String())
	if err == nil {
		c.SetMaxOpenConns(1)
	}
	return c, err
}

func regular(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return false, fmt.Errorf("invalid database %s", path)
	}
	return true, nil
}

func splitFiles(root string) ([]string, error) {
	dir := filepath.Join(root, "agents")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var bots []string
	for _, entry := range entries {
		if !entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		path := filepath.Join(dir, entry.Name(), stateFile)
		exists, e := regular(path)
		if e != nil {
			return nil, e
		}
		if exists {
			if !entry.IsDir() {
				return nil, fmt.Errorf("linked Bot directory %s", path)
			}
			bots = append(bots, entry.Name())
		} else if e = checkSidecars(path); e != nil {
			return nil, e
		}
	}
	return bots, nil
}

func checkSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(fmt.Errorf("unexpected SQLite sidecar %s", path+suffix), err)
		}
	}
	return nil
}

func checkStore(ctx context.Context, c *sql.DB) error {
	var result string
	if err := c.QueryRowContext(ctx, "pragma integrity_check").Scan(&result); err != nil {
		return err
	}
	if result != "ok" {
		return fmt.Errorf("integrity check: %s", result)
	}
	return requireSQL(ctx, c, "not exists(select 1 from pragma_foreign_key_check)")
}

func requireSQL(ctx context.Context, c *sql.DB, condition string, args ...any) error {
	var ok bool
	if err := c.QueryRowContext(ctx, "select coalesce(("+condition+"),0)", args...).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("inconsistent storage: %s", condition)
	}
	return nil
}

// VACUUM INTO includes committed WAL frames. Close the last writer and require
// a clean main file before replacing it, so no old WAL can follow the rename.
func snapshot(ctx context.Context, src, dst string) (err error) {
	c, err := openExisting(src)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.Close()) }()
	if err = checkStore(ctx, c); err != nil {
		return err
	}
	if _, err = c.ExecContext(ctx, "VACUUM INTO ?", dst); err != nil {
		return err
	}
	if err = os.Chmod(dst, 0600); err != nil {
		return err
	}
	if err = syncPath(dst); err != nil {
		return err
	}
	return syncPath(filepath.Dir(dst))
}

type layout struct {
	unified, channels bool
}

func inspectLayout(ctx context.Context, path string) (layout, error) {
	c, err := openExisting(path)
	if err != nil {
		return layout{}, err
	}
	defer c.Close()
	var state layout
	var tables int
	if err = c.QueryRowContext(ctx, "select count(*) from sqlite_schema where type='table' and (name glob 'exec_*' or name glob 'durable_*')").Scan(&tables); err != nil {
		return layout{}, err
	}
	if err = c.QueryRowContext(ctx, "select exists(select 1 from goose_db_version where version_id=20261231100000 and is_applied), exists(select 1 from goose_db_version where version_id=20261230162636 and is_applied)").Scan(&state.unified, &state.channels); err != nil {
		return layout{}, err
	}
	if state.unified {
		if tables != 9 {
			return layout{}, errors.New("incomplete unified schema")
		}
		return state, requireSQL(ctx, c, "(select version from durable_schema where singleton=1) in (4,5) and exists(select 1 from durable_metadata where singleton=1)")
	}
	if tables != 0 {
		return layout{}, errors.New("unexpected partial execution migration")
	}
	return state, nil
}

// Storage runs only under the data directory lock. Until the single
// rename, every original database is authoritative. After it, the Goose row
// and durable schema identify the committed database even after a crash.
func Storage(ctx context.Context, root string) error {
	control := filepath.Join(root, controlFile)
	pending := filepath.Join(root, ".execution-upgrade")
	exists, err := regular(control)
	if err != nil {
		return err
	}
	var state layout
	if exists {
		state, err = inspectLayout(ctx, control)
		if err != nil {
			return err
		}
	} else if err = checkSidecars(control); err != nil {
		return err
	}
	if name, e := os.Readlink(pending); e == nil {
		if !exists || filepath.Base(name) != name || !strings.HasPrefix(name, "execution-backup-") {
			return errors.New("invalid execution upgrade marker")
		}
		if state.unified {
			if err = archiveStates(root, filepath.Join(root, name)); err != nil {
				return err
			}
		}
		if err = os.Remove(pending); err != nil {
			return err
		}
		if err = syncPath(root); err != nil {
			return err
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	bots, err := splitFiles(root)
	if err != nil {
		return err
	}
	if !exists || state.unified {
		if len(bots) > 0 {
			if !exists {
				return errors.New("missing control.sqlite for legacy execution databases")
			}
			return errors.New("unexpected legacy state.sqlite after migration")
		}
		if !exists || state.channels {
			return nil
		}
	}
	backup, err := os.MkdirTemp(root, "execution-backup-")
	if err != nil {
		return err
	}
	if err = prepareUpgrade(ctx, root, backup, bots, state.unified); err != nil {
		return discardCandidate(root, backup, fmt.Errorf("prepare %s: %w", backup, err))
	}
	if err = installCandidate(root, backup); err != nil {
		return err
	}
	if err = syncPath(root); err != nil {
		return err
	}
	if err = archiveStates(root, backup); err != nil {
		return err
	}
	return clearMarker(root, backup)
}

func discardCandidate(root, backup string, cause error) error {
	return errors.Join(cause, os.RemoveAll(backup), syncPath(root))
}

// The data directory lock excludes other Dex writers. Only remove the link
// if it still names the unique directory created by this attempt.
func clearMarker(root, backup string) error {
	pending := filepath.Join(root, ".execution-upgrade")
	name, err := os.Readlink(pending)
	if err != nil {
		return err
	}
	if name != filepath.Base(backup) {
		return errors.New("execution upgrade marker changed")
	}
	if err = os.Remove(pending); err != nil {
		return err
	}
	return syncPath(root)
}

func installCandidate(root, backup string) error {
	candidate := filepath.Join(backup, "candidate")
	if err := os.Symlink(filepath.Base(backup), filepath.Join(root, ".execution-upgrade")); err != nil {
		return discardCandidate(root, backup, err)
	}
	err := syncPath(root)
	if err == nil {
		err = os.Rename(candidate, filepath.Join(root, controlFile))
	}
	if err == nil {
		return nil
	}
	// An I/O error can leave the outcome of rename uncertain. Keep recovery
	// state unless the candidate still exists and the marker is ours.
	if exists, e := regular(candidate); e != nil || !exists {
		return errors.Join(err, e)
	}
	if e := clearMarker(root, backup); e != nil {
		return errors.Join(err, e)
	}
	return discardCandidate(root, backup, err)
}

func archiveStates(root, backup string) error {
	bots, err := splitFiles(backup)
	if err != nil {
		return err
	}
	for _, bot := range bots {
		src := filepath.Join(root, "agents", bot, stateFile)
		dst := filepath.Join(backup, "agents", bot, "original")
		if ok, e := regular(dst); e != nil {
			return e
		} else if ok {
			continue
		}
		if err = checkSidecars(src); err != nil {
			return err
		}
		if err = os.Rename(src, dst); err != nil {
			return err
		}
		if err = syncPath(filepath.Dir(dst)); err != nil {
			return err
		}
		if err = syncPath(filepath.Dir(src)); err != nil {
			return err
		}
	}
	return nil
}

func prepareUpgrade(ctx context.Context, root, backup string, bots []string, unified bool) error {
	control := filepath.Join(root, controlFile)
	saved := filepath.Join(backup, controlFile)
	if err := snapshot(ctx, control, saved); err != nil {
		return err
	}
	if err := checkSidecars(control); err != nil {
		return err
	}
	for _, bot := range bots {
		rel := filepath.Join("agents", bot, stateFile)
		dst := filepath.Join(backup, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
			return err
		}
		if err := snapshot(ctx, filepath.Join(root, rel), dst); err != nil {
			return fmt.Errorf("%s: %w", bot, err)
		}
		if err := checkSidecars(filepath.Join(root, rel)); err != nil {
			return err
		}
	}
	if len(bots) > 0 {
		if err := syncPath(filepath.Join(backup, "agents")); err != nil {
			return err
		}
	}
	candidate := filepath.Join(backup, "candidate")
	if err := snapshot(ctx, saved, candidate); err != nil {
		return err
	}
	// Already unified installations need the same snapshot and atomic replace,
	// but must never shift their execution IDs a second time.
	var imports []splitStore
	if !unified {
		c, err := openExisting(candidate)
		if err != nil {
			return err
		}
		if err = db.PrepareSplitControl(ctx, c); err == nil {
			imports, err = planImports(ctx, c, backup, bots)
		}
		if err == nil {
			err = db.PrepareUnifiedControl(ctx, c)
		}
		if err = errors.Join(err, c.Close()); err != nil {
			return err
		}
		if len(imports) > 0 {
			target, err := openExisting(candidate)
			if err != nil {
				return err
			}
			target.SetMaxOpenConns(1)
			for _, src := range imports {
				if err = src.merge(ctx, target); err != nil {
					err = fmt.Errorf("%s: %w", src.bot, err)
					break
				}
			}
			if err = errors.Join(err, target.Close()); err != nil {
				return err
			}
		}
	}
	target, err := db.Open(ctx, candidate)
	if err != nil {
		return err
	}
	defer target.Close()
	target.SetMaxOpenConns(1)
	missing, err := sqlc.New(target).HasMissingExecution(ctx)
	if err != nil {
		return err
	}
	if missing {
		return errors.New("missing or mismatched session execution")
	}
	if err = checkStore(ctx, target); err != nil {
		return err
	}
	if err = target.Close(); err != nil {
		return err
	}
	if err = checkSidecars(candidate); err != nil {
		return err
	}
	if err = checkSidecars(control); err != nil {
		return err
	}
	if err = syncPath(candidate); err != nil {
		return err
	}
	return syncPath(backup)
}
