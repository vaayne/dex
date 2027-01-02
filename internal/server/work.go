package server

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

type workReads struct {
	group workReadGroup
}

type workReadGroup struct {
	mu   sync.Mutex
	next atomic.Pointer[workRead]
}

type workRead struct {
	snapshot *workSnapshot
}

type workSnapshot struct {
	sessions      []session.Session
	boardSessions []session.Session
	tasks         []sqlc.ListWorkTasksRow
	board         *api.BoardAttention
}

func (h *handler) workSnapshot(ctx context.Context) (*workSnapshot, error) {
	g := &h.work.group
	batch := g.next.Load()
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if batch != nil && batch.snapshot != nil {
		return batch.snapshot, nil
	}
	// Only callers already waiting on the mutex can share this snapshot.
	g.next.Store(&workRead{})
	snapshot, err := h.readWorkSnapshot(ctx)
	if batch != nil && err == nil {
		batch.snapshot = snapshot
	}
	return snapshot, err
}

func (h *handler) readWorkSnapshot(ctx context.Context) (*workSnapshot, error) {
	sessions, err := h.Sessions.ListWork(ctx, "")
	if err != nil {
		return nil, err
	}
	boardSnap, err := h.boardSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	return &workSnapshot{sessions: sessions, boardSessions: boardSnap.sessions, tasks: boardSnap.tasks, board: boardSnap.attention}, nil
}

func (h *handler) MarkWorkSeen(ctx context.Context, req api.MarkWorkSeenRequestObject) (api.MarkWorkSeenResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
	}
	for _, item := range *req.Body {
		if item.SeenAt <= 0 {
			return nil, errInvalid
		}
	}
	selections, err := json.Marshal(req.Body)
	if err != nil {
		return nil, err
	}
	if err = h.Sessions.MarkWorkSeen(ctx, string(selections)); err != nil {
		return nil, err
	}
	return api.MarkWorkSeen204Response{}, nil
}

type workItem struct {
	api.WorkItem
	attentionAt, activeAt, endedAt int64
	unreadAt                       int64
	ownerBotID                     string
	parentTaskKey                  string
	isDelivery                     bool
}

type workOptions struct {
	pins       map[string]bool
	botNames   map[string]string
	term       string
	botID      string
	ownerBotID string
	projectID  string
	unreadOnly bool
	limit      int
}

func deliveryTasks(tasks []sqlc.ListWorkTasksRow) map[int64]int {
	delivery := make(map[int64]int)
	for i, t := range tasks {
		if t.DeliveryID == 0 {
			continue
		}
		// Keep the first recorded task; a later row never replaces an earlier
		// or active delivery association.
		if _, ok := delivery[t.DeliveryID]; ok {
			continue
		}
		delivery[t.DeliveryID] = i
	}
	return delivery
}

func workTaskState(t sqlc.ListWorkTasksRow) (api.TaskWorkState, int64, int64) {
	switch t.Status {
	case task.StatusInReview:
		return api.TaskWorkStateReview, cmp.Or(t.ReviewAt, t.UpdatedAt, t.CreatedAt), 0
	case task.StatusInProgress:
		switch {
		case t.RunningAt > 0 || t.MonitorAt > 0:
			return api.TaskWorkStateWorking, 0, max(t.RunningAt, t.MonitorAt)
		case t.QueuedAt > 0:
			return api.TaskWorkStateQueued, 0, t.QueuedAt
		case t.NeedsAttention != 0:
			return api.TaskWorkStateNeedsAttention, cmp.Or(t.UpdatedAt, t.CreatedAt), 0
		case t.WaitAt > 0:
			return api.TaskWorkStateWaiting, 0, t.WaitAt
		case t.QuestionAt > 0:
			return api.TaskWorkStateNeedsInput, t.QuestionAt, 0
		default:
			return api.TaskWorkStateNeedsAttention, cmp.Or(t.UpdatedAt, t.CreatedAt), 0
		}
	default:
		return "", 0, 0
	}
}

