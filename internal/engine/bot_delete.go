package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/vaayne/dex/harness/durable"
	storage "github.com/vaayne/dex/harness/durable/storage/sqlite"
	"github.com/vaayne/dex/internal/privatepath"
)

// DeleteLease holds the runtime slot while control commits or aborts a Bot deletion.
// A caller must resolve the lease even if Context is canceled by shutdown.
type DeleteLease struct {
	bots     *Bots
	id       string
	opening  *botOpening
	ctx      context.Context
	once     sync.Once
	closeErr error
}

func (l *DeleteLease) Context() context.Context { return l.ctx }

func (a *Bots) ReserveDelete(ctx context.Context, id string) (*DeleteLease, error) {
	if !botIDPattern.MatchString(id) || id == "default" {
		return nil, ErrInvalidInput
	}
	a.mu.Lock()
	if a.closed || a.paused || a.opening[id] != nil || a.busy[id] != 0 {
		a.mu.Unlock()
		return nil, ErrBusy
	}
	if _, deleted := a.deleted[id]; deleted {
		a.mu.Unlock()
		return nil, ErrItemNotFound
	}
	ctx, cancel := context.WithCancel(ctx)
	lease := a.reserveDeleteLocked(ctx, cancel, id)
	res := a.resources[id]
	a.mu.Unlock()
	var err error
	if res != nil {
		err = checkOpenDeleteIdle(ctx, res)
	} else {
		err = a.checkColdDeleteIdle(ctx, id)
	}
	if err != nil {
		lease.Abort()
		return nil, err
	}
	return lease, nil
}

func (a *Bots) reserveDeleteLocked(ctx context.Context, cancel context.CancelFunc, id string) *DeleteLease {
	opening := &botOpening{done: make(chan struct{}), cancel: cancel, resetting: true}
	a.opening[id] = opening
	a.trackLocked(id)
	return &DeleteLease{bots: a, id: id, opening: opening, ctx: ctx}
}

func checkOpenDeleteIdle(ctx context.Context, res *botResources) error {
	state, err := res.harness.Inspect(ctx)
	if err != nil {
		return fmt.Errorf("%w: the native queue cannot be checked", ErrBusy)
	}
	if len(state.Submissions) > 0 {
		return fmt.Errorf("%w: native input waits or runs", ErrBusy)
	}
	if len(state.Tasks) > 0 {
		return fmt.Errorf("%w: a native task runs", ErrBusy)
	}
	return ctx.Err()
}

func (a *Bots) checkColdDeleteIdle(ctx context.Context, id string) (resultErr error) {
	root, err := os.OpenRoot(a.config.DataDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := privatepath.CheckDir(root, "agents", id); errors.Is(err, os.ErrNotExist) {
		return ctx.Err()
	} else if err != nil {
		return err
	}
	path := filepath.Join(a.config.DataDir, "agents", id, "state.sqlite")
	if info, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return ctx.Err()
	} else if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("%w: the native database cannot be checked", ErrBusy)
	}
	store, err := storage.Open(ctx, path, storage.Options{})
	if err != nil {
		return fmt.Errorf("%w: check native database: %w", ErrBusy, err)
	}
	defer func() { resultErr = errors.Join(resultErr, store.Close(context.WithoutCancel(ctx))) }()
	for _, status := range []durable.TaskStatus{durable.TaskPending, durable.TaskRunning} {
		page, err := store.ScanTasks(ctx, durable.TaskQuery{Status: &status}, 1, nil)
		if err != nil || len(page.Items) != 0 {
			return fmt.Errorf("%w: a native task may run", ErrBusy)
		}
	}
	for _, status := range []durable.SubmissionStatus{durable.SubmissionQueued, durable.SubmissionPlaced} {
		page, err := store.ScanSubmissions(ctx, durable.SubmissionQuery{Status: &status}, 1, nil)
		if err != nil || len(page.Items) != 0 {
			return fmt.Errorf("%w: native input may wait or run", ErrBusy)
		}
	}
	return ctx.Err()
}

func (l *DeleteLease) finish() {
	l.bots.finishOpening(l.id, l.opening)
	l.bots.end(l.id)
}

func (l *DeleteLease) Abort() {
	l.once.Do(l.finish)
}

// CommitClose makes the Bot unreachable before closing anything. On failure, its resource stays
// unreachable but attached to the Engine so the next reconciliation can retry closing it.
func (l *DeleteLease) CommitClose(ctx context.Context) error {
	l.once.Do(func() {
		defer l.finish()
		a := l.bots
		a.mu.Lock()
		a.markDeletedLocked(l.id)
		res := a.resources[l.id]
		a.mu.Unlock()
		if res != nil {
			if err := res.harness.Close(ctx); err != nil {
				l.closeErr = err
				return
			}
			if err := res.closeExtras(ctx); err != nil {
				l.closeErr = err
				return
			}
		}
		a.mu.Lock()
		delete(a.resources, l.id)
		a.clearBotUsageCacheLocked(l.id)
		a.mu.Unlock()
	})
	return l.closeErr
}

func (a *Bots) markDeletedLocked(id string) {
	a.deleted[id] = struct{}{}
	delete(a.dirty, id)
	delete(a.refused, id)
}

// MarkDeleted installs the durable deletion marker during startup, before any Bot can open.
func (a *Bots) MarkDeleted(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.markDeletedLocked(id)
}

func (a *Bots) CloseDeletedBot(ctx context.Context, id string) error {
	a.mu.Lock()
	if a.closed || a.opening[id] != nil || a.busy[id] != 0 {
		a.mu.Unlock()
		return ErrBusy
	}
	if _, deleted := a.deleted[id]; !deleted {
		a.mu.Unlock()
		return ErrInvalidInput
	}
	ctx, cancel := context.WithCancel(ctx)
	l := a.reserveDeleteLocked(ctx, cancel, id)
	a.mu.Unlock()
	return l.CommitClose(ctx)
}
