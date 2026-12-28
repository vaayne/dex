package server

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/task"
)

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
	if err = h.Sessions.MarkWorkSeen(ctx, accountID(ctx), string(selections)); err != nil {
		return nil, err
	}
	return api.MarkWorkSeen204Response{}, nil
}

type workItem struct {
	api.WorkItem
	attentionAt, activeAt, endedAt int64
	unreadAt                       int64
}

func deliveryTasks(tasks []sqlc.ListWorkTasksRow) map[int64]int {
	delivery := make(map[int64]int)
	for i, t := range tasks {
		if t.DeliveryID == 0 {
			continue
		}
		if _, ok := delivery[t.DeliveryID]; !ok || t.ResponsibleSessionID.Valid {
			delivery[t.DeliveryID] = i
		}
	}
	return delivery
}

func (h *handler) ListWorkSessions(ctx context.Context, req api.ListWorkSessionsRequestObject) (api.ListWorkSessionsResponseObject, error) {
	p := req.Params
	bot := deref(p.BotId)
	sessions, err := h.Sessions.ListWork(ctx, cmp.Or(accountID(ctx), "owner"), bot)
	if err != nil {
		return nil, err
	}
	tasks, err := h.taskRecords(ctx).WorkTasks(ctx, bot, false)
	if err != nil {
		return nil, err
	}
	board, err := h.boardAttention(ctx)
	if err != nil {
		return nil, err
	}
	term := strings.ToLower(strings.TrimSpace(deref(p.Q)))
	pins := map[string]bool{}
	for key := range strings.SplitSeq(deref(p.Pins), ",") {
		pins[key] = true
	}

	page := api.WorkPage{Pinned: []api.WorkBranch{}, Needs: []api.WorkBranch{}, Active: []api.WorkBranch{}, Recent: []api.WorkBranch{}, Unread: []api.WorkUnread{}, AttentionCount: workValue(board.AttentionCount)}
	items := make([]workItem, 0, len(sessions)+len(tasks)+len(board.Results))
	botNames := make(map[string]string)
	for _, s := range sessions {
		botNames[s.BotID] = s.BotName
	}
	add := func(item workItem) {
		if workValue(p.UnreadOnly) && item.unreadAt == 0 && !slices.ContainsFunc(workValue(item.Results), func(result api.AutomationResultSummary) bool { return !result.Read }) {
			return
		}
		if term != "" {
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
			if !slices.ContainsFunc(titles, func(value string) bool { return strings.Contains(strings.ToLower(value), term) }) {
				return
			}
		}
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
		item := workItem{Key: key, BotId: t.AssigneeBotID, Task: &api.WorkTask{
			Key: key, Title: t.Title, Status: api.TaskStatus(t.Status), NeedsAttention: t.NeedsAttention != 0,
		}, endedAt: t.CreatedAt, activeAt: t.MonitorAt}
		if t.Status == task.StatusInReview || t.NeedsAttention != 0 {
			item.attentionAt = cmp.Or(t.ReviewAt, t.CreatedAt)
		}
		taskItems[i] = item
	}
	delivery := deliveryTasks(tasks)
	for _, r := range board.Results {
		if bot != "" && bot != r.BotId {
			continue
		}
		if i, ok := byKey[deref(r.TaskKey)]; ok {
			taskItems[i] = withResult(taskItems[i], r)
		} else {
			add(withResult(workItem{Key: "run:" + r.RunId, BotId: r.BotId}, r))
		}
	}

	list, err := h.sessionList(ctx, "", sessions)
	if err != nil {
		return nil, err
	}
	for i := range list.Sessions {
		s := &list.Sessions[i]
		source := sessions[i]
		owner := source.BotID
		if owner == "" || bot != "" && bot != owner {
			continue
		}
		index, joined := delivery[s.Id]
		joined = joined && tasks[index].AssigneeBotID == owner
		// A dedicated Automation session is represented by its run. A session
		// reused for ordinary chat still has its own navigation history.
		if !joined && source.AutomationID != "" && !source.HasOwnerMessage && s.Activity.State != api.SessionActivityStateAttention {
			continue
		}
		item := workItem{BotId: owner, Key: fmt.Sprintf("%s:%d", owner, s.Id)}
		if joined {
			item = taskItems[index]
		}
		item.Session = s
		item.endedAt = max(item.endedAt, cmp.Or(source.EndedAt, source.CreatedAt))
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
		if joined {
			taskItems[index] = item
		} else {
			add(item)
		}
	}
	for i, item := range taskItems {
		status := tasks[i].Status
		if item.activeAt == 0 && status == task.StatusInProgress && item.Session == nil {
			item.activeAt = tasks[i].CreatedAt
		}
		// Inactive open Tasks are in Board planning. Their old delivery
		// transcript is still searchable through the Task detail.
		if item.attentionAt != 0 || item.activeAt != 0 || item.Results != nil || pins[item.Key] ||
			item.Session != nil && (status == task.StatusDone || status == task.StatusCancelled || term != "" || workValue(p.UnreadOnly)) {
			add(item)
		}
	}
	for _, main := range board.Sessions {
		if !main.Main || main.Question == nil || bot != "" && bot != main.BotId {
			continue
		}
		s := sessionView(session.Session{ID: main.Id, BotID: main.BotId, ChannelKey: session.MainKey, Title: "Main",
			Question: &session.Question{ID: main.Question.Id, Text: main.Question.Text, Options: main.Question.Options, Status: "open"},
		})
		s.Activity = &api.SessionActivity{State: api.SessionActivityStateAttention, Since: main.Since}
		add(workItem{Key: fmt.Sprintf("%s:%d", main.BotId, main.Id), BotId: main.BotId, Session: &s, attentionAt: cmp.Or(workValue(main.Since), int64(1))})
	}
	groupWork(&page, items, pins, term != "", cmp.Or(max(0, workValue(p.Limit)), 5))
	return api.ListWorkSessions200JSONResponse(page), nil
}

