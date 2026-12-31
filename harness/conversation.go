package harness

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/vaayne/dex/harness/durable"
)

type Conversation interface {
	Usage(context.Context) (UsageState, error)
	durable.ConversationHandle
	Commit(context.Context, func(durable.Tx) (any, error), ...durable.CommitOptions) (any, error)
	Configure(context.Context, AgentChange) error
	Context(context.Context, *durable.ContextOptions) (durable.ContextView, error)
	Entries(context.Context, durable.EntryQuery, int, durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error)
	LatestHead(context.Context, *durable.EntryID) (*durable.EntryRecord, error)
	Fork(context.Context, durable.EntryID, ConversationCreateOptions) (Conversation, error)
	Watch(context.Context, *WatchOptions) (*ConversationWatch, error)
	Compact(context.Context, *CompactionInput) (durable.TaskID, error)
}

type ConversationCreateOptions struct {
	Ownership durable.ConversationOwnership
	Agent     *AgentChange
}

type conversation struct {
	h  *harness
	id durable.ConversationID
}

func (c *conversation) ID() durable.ConversationID { return c.id }

func (c *conversation) Commit(ctx context.Context, update func(durable.Tx) (any, error), options ...durable.CommitOptions) (any, error) {
	return c.h.commit(ctx, update, options...)
}

func (c *conversation) Configure(ctx context.Context, change AgentChange) error {
	_, err := c.Commit(ctx, func(tx durable.Tx) (any, error) { return nil, Configure(tx, c.id, change) })
	return err
}

func (c *conversation) Admit(tx durable.Tx, draft durable.SubmissionDraft) (durable.SubmissionID, error) {
	deps, err := c.h.preparedDependencies(c.id)
	if err != nil {
		return 0, err
	}
	settings := deps.Settings
	return admitSubmission(tx, c.id, draft, now(), QueueModes{SteeringMode: settings.SteeringMode, FollowUpMode: settings.FollowUpMode})
}

func (c *conversation) Submit(ctx context.Context, draft durable.SubmissionDraft) (durable.Submission, error) {
	if c.h.options.ReadOnly {
		return nil, &durable.ReadOnlySessionError{}
	}
	if err := c.h.PrepareConversation(ctx, c.id); err != nil {
		return nil, err
	}
	var id durable.SubmissionID
	_, err := c.Commit(ctx, func(tx durable.Tx) (any, error) {
		var err error
		id, err = c.Admit(tx, draft)
		return nil, err
	})
	if err != nil {
		return nil, err
	}
	c.h.Resume()
	return submissionHandle{h: c.h, id: id}, nil
}

func (c *conversation) Entries(ctx context.Context, query durable.EntryQuery, limit int, cursor durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error) {
	query.ConversationID = c.id
	return c.h.store.ScanEntries(ctx, query, limit, cursor)
}

func (c *conversation) LatestHead(ctx context.Context, at *durable.EntryID) (*durable.EntryRecord, error) {
	return c.h.store.FindLatestHeadMarker(ctx, c.id, at)
}

func (c *conversation) Context(ctx context.Context, options *durable.ContextOptions) (durable.ContextView, error) {
	var marker *durable.EntryRecord
	var tail durable.EntryID
	err := c.h.session.ReadView(ctx, func(durable.DocumentReader) error {
		if options != nil && options.At != nil {
			entry, err := c.h.store.VisibleEntry(ctx, c.id, *options.At)
			if err != nil {
				return err
			}
			if entry == nil {
				return fmt.Errorf("entry %d is not visible in conversation %d", *options.At, c.id)
			}
			tail = *options.At
		} else {
			page, err := c.Entries(ctx, durable.EntryQuery{Order: new(durable.ScanDescending), OmitData: true}, 1, nil)
			if err != nil || len(page.Items) == 0 {
				return err
			}
			tail = page.Items[0].ID
		}
		var err error
		marker, err = c.h.store.FindLatestHeadMarker(ctx, c.id, &tail)
		return err
	})
	if err != nil || tail == 0 {
		return durable.ContextView{}, err
	}
	return c.readContext(ctx, marker, durable.EntryQuery{MaxEntryID: &tail})
}