func (h *handler) ListWorkSessions(ctx context.Context, req api.ListWorkSessionsRequestObject) (api.ListWorkSessionsResponseObject, error) {
	p := req.Params
	snap, err := h.workSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	sessions, boardSessions, tasks, board := snap.sessions, snap.boardSessions, snap.tasks, snap.board
	term := strings.ToLower(strings.TrimSpace(deref(p.Q)))
	pins := map[string]bool{}
	for key := range strings.SplitSeq(deref(p.Pins), ",") {
		if key != "" {
			pins[key] = true
		}
	}

	page := api.WorkPage{Pinned: []api.WorkBranch{}, Needs: []api.WorkBranch{}, Active: []api.WorkBranch{}, Recent: []api.WorkBranch{}, Unread: []api.WorkUnread{}, AttentionCount: workValue(board.AttentionCount)}
	items := make([]workItem, 0, len(sessions)+len(tasks)+len(board.Results))
	botNames := make(map[string]string)
	for _, s := range sessions {
		botNames[s.BotID] = s.BotName
	}
	add := func(item workItem) {
		item.UpdatedAt = cmp.Or(item.attentionAt, item.activeAt, item.endedAt)
		items = append(items, item)
	}
	withResult := func(item workItem, r api.AutomationResultSummary) workItem {
		results := append(workValue(item.Results), r)
		item.Results = &results
		at := cmp.Or(workValue(r.EndedAt), r.CreatedAt)
		item.endedAt = max(item.endedAt, at)
		if r.Outcome == "failed" {
			item.attentionAt = earlier(item.attentionAt, at)
		}
		return item
	}

	byKey := make(map[string]int, len(tasks))
	taskItems := make([]workItem, len(tasks))
	for i, t := range tasks {
		key := task.FormatKey(t.Number)
		byKey[key] = i
		botNames[t.AssigneeBotID] = t.BotName
		ws, attentionAt, activeAt := workTaskState(t)
		ownerBotID := task.ResolveOwnership(t.ProjectID, t.OwnerBotID, t.AssigneeBotID).OwnerBotID
		wt := &api.WorkTask{
			ProjectId:     optional(t.ProjectID.String),
			OwnerBotId:    new(ownerBotID),
			AssigneeBotId: new(t.AssigneeBotID),
			Key:           key, Title: t.Title, Status: api.TaskStatus(t.Status), NeedsAttention: t.NeedsAttention != 0,
		}
		if ws != "" {
			wt.WorkState = &ws
		}
		if t.AttentionReason != "" {
			wt.AttentionReason = new(t.AttentionReason)
		}
		item := workItem{
			attentionAt: attentionAt,
			activeAt:    activeAt,
			endedAt:     max(t.UpdatedAt, t.CreatedAt),
		}
		item.Key, item.BotId, item.Task = key, t.AssigneeBotID, wt
		taskItems[i] = item
	}
	delivery := deliveryTasks(tasks)
	for _, r := range board.Results {
		if i, ok := byKey[deref(r.TaskKey)]; ok {
			taskItems[i] = withResult(taskItems[i], r)
		} else {
			runItem := workItem{}
			runItem.Key, runItem.BotId = "run:"+r.RunId, r.BotId
			add(withResult(runItem, r))
		}
	}
	for _, item := range taskItems {
		add(item)
	}

	list := h.sessionList(ctx, "", sessions)
	for i := range list.Sessions {
		s := &list.Sessions[i]
		source := sessions[i]
		owner := source.BotID
		if owner == "" {
			continue
		}
		parentTaskKey, isDelivery := workSessionTaskLink(source, s, delivery, tasks, byKey)
		// A dedicated Automation session is represented by its run. A session
		// reused for ordinary chat or linked to a Task still stays visible.
		if parentTaskKey == "" && source.AutomationID != "" && !source.HasOwnerMessage && s.Activity.State != api.SessionActivityStateAttention {
			continue
		}
		ownerBotID := owner
		if !source.Attribution.Conflict && source.Attribution.OwnerBotID != "" {
			ownerBotID = source.Attribution.OwnerBotID
		}
		item := workItem{
			ownerBotID:    ownerBotID,
			parentTaskKey: parentTaskKey,
			isDelivery:    isDelivery,
			endedAt:       cmp.Or(source.EndedAt, source.CreatedAt),
		}
		item.BotId, item.Key, item.Session = owner, fmt.Sprintf("%s:%d", owner, s.Id), s
		switch s.Activity.State {
		case api.SessionActivityStateAttention:
			item.attentionAt = earlier(item.attentionAt, cmp.Or(workValue(s.Activity.Since), source.CreatedAt))
		case api.SessionActivityStateRunning, api.SessionActivityStateQueued, api.SessionActivityStateOffline:
			item.activeAt = max(item.activeAt, cmp.Or(source.RunningSince, source.CreatedAt))
		case api.SessionActivityStateIdle:
		case api.SessionActivityStateDone, api.SessionActivityStateFailed:
			if source.LastSource != "automation" {
				item.unreadAt = source.EndedAt
			}
		}
		add(item)
	}
	for _, main := range board.Sessions {
		if !main.Main || main.Question == nil {
			continue
		}
		s := sessionView(session.Session{ID: main.Id, BotID: main.BotId, ChannelKey: session.MainKey, Title: "Main",
			Question: &session.Question{ID: main.Question.Id, Text: main.Question.Text, Options: main.Question.Options, Status: "open"},
		})
		s.Activity = &api.SessionActivity{State: api.SessionActivityStateAttention, Since: main.Since}
		mainItem := workItem{
			ownerBotID:  main.BotId,
			attentionAt: cmp.Or(workValue(main.Since), int64(1)),
		}
		mainItem.Key, mainItem.BotId, mainItem.Session = fmt.Sprintf("%s:%d", main.BotId, main.Id), main.BotId, &s
		add(mainItem)
	}
	for _, item := range projectMainQuestions(boardSessions) {
		add(item)
	}
	groupWork(&page, items, workOptions{
		pins:       pins,
		botNames:   botNames,
		term:       term,
		botID:      deref(p.BotId),
		ownerBotID: deref(p.OwnerBotId),
		projectID:  deref(p.ProjectId),
		unreadOnly: workValue(p.UnreadOnly),
		limit:      cmp.Or(max(0, workValue(p.Limit)), 5),
	})
	return api.ListWorkSessions200JSONResponse(page), nil
}