func earlier(a, b int64) int64 {
	if a == 0 || b == 0 {
		return max(a, b)
	}
	return min(a, b)
}

// Build the tree after filtering. A child whose parent is outside the scope
// becomes a root. Each expanded prefix comes from one ordering.
func groupWork(page *api.WorkPage, items []workItem, pins map[string]bool, search bool, limit int) {
	byID := map[int64]bool{}
	unread := map[string]int64{}
	for _, item := range items {
		if item.Session != nil {
			byID[item.Session.Id] = true
		}
		if item.unreadAt != 0 {
			unread[item.Key] = item.unreadAt
		}
	}
	children := map[int64][]workItem{}
	var roots []workItem
	for _, item := range items {
		if s := item.Session; item.Task == nil && s != nil && !search && !pins[item.Key] && s.ParentId != nil && byID[*s.ParentId] {
			children[*s.ParentId] = append(children[*s.ParentId], item)
		} else {
			roots = append(roots, item)
		}
	}
	type rankedBranch struct {
		branch api.WorkBranch
		at     int64
		target *[]api.WorkBranch
	}
	var groups []rankedBranch
	for _, root := range roots {
		branch := api.WorkBranch{Root: root.WorkItem, Children: []api.WorkItem{}}
		var attentionAt, activeAt, endedAt int64
		var visit func(workItem)
		visit = func(item workItem) {
			attentionAt = earlier(attentionAt, item.attentionAt)
			activeAt = max(activeAt, item.activeAt)
			endedAt = max(endedAt, item.endedAt)
			if s := item.Session; s != nil {
				for _, child := range children[s.Id] {
					branch.Children = append(branch.Children, child.WorkItem)
					visit(child)
				}
			}
		}
		visit(root)
		target, at := &page.Recent, endedAt
		switch {
		case attentionAt != 0:
			target, at = &page.Needs, attentionAt
		case pins[root.Key]:
			target, at = &page.Pinned, cmp.Or(activeAt, endedAt)
		case activeAt != 0:
			target, at = &page.Active, activeAt
		}
		branch.Root.UpdatedAt = at
		groups = append(groups, rankedBranch{branch, at, target})
	}
	slices.SortFunc(groups, func(a, b rankedBranch) int {
		if a.target == &page.Needs && b.target == &page.Needs {
			return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.branch.Root.Key, b.branch.Root.Key))
		}
		// Compare groups before applying their different time directions.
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
		return cmp.Or(cmp.Compare(rank(a.target), rank(b.target)), cmp.Compare(b.at, a.at), cmp.Compare(a.branch.Root.Key, b.branch.Root.Key))
	})
	for _, g := range groups {
		if !search && g.target == &page.Recent && len(page.Recent) >= limit {
			page.Remaining++
			continue
		}
		*g.target = append(*g.target, g.branch)
		// Descendants use the existing parent read state. Only roots can
		// contribute a Session version to MarkWorkSeen.
		if at := unread[g.branch.Root.Key]; at != 0 {
			page.Unread = append(page.Unread, api.WorkUnread{BotId: g.branch.Root.BotId, Id: g.branch.Root.Session.Id, SeenAt: at})
		}
	}
}

func workValue[T any](value *T) T {
	if value != nil {
		return *value
	}
	var zero T
	return zero
}