// Generation only needs model contributions. Pin the immutable range under
// the publication lock so later commits cannot change the head between pages.
func (c *conversation) generationContext(ctx context.Context) (durable.ContextView, error) {
	var marker *durable.EntryRecord
	var tail durable.EntryID
	var previous contextRange
	var revision uint64
	err := c.h.session.ReadView(ctx, func(durable.DocumentReader) error {
		previous, revision = c.h.contextAt(c.id)
		if previous.current {
			return nil
		}
		page, err := c.Entries(ctx, durable.EntryQuery{Order: new(durable.ScanDescending), OmitData: true}, 1, nil)
		if err != nil || len(page.Items) == 0 {
			return err
		}
		tail = page.Items[0].ID
		marker, err = c.h.store.FindLatestHeadMarker(ctx, c.id, &tail)
		return err
	})
	if err == nil && previous.current {
		return previous.view()
	}
	if err != nil || tail == 0 {
		return durable.ContextView{}, err
	}
	query := durable.EntryQuery{MaxEntryID: &tail, OmitData: true}
	if marker != nil {
		marker = new(*marker)
		marker.Data = nil
		query.MinEntryID = marker.Head
	}
	var entries []durable.EntryRecord
	if previous.tail != 0 && previous.tail <= tail && sameHead(previous.head, marker) {
		entries = previous.entries
		query.MinEntryID = new(previous.tail + 1)
	}
	if previous.tail != tail || entries == nil {
		added, err := c.contextEntries(ctx, query)
		if err != nil {
			return durable.ContextView{}, err
		}
		for i := range added {
			added[i].Data = nil
		}
		if entries == nil {
			entries = added
		} else {
			entries = append(slices.Clip(entries), added...)
		}
	}
	r := contextRange{head: marker, tail: tail, entries: entries}
	c.h.keepContext(c.id, r, revision)
	return r.view()
}

func (c *conversation) readContext(ctx context.Context, marker *durable.EntryRecord, query durable.EntryQuery) (durable.ContextView, error) {
	if marker != nil {
		query.MinEntryID = marker.Head
	}
	entries, err := c.contextEntries(ctx, query)
	if err != nil {
		return durable.ContextView{}, err
	}
	return deriveContext(marker, entries), nil
}

func (c *conversation) Fork(ctx context.Context, at durable.EntryID, options ConversationCreateOptions) (Conversation, error) {
	return c.h.createConversation(ctx, options, &durable.ConversationParent{ConversationID: c.id, At: at})
}

func (c *conversation) Compact(ctx context.Context, input *CompactionInput) (durable.TaskID, error) {
	draft := CompactionInput{Reason: durable.CompactionManual}
	if input != nil {
		draft = *input
	}
	value, err := c.Commit(ctx, func(tx durable.Tx) (any, error) {
		return CreateCompaction(tx, c.id, draft, nil)
	})
	if err != nil {
		return 0, err
	}
	id, _ := value.(durable.TaskID)
	c.h.Resume()
	return id, nil
}

func (c *conversation) Abort(ctx context.Context, options *durable.ConversationAbortOptions) (durable.ConversationAbortResult, error) {
	if c.h.options.ReadOnly {
		return durable.ConversationAbortResult{}, &durable.ReadOnlySessionError{}
	}
	background := options != nil && options.Background
	var reached []durable.TaskID
	var withdrawn []durable.WithdrawnInput
	_, err := c.h.commit(ctx, func(tx durable.Tx) (any, error) {
		reached = nil
		withdrawn = nil
		convs, liveTasks, err := c.h.walkScope(ctx, c.id, background)
		if err != nil {
			return nil, err
		}
		var toMark []durable.RawTask
		for _, task := range liveTasks {
			current, err := tx.Task(task.ID)
			if err != nil {
				return nil, err
			}
			if current == nil || current.State.Status == durable.TaskTerminal {
				continue
			}
			reached = append(reached, current.ID)
			if !current.AbortRequested || current.AbortReason != "" {
				toMark = append(toMark, withAbortMark(*current))
			}
		}
		for _, task := range toMark {
			if err := tx.SaveTask(task); err != nil {
				return nil, err
			}
		}
		for _, convID := range convs {
			items, err := withdrawInputs(tx, convID, "aborted", true)
			if err != nil {
				return nil, err
			}
			withdrawn = append(withdrawn, items...)
		}
		return nil, nil
	})
	if err != nil {
		return durable.ConversationAbortResult{}, err
	}
	c.h.cancelRunning(reached)
	c.h.Resume()
	if background {
		for _, id := range reached {
			if _, err := c.h.WaitForTask(ctx, id); err != nil {
				return durable.ConversationAbortResult{}, err
			}
		}
	}
	if err := c.WaitForIdle(ctx); err != nil {
		return durable.ConversationAbortResult{}, err
	}
	return durable.ConversationAbortResult{Withdrawn: withdrawn}, nil
}

func (c *conversation) WaitForIdle(ctx context.Context) error {
	if c.h.options.ReadOnly {
		return &durable.ReadOnlySessionError{}
	}
	c.h.Resume()
	for {
		changed := c.h.change()
		idle, err := c.h.isConversationIdle(ctx, c.id)
		if err != nil || idle {
			return err
		}
		if err := c.h.wait(ctx, changed); err != nil {
			return err
		}
	}
}