func earlier(a, b int64) int64 {
	if a == 0 || b == 0 {
		return max(a, b)
	}
	return min(a, b)
}

func workItemHasUnread(item workItem) bool {
	if item.unreadAt != 0 {
		return true
	}
	return slices.ContainsFunc(workValue(item.Results), func(result api.AutomationResultSummary) bool {
		return !result.Read
	})
}

func workItemMatches(item workItem, term string, botNames map[string]string) bool {
	if term == "" {
		return true
	}
	titles := []string{botNames[item.BotId]}
	if t := item.Task; t != nil {
		titles = append(titles, t.Title, t.Key)
	}
	if s := item.Session; s != nil {
		titles = append(titles, s.Title, deref(s.TaskKey), fmt.Sprintf("Session #%d", s.Id))
		if s.Question != nil {
			titles = append(titles, s.Question.Text)
		}
	}
	for _, r := range workValue(item.Results) {
		titles = append(titles, r.AutomationName, r.Summary)
	}
	return slices.ContainsFunc(titles, func(value string) bool {
		return strings.Contains(strings.ToLower(value), term)
	})
}

func workRootProjectID(item workItem) string {
	if item.Task != nil {
		return deref(item.Task.ProjectId)
	}
	if item.Session != nil {
		return deref(item.Session.ProjectId)
	}
	return ""
}

func workRootOwnerBotID(item workItem) string {
	if item.Task != nil {
		return cmp.Or(deref(item.Task.OwnerBotId), item.BotId)
	}
	return cmp.Or(item.ownerBotID, item.BotId)
}

func workRootMatchesScope(root workItem, opts workOptions) bool {
	if opts.projectID != "" {
		pid := workRootProjectID(root)
		if opts.projectID == "none" {
			if pid != "" {
				return false
			}
		} else if pid != opts.projectID {
			return false
		}
	}
	if opts.ownerBotID != "" && workRootOwnerBotID(root) != opts.ownerBotID {
		return false
	}
	if opts.botID != "" && root.BotId != opts.botID {
		return false
	}
	return true
}

func compareWorkSiblings(a, b workItem) int {
	tier := func(item workItem) int {
		switch {
		case item.attentionAt != 0:
			return 0
		case item.activeAt != 0:
			return 1
		case item.isDelivery:
			return 2
		default:
			return 3
		}
	}
	var aid, bid int64
	if a.Session != nil {
		aid = a.Session.Id
	}
	if b.Session != nil {
		bid = b.Session.Id
	}
	return cmp.Or(
		cmp.Compare(tier(a), tier(b)),
		cmp.Compare(b.UpdatedAt, a.UpdatedAt),
		cmp.Compare(bid, aid),
		cmp.Compare(a.Key, b.Key),
	)
}

