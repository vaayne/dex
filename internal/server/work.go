package server

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/task"
)

func (h *handler) MarkWorkSeen(ctx context.Context, req api.MarkWorkSeenRequestObject) (api.MarkWorkSeenResponseObject, error) {
	if req.Body == nil {
		return nil, errInvalid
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
	term := strings.ToLower(strings.TrimSpace(deref(p.Q)))
	pins := map[string]bool{}
	for key := range strings.SplitSeq(deref(p.Pins), ",") {
		pins[key] = true
	}
	limit := 5
	if p.Limit != nil && *p.Limit > 0 {
		limit = *p.Limit
	}

	// Session IDs are unique in control.sqlite. Prefer the current delivery if a
	// Session also appears in the history of another Task.
	delivery := make(map[int64]int)
	for i, t := range tasks {
		if t.DeliveryID == 0 {
			continue
		}
		if _, ok := delivery[t.DeliveryID]; !ok || t.ResponsibleSessionID.Valid {
			delivery[t.DeliveryID] = i
		}
	}
	page := api.WorkPage{Pinned: []api.WorkBranch{}, Needs: []api.WorkBranch{}, Active: []api.WorkBranch{}, Recent: []api.WorkBranch{}, Unread: []api.WorkUnread{}}
	items := make([]api.WorkItem, 0, len(sessions)+len(tasks))
	add := func(item api.WorkItem, name string) {
		if term != "" {
			titles := []string{name}
			if t := item.Task; t != nil {
				titles = append(titles, t.Title, t.Key)
			}
			if s := item.Session; s != nil {
				titles = append(titles, s.Title, deref(s.TaskKey), fmt.Sprintf("Session #%d", s.Id))
			}
			if !slices.ContainsFunc(titles, func(value string) bool { return strings.Contains(strings.ToLower(value), term) }) {
				return
			}
		}
		if s := item.Session; s != nil && (s.Activity.State == api.SessionActivityStateDone || s.Activity.State == api.SessionActivityStateFailed) {
			page.Unread = append(page.Unread, api.WorkUnread{BotId: item.BotId, Id: s.Id})
		}
		items = append(items, item)
	}
	taskItem := func(index int) api.WorkItem {
		t := tasks[index]
		key := task.FormatKey(t.Number)
		return api.WorkItem{Key: key, BotId: t.AssigneeBotID, UpdatedAt: t.UpdatedAt, Task: &api.WorkTask{Key: key, Title: t.Title, Status: api.TaskStatus(t.Status), NeedsAttention: t.NeedsAttention != 0}}
	}
	joined := make([]bool, len(tasks))
	list, err := h.sessionList(ctx, "", sessions)
	if err != nil {
		return nil, err
	}
	for i := range list.Sessions {
		s := &list.Sessions[i]
		owner := deref(s.BotId)
		if s.Main || owner == "" || bot != "" && bot != owner {
			continue
		}
		item := api.WorkItem{BotId: owner, Key: fmt.Sprintf("%s:%d", owner, s.Id)}
		if index, ok := delivery[s.Id]; ok && tasks[index].AssigneeBotID == owner {
			item = taskItem(index)
			joined[index] = true
		}
		item.Session = s
		item.UpdatedAt = max(item.UpdatedAt, s.UpdatedAt)
		add(item, deref(s.BotName))
	}
	for i, t := range tasks {
		if !joined[i] {
			add(taskItem(i), t.BotName)
		}
	}
	groupWork(&page, items, pins, term != "", limit)
	return api.ListWorkSessions200JSONResponse(page), nil
}

// Build the tree after filtering. A child whose parent is outside the scope
// becomes a root. Each expanded prefix comes from one ordering, so activity
// between requests cannot duplicate a row at a page boundary.
func groupWork(page *api.WorkPage, items []api.WorkItem, pins map[string]bool, search bool, limit int) {
	byID := map[int64]bool{}
	for _, item := range items {
		if item.Session != nil {
			byID[item.Session.Id] = true
		}
	}
	children := map[int64][]api.WorkItem{}
	var roots []api.WorkItem
	for _, item := range items {
		if s := item.Session; s != nil && !search && !pins[item.Key] && s.ParentId != nil && byID[*s.ParentId] {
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
		branch := api.WorkBranch{Root: root, Children: []api.WorkItem{}}
		var at int64
		var active, needs bool
		var visit func(api.WorkItem)
		visit = func(item api.WorkItem) {
			at = max(at, item.UpdatedAt)
			if t := item.Task; t != nil {
				needs = needs || t.Status == task.StatusInReview || t.NeedsAttention
				active = active || t.Status == task.StatusInProgress
			}
			if s := item.Session; s != nil {
				switch s.Activity.State {
				case api.SessionActivityStateIdle, api.SessionActivityStateDone, api.SessionActivityStateFailed:
					// A read or unread result stays in Recent.
				case api.SessionActivityStateAttention:
					needs = true
				case api.SessionActivityStateRunning, api.SessionActivityStateQueued, api.SessionActivityStateOffline:
					active = true
				}
				for _, child := range children[s.Id] {
					branch.Children = append(branch.Children, child)
					visit(child)
				}
			}
		}
		visit(root)
		target := &page.Recent
		switch {
		case pins[root.Key]:
			target = &page.Pinned
		case needs:
			target = &page.Needs
		case active:
			target = &page.Active
		}
		groups = append(groups, rankedBranch{branch, at, target})
	}
	slices.SortFunc(groups, func(a, b rankedBranch) int {
		return cmp.Or(cmp.Compare(b.at, a.at), cmp.Compare(a.branch.Root.Key, b.branch.Root.Key))
	})
	for _, g := range groups {
		if !search && g.target == &page.Recent && len(page.Recent) >= limit {
			page.Remaining++
			continue
		}
		*g.target = append(*g.target, g.branch)
	}
}