func (h *harness) cancelRunning(ids []durable.TaskID) {
	if len(ids) == 0 {
		return
	}
	h.mu.Lock()
	var cancels []context.CancelFunc
	for _, id := range ids {
		if cancel := h.running[id]; cancel != nil {
			cancels = append(cancels, cancel)
		}
	}
	h.mu.Unlock()
	for _, cancel := range cancels {
		cancel()
	}
}

func (h *harness) isConversationIdle(ctx context.Context, id durable.ConversationID) (bool, error) {
	var idle bool
	err := h.session.ReadView(ctx, func(durable.DocumentReader) error {
		liveTasks, err := h.scanLiveTasks(ctx)
		if err != nil {
			return err
		}
		if len(liveTasks) == 0 {
			idle = true
			return nil
		}
		_, reachedLive, err := h.walkScopeWithLive(ctx, id, false, liveTasks)
		if err != nil {
			return err
		}
		idle = len(reachedLive) == 0
		return nil
	})
	return idle, err
}

func (h *harness) walkScope(ctx context.Context, root durable.ConversationID, crossBackground bool) ([]durable.ConversationID, []durable.RawTask, error) {
	liveTasks, err := h.scanLiveTasks(ctx)
	if err != nil {
		return nil, nil, err
	}
	return h.walkScopeWithLive(ctx, root, crossBackground, liveTasks)
}

func (h *harness) walkScopeWithLive(ctx context.Context, root durable.ConversationID, crossBackground bool, liveTasks []durable.RawTask) ([]durable.ConversationID, []durable.RawTask, error) {
	liveByID := make(map[durable.TaskID]durable.RawTask, len(liveTasks))
	liveInConv := make(map[durable.ConversationID][]durable.RawTask)
	for _, task := range liveTasks {
		liveByID[task.ID] = task
		liveInConv[task.ConversationID] = append(liveInConv[task.ConversationID], task)
	}

	bgCache := make(map[durable.TaskID]bool)
	isTaskBackground := func(id durable.TaskID) (bool, error) {
		if bg, ok := bgCache[id]; ok {
			return bg, nil
		}
		visited := make(map[durable.TaskID]bool)
		cur := id
		for {
			if bg, ok := bgCache[cur]; ok {
				bgCache[id] = bg
				return bg, nil
			}
			if visited[cur] {
				bgCache[id] = false
				return false, nil
			}
			visited[cur] = true
			var task durable.RawTask
			if live, ok := liveByID[cur]; ok {
				task = live
			} else {
				stored, err := h.store.Task(ctx, cur)
				if err != nil {
					return false, err
				}
				if stored == nil {
					bgCache[id] = false
					return false, nil
				}
				task = *stored
			}
			if task.Background {
				bgCache[id] = true
				return true, nil
			}
			if task.Owner == nil {
				bgCache[id] = false
				return false, nil
			}
			cur = *task.Owner
		}
	}

	visitedConvs := map[durable.ConversationID]bool{root: true}
	convQueue := []durable.ConversationID{root}
	var reachedConvs []durable.ConversationID
	var reachedLive []durable.RawTask

	for len(convQueue) > 0 {
		convID := convQueue[0]
		convQueue = convQueue[1:]
		reachedConvs = append(reachedConvs, convID)
		for _, task := range liveInConv[convID] {
			if !crossBackground {
				bg, err := isTaskBackground(task.ID)
				if err != nil {
					return nil, nil, err
				}
				if bg {
					continue
				}
			}
			reachedLive = append(reachedLive, task)
		}
		ownerConvID := convID
		childConvs, err := scanAll(func(cursor durable.Cursor) (durable.Page[durable.ConversationRecord, durable.Cursor], error) {
			return h.store.ScanConversations(ctx, durable.ConversationQuery{OwnerConversationID: &ownerConvID}, 256, cursor)
		})
		if err != nil {
			return nil, nil, err
		}
		for _, childConv := range childConvs {
			if childConv.Owner == nil || visitedConvs[childConv.ID] {
				continue
			}
			if !crossBackground {
				bg, err := isTaskBackground(childConv.Owner.TaskID)
				if err != nil {
					return nil, nil, err
				}
				if bg {
					continue
				}
			}
			visitedConvs[childConv.ID] = true
			convQueue = append(convQueue, childConv.ID)
		}
	}

	slices.Sort(reachedConvs)
	slices.SortFunc(reachedLive, func(a, b durable.RawTask) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return reachedConvs, reachedLive, nil
}