// Build the full multi-level forest before filtering so cross-Bot chains stay
// intact, matching descendants keep their ancestors, and pruned siblings never
// leak into summaries or unread snapshots.
func groupWork(page *api.WorkPage, items []workItem, opts workOptions) {
	byTaskKey := map[string]bool{}
	bySessionID := map[int64]bool{}
	for _, item := range items {
		if item.Task != nil {
			byTaskKey[item.Key] = true
		}
		if item.Session != nil {
			bySessionID[item.Session.Id] = true
		}
	}
	childrenByTask := map[string][]workItem{}
	childrenBySession := map[int64][]workItem{}
	hasParent := make([]bool, len(items))
	var roots []workItem
	for i, item := range items {
		switch {
		case item.Task == nil && item.Session != nil && item.Session.ParentId != nil && *item.Session.ParentId != item.Session.Id && bySessionID[*item.Session.ParentId]:
			childrenBySession[*item.Session.ParentId] = append(childrenBySession[*item.Session.ParentId], item)
			hasParent[i] = true
		case item.Task == nil && item.parentTaskKey != "" && byTaskKey[item.parentTaskKey]:
			childrenByTask[item.parentTaskKey] = append(childrenByTask[item.parentTaskKey], item)
			hasParent[i] = true
		default:
			roots = append(roots, item)
		}
	}

	visited := make(map[string]bool, len(items))
	type keptNode struct {
		item     workItem
		children []keptNode
	}

	// Post-order prune preserves matching ancestors and keeps the full subtree
	// beneath any node that itself matches the search term.
	var collect func(item workItem, ancestorMatched bool) (keptNode, bool)
	collect = func(item workItem, ancestorMatched bool) (keptNode, bool) {
		if visited[item.Key] {
			return keptNode{}, false
		}
		visited[item.Key] = true
		selfMatched := ancestorMatched || opts.term == "" || workItemMatches(item, opts.term, opts.botNames)
		var rawChildren []workItem
		if item.Task != nil {
			rawChildren = childrenByTask[item.Key]
		} else if s := item.Session; s != nil {
			rawChildren = childrenBySession[s.Id]
		}
		var keptChildren []keptNode
		for _, child := range rawChildren {
			if node, keep := collect(child, selfMatched); keep {
				keptChildren = append(keptChildren, node)
			}
		}
		slices.SortFunc(keptChildren, func(a, b keptNode) int {
			return compareWorkSiblings(a.item, b.item)
		})
		if !selfMatched && len(keptChildren) == 0 {
			return keptNode{}, false
		}
		return keptNode{item: item, children: keptChildren}, true
	}

	type rankedBranch struct {
		branch    api.WorkBranch
		items     []workItem
		at        int64
		hasUnread bool
		target    *[]api.WorkBranch
	}
	var groups []rankedBranch
	processRoot := func(root workItem) {
		if visited[root.Key] {
			return
		}
		if !workRootMatchesScope(root, opts) {
			// Still mark reachable nodes visited so cycle recovery ignores filtered trees.
			var skip func(item workItem)
			skip = func(item workItem) {
				if visited[item.Key] {
					return
				}
				visited[item.Key] = true
				if item.Task != nil {
					for _, child := range childrenByTask[item.Key] {
						skip(child)
					}
				} else if s := item.Session; s != nil {
					for _, child := range childrenBySession[s.Id] {
						skip(child)
					}
				}
			}
			skip(root)
			return
		}
		tree, keep := collect(root, false)
		if !keep {
			return
		}
		branch := api.WorkBranch{Root: tree.item.WorkItem, Children: []api.WorkItem{}}
		collected := []workItem{tree.item}
		var attentionAt, activeAt, endedAt int64
		var flatten func(node keptNode, isRoot bool)
		flatten = func(node keptNode, isRoot bool) {
			attentionAt = earlier(attentionAt, node.item.attentionAt)
			activeAt = max(activeAt, node.item.activeAt)
			endedAt = max(endedAt, node.item.endedAt)
			if !isRoot {
				branch.Children = append(branch.Children, node.item.WorkItem)
				collected = append(collected, node.item)
			}
			for _, child := range node.children {
				flatten(child, false)
			}
		}
		flatten(tree, true)

		hasUnread := slices.ContainsFunc(collected, workItemHasUnread)
		if opts.unreadOnly && !hasUnread {
			return
		}

		target, at := &page.Recent, endedAt
		switch {
		case attentionAt != 0:
			target, at = &page.Needs, attentionAt
		case opts.pins[root.Key]:
			target, at = &page.Pinned, cmp.Or(activeAt, endedAt)
		case activeAt != 0:
			target, at = &page.Active, activeAt
		}
		branch.Root.UpdatedAt = at
		groups = append(groups, rankedBranch{branch, collected, at, hasUnread, target})
	}

	for _, root := range roots {
		processRoot(root)
	}
	// Recover any pure cycle whose nodes never had an external root.
	for i, item := range items {
		if hasParent[i] && !visited[item.Key] {
			processRoot(item)
		}
	}
	slices.SortFunc(groups, func(a, b rankedBranch) int {
		rank := func(target *[]api.WorkBranch) int {
			switch target {
			case &page.Needs:
				return 0
			case &page.Pinned:
				return 1
			case &page.Active:
				return 2
			default:
				return 3
			}
		}
		if r := cmp.Compare(rank(a.target), rank(b.target)); r != 0 {
			return r
		}
		if a.target == &page.Needs {
			return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.branch.Root.Key, b.branch.Root.Key))
		}
		return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(a.branch.Root.Key, b.branch.Root.Key))
	})
	seenUnread := map[string]bool{}
	for _, g := range groups {
		if opts.term == "" && g.target == &page.Recent && len(page.Recent) >= opts.limit {
			page.Remaining++
			continue
		}
		*g.target = append(*g.target, g.branch)
		for _, item := range g.items {
			if item.unreadAt == 0 || item.Session == nil {
				continue
			}
			uk := fmt.Sprintf("%s:%d", item.BotId, item.Session.Id)
			if seenUnread[uk] {
				continue
			}
			seenUnread[uk] = true
			page.Unread = append(page.Unread, api.WorkUnread{BotId: item.BotId, Id: item.Session.Id, SeenAt: item.unreadAt})
		}
	}
}

// workSessionTaskLink resolves the Task association from the validated Attribution.
// A conflicting root never falls back to raw parent, TaskKey, or historical delivery links.
func workSessionTaskLink(source session.Session, item *api.Session, delivery map[int64]int, tasks []sqlc.ListWorkTasksRow, byKey map[string]int) (string, bool) {
	attr := source.Attribution
	if attr.Conflict {
		item.ParentId, item.ParentBotId, item.ParentBotName = nil, nil, nil
		item.TaskKey, item.TaskTitle = nil, nil
		return "", false
	}
	if attr.TaskKey != "" {
		idx, ok := byKey[attr.TaskKey]
		if !ok {
			return "", false
		}
		return attr.TaskKey, tasks[idx].DeliveryID == item.Id
	}
	if idx, ok := delivery[item.Id]; ok && tasks[idx].AssigneeBotID == source.BotID {
		return task.FormatKey(tasks[idx].Number), true
	}
	if attr.SessionID == 0 && item.TaskKey != nil {
		if idx, ok := byKey[*item.TaskKey]; ok {
			return *item.TaskKey, tasks[idx].DeliveryID == item.Id
		}
	}
	return "", false
}

// projectMainQuestions adds open questions asked by Project Main Sessions.
// Their Work root carries the ProjectID so Project filters stay accurate.
func projectMainQuestions(sessions []session.Session) []workItem {
	items := make([]workItem, 0)
	for _, c := range sessions {
		if c.Question == nil || c.Question.Status != "open" || c.ChannelKey == session.MainKey || !c.Attribution.IsProjectMain {
			continue
		}
		s := sessionView(c)
		s.Activity = &api.SessionActivity{State: api.SessionActivityStateAttention, Since: new(c.Question.CreatedAt)}
		at := cmp.Or(c.Question.CreatedAt, c.UpdatedAt, int64(1))
		item := workItem{
			Key:         fmt.Sprintf("%s:%d", c.BotID, c.ID),
			BotId:       c.BotID,
			UpdatedAt:   at,
			Session:     &s,
			ownerBotID:  cmp.Or(c.Attribution.OwnerBotID, c.BotID),
			attentionAt: at,
			endedAt:     at,
		}
		items = append(items, item)
	}
	return items
}

func workValue[T any](value *T) T {
	if value != nil {
		return *value
	}
	var zero T
	return zero
}
