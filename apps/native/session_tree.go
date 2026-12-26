package main

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/apitypes"
)

const (
	stalledIdleMs = 5 * 60 * 1000
	stalledToolMs = 30 * 60 * 1000
)

type switcherSession struct {
	apitypes.Session
	OwnerBotID string
}

type switcherNode struct {
	Session  switcherSession
	Depth    int
	Children []switcherNode
}

type switcherStatusMeta struct {
	Label    string
	Tone     string // "notice" | "accent" | "neutral" | "negative"
	Beacon   string // "" | "running" | "review" | "error" | "notice"
	Priority int
}

type switcherBranch struct {
	Root        switcherNode
	Descendants []switcherNode
	Unread      bool
	Expanded    bool
	UpdatedAt   int64
	Priority    int
}

type switcherViewOpts struct {
	Query          string
	NowMs          int64
	UnreadKeys     map[string]bool
	CurrentKey     string
	AttentionTasks map[string]string
	BotNames       map[string]string
}

type switcherViewResult struct {
	Matches []switcherNode
	Active  []switcherBranch
	Recent  []switcherBranch
}

func switcherKey(botID string, sessionID int64) string {
	return botID + ":" + strconv.FormatInt(sessionID, 10)
}

func sessionDisplayTitle(s apitypes.Session) string {
	if s.Main {
		return "Main chat"
	}
	return cmp.Or(strings.TrimSpace(s.Title), "New session")
}

func sessionOwnerBotID(s apitypes.Session, fallbackBotID string) string {
	if s.BotId != nil && *s.BotId != "" {
		return *s.BotId
	}
	return fallbackBotID
}

func isEventSession(s apitypes.Session) bool {
	return string(s.Channel) == "event"
}

func isSessionStalled(busy bool, lastActivityAt, toolStartedAt *int64, nowMs int64) bool {
	if !busy {
		return false
	}
	if toolStartedAt != nil && nowMs-*toolStartedAt > stalledToolMs {
		return true
	}
	return toolStartedAt == nil && lastActivityAt != nil && nowMs-*lastActivityAt > stalledIdleMs
}

func sessionStateOf(s apitypes.Session, nowMs int64) string {
	if s.Activity != nil && s.Activity.State != "" {
		st := string(s.Activity.State)
		if st == "running" {
			if s.Activity.StalledAt != nil && nowMs >= *s.Activity.StalledAt {
				return "stalled"
			}
			return "running"
		}
		return st
	}
	if s.Question != nil && string(s.Question.Status) == "open" {
		return "attention"
	}
	if isSessionStalled(s.Busy, s.LastActivityAt, s.ToolStartedAt, nowMs) {
		return "stalled"
	}
	if s.Busy {
		return "running"
	}
	return "idle"
}

func attentionSessionStateOf(s apitypes.BoardAttentionSession, nowMs int64) string {
	st := string(s.State)
	if st == "running" {
		if s.StalledAt != nil {
			if nowMs >= *s.StalledAt {
				return "stalled"
			}
			return "running"
		}
		if isSessionStalled(s.Busy, s.LastActivityAt, s.ToolStartedAt, nowMs) {
			return "stalled"
		}
		return "running"
	}
	if st != "" {
		return st
	}
	if s.Question != nil {
		return "attention"
	}
	if isSessionStalled(s.Busy, s.LastActivityAt, s.ToolStartedAt, nowMs) {
		return "stalled"
	}
	if s.Busy {
		return "running"
	}
	return "idle"
}

// botStatus reflects only the Bot's Main session (matching apps/web/src/lib/board-attention.ts):
// "needs" when Main asks a question, needs attention, or is stalled; "working" while Main runs
// or queues input; "" otherwise. Child sessions, Tasks, and Automations never light it.
func botStatus(botID string, att *apitypes.BoardAttention, nowMs int64) string {
	if att == nil || botID == "" {
		return ""
	}
	var working bool
	for _, s := range att.Sessions {
		if s.BotId != botID || !s.Main {
			continue
		}
		st := attentionSessionStateOf(s, nowMs)
		if s.Question != nil || st == "attention" || st == "stalled" {
			return "needs"
		}
		if st == "running" || st == "queued" {
			working = true
		}
	}
	if working {
		return "working"
	}
	return ""
}

// attentionItemsCount matches attentionItems(att, held).count in apps/web/src/lib/board-attention.ts:
// open questions + setup automations + taskAttention + held.total.
func attentionItemsCount(att *apitypes.BoardAttention, held *heldEventsResponse) int {
	count := 0
	if att != nil {
		for _, s := range att.Sessions {
			if s.Question != nil {
				count++
			}
		}
		for _, a := range att.Automations {
			if a.Setup {
				count++
			}
		}
		if att.TaskAttention != nil {
			count += len(*att.TaskAttention)
		}
	}
	if held != nil && held.Total > 0 {
		count += int(held.Total)
	}
	return count
}

func unreadSessionKeys(att *apitypes.BoardAttention) map[string]bool {
	out := make(map[string]bool)
	if att == nil {
		return out
	}
	for _, s := range att.Sessions {
		if s.State == apitypes.BoardAttentionSessionStateDone || s.State == apitypes.BoardAttentionSessionStateFailed {
			out[switcherKey(s.BotId, s.Id)] = true
		}
	}
	return out
}

func botUnreadCount(botID string, att *apitypes.BoardAttention) int {
	if att == nil || botID == "" {
		return 0
	}
	n := 0
	for _, s := range att.Sessions {
		if s.BotId != botID || s.Main {
			continue
		}
		if s.State == apitypes.BoardAttentionSessionStateDone || s.State == apitypes.BoardAttentionSessionStateFailed {
			n++
		}
	}
	return n
}

func providerErrorCount(s *apitypes.Settings) int {
	if s == nil {
		return 0
	}
	n := 0
	for _, p := range s.Providers {
		if p.Error != nil && strings.TrimSpace(*p.Error) != "" {
			n++
		}
	}
	return n
}

func switcherTaskAttentionMap(tasks []apitypes.TaskSummary, att *apitypes.BoardAttention) map[string]string {
	out := make(map[string]string)
	for _, task := range tasks {
		if task.Status == apitypes.TaskStatusInReview {
			out[task.Key] = "in_review"
		} else if task.Status == apitypes.TaskStatusInProgress && task.WorkState != nil && *task.WorkState == apitypes.TaskWorkStateNeedsAttention {
			out[task.Key] = "needs_attention"
		}
	}
	if att != nil && att.TaskAttention != nil {
		for _, item := range *att.TaskAttention {
			if _, exists := out[item.Key]; !exists {
				out[item.Key] = "needs_attention"
			}
		}
	}
	return out
}

func mergeSwitcherSessions(botOrder []string, byBot map[string][]apitypes.Session) []switcherSession {
	unique := make(map[string]switcherSession)
	for _, botID := range botOrder {
		for _, s := range byBot[botID] {
			if isEventSession(s) || s.Main {
				continue
			}
			owner := sessionOwnerBotID(s, botID)
			row := switcherSession{Session: s, OwnerBotID: owner}
			if row.ParentId != nil && (row.ParentBotId == nil || *row.ParentBotId == "") {
				parentBot := botID
				row.ParentBotId = &parentBot
			}
			key := switcherKey(owner, row.Id)
			if _, exists := unique[key]; !exists || owner == botID {
				unique[key] = row
			}
		}
	}
	out := make([]switcherSession, 0, len(unique))
	for _, row := range unique {
		out = append(out, row)
	}
	return out
}

func compareSwitcherSessions(a, b switcherSession) int {
	if a.UpdatedAt != b.UpdatedAt {
		return cmp.Compare(b.UpdatedAt, a.UpdatedAt)
	}
	if a.Id != b.Id {
		return cmp.Compare(b.Id, a.Id)
	}
	return cmp.Compare(a.OwnerBotID, b.OwnerBotID)
}

func matchesSwitcherQuery(row switcherSession, needle string, botName string) int {
	title := strings.ToLower(sessionDisplayTitle(row.Session))
	taskKey := ""
	if row.TaskKey != nil {
		taskKey = strings.ToLower(*row.TaskKey)
	}
	botLower := strings.ToLower(botName)
	if title == needle || (taskKey != "" && taskKey == needle) {
		return 3
	}
	if strings.Contains(title, needle) || (taskKey != "" && strings.Contains(taskKey, needle)) {
		return 2
	}
	if botLower != "" && strings.Contains(botLower, needle) {
		return 1
	}
	return 0
}

func switcherUnread(row switcherSession, state string, unreadKeys map[string]bool) bool {
	if state != "done" {
		return false
	}
	if unreadKeys != nil && unreadKeys[switcherKey(row.OwnerBotID, row.Id)] {
		return true
	}
	return row.Activity != nil && row.Activity.State == apitypes.SessionActivityStateDone
}

func switcherRowStatus(row switcherSession, state string, unread bool, attentionTasks map[string]string) (switcherStatusMeta, bool) {
	if state == "attention" {
		return switcherStatusMeta{Label: "Needs you", Tone: "notice", Beacon: "review", Priority: 0}, true
	}
	var taskAtt string
	if row.TaskKey != nil && attentionTasks != nil {
		taskAtt = attentionTasks[*row.TaskKey]
	}
	if taskAtt == "needs_attention" && (state == "idle" || state == "done" || state == "failed") {
		return switcherStatusMeta{Label: "Needs you", Tone: "notice", Beacon: "review", Priority: 0}, true
	}
	if state == "running" {
		return switcherStatusMeta{Label: "Running", Tone: "accent", Beacon: "running", Priority: 1}, true
	}
	if taskAtt == "in_review" && (state == "idle" || state == "done") {
		return switcherStatusMeta{Label: "In review", Tone: "notice", Beacon: "review", Priority: 1}, true
	}
	if state == "stalled" {
		return switcherStatusMeta{Label: "Stalled", Tone: "notice", Beacon: "review", Priority: 2}, true
	}
	if state == "queued" {
		return switcherStatusMeta{Label: "Queued", Tone: "neutral", Beacon: "running", Priority: 3}, true
	}
	if state == "offline" {
		return switcherStatusMeta{Label: "Offline", Tone: "neutral", Priority: 3}, true
	}
	if state == "failed" {
		return switcherStatusMeta{Label: "Failed", Tone: "negative", Beacon: "error", Priority: 4}, true
	}
	if unread {
		return switcherStatusMeta{Label: "Unread", Tone: "accent", Beacon: "notice", Priority: 5}, true
	}
	return switcherStatusMeta{}, false
}

func flattenSwitcherTree(nodes []switcherNode) []switcherNode {
	var out []switcherNode
	for _, n := range nodes {
		out = append(out, n)
		if len(n.Children) > 0 {
			out = append(out, flattenSwitcherTree(n.Children)...)
		}
	}
	return out
}

func buildSwitcherTree(rows []switcherSession, query string, botNames map[string]string) []switcherNode {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle != "" {
		type scored struct {
			row   switcherSession
			score int
		}
		var hits []scored
		for _, r := range rows {
			if sc := matchesSwitcherQuery(r, needle, botNames[r.OwnerBotID]); sc > 0 {
				hits = append(hits, scored{row: r, score: sc})
			}
		}
		slices.SortFunc(hits, func(a, b scored) int {
			if a.score != b.score {
				return cmp.Compare(b.score, a.score)
			}
			return compareSwitcherSessions(a.row, b.row)
		})
		out := make([]switcherNode, 0, len(hits))
		for _, h := range hits {
			out = append(out, switcherNode{Session: h.row, Depth: 0})
		}
		return out
	}

	ordered := slices.Clone(rows)
	slices.SortFunc(ordered, compareSwitcherSessions)

	byKey := make(map[string]switcherSession, len(ordered))
	for _, r := range ordered {
		byKey[switcherKey(r.OwnerBotID, r.Id)] = r
	}

	childrenByParent := make(map[string][]switcherSession)
	var roots []switcherSession
	for _, r := range ordered {
		key := switcherKey(r.OwnerBotID, r.Id)
		parentKey := ""
		if r.ParentId != nil {
			pBot := r.OwnerBotID
			if r.ParentBotId != nil && *r.ParentBotId != "" {
				pBot = *r.ParentBotId
			}
			parentKey = switcherKey(pBot, *r.ParentId)
		}
		if parentKey != "" && parentKey != key {
			if _, ok := byKey[parentKey]; ok {
				childrenByParent[parentKey] = append(childrenByParent[parentKey], r)
				continue
			}
		}
		roots = append(roots, r)
	}

	var place func(r switcherSession, depth int, seen map[string]bool) switcherNode
	place = func(r switcherSession, depth int, seen map[string]bool) switcherNode {
		key := switcherKey(r.OwnerBotID, r.Id)
		if seen[key] {
			return switcherNode{Session: r, Depth: depth}
		}
		nextSeen := make(map[string]bool, len(seen)+1)
		maps.Copy(nextSeen, seen)
		nextSeen[key] = true

		kids := slices.Clone(childrenByParent[key])
		slices.SortFunc(kids, compareSwitcherSessions)
		placedKids := make([]switcherNode, 0, len(kids))
		for _, k := range kids {
			placedKids = append(placedKids, place(k, depth+1, nextSeen))
		}
		return switcherNode{Session: r, Depth: depth, Children: placedKids}
	}

	slices.SortFunc(roots, compareSwitcherSessions)
	out := make([]switcherNode, 0, len(roots))
	for _, r := range roots {
		out = append(out, place(r, 0, map[string]bool{}))
	}
	return out
}

const maxSwitcherPriority = 999

func buildSwitcherView(rows []switcherSession, opts switcherViewOpts) switcherViewResult {
	tree := buildSwitcherTree(rows, opts.Query, opts.BotNames)
	if strings.TrimSpace(opts.Query) != "" {
		return switcherViewResult{Matches: tree}
	}

	var res switcherViewResult
	for _, root := range tree {
		descendants := flattenSwitcherTree(root.Children)
		subtree := make([]switcherNode, 0, 1+len(descendants))
		subtree = append(subtree, root)
		subtree = append(subtree, descendants...)

		branchUnread := false
		containsCurrent := false
		bestPriority := maxSwitcherPriority
		var latestUpdated int64

		for _, item := range subtree {
			key := switcherKey(item.Session.OwnerBotID, item.Session.Id)
			if opts.CurrentKey != "" && key == opts.CurrentKey {
				containsCurrent = true
			}
			if item.Session.UpdatedAt > latestUpdated {
				latestUpdated = item.Session.UpdatedAt
			}
			st := sessionStateOf(item.Session.Session, opts.NowMs)
			rowUnread := switcherUnread(item.Session, st, opts.UnreadKeys)
			if rowUnread {
				branchUnread = true
			}
			if meta, ok := switcherRowStatus(item.Session, st, rowUnread, opts.AttentionTasks); ok && meta.Priority < bestPriority {
				bestPriority = meta.Priority
			}
		}

		active := bestPriority < maxSwitcherPriority
		branch := switcherBranch{
			Root:        root,
			Descendants: descendants,
			Unread:      branchUnread,
			Expanded:    active || containsCurrent,
			UpdatedAt:   latestUpdated,
			Priority:    bestPriority,
		}
		if active {
			res.Active = append(res.Active, branch)
		} else {
			res.Recent = append(res.Recent, branch)
		}
	}

	slices.SortFunc(res.Active, func(a, b switcherBranch) int {
		if a.Priority != b.Priority {
			return cmp.Compare(a.Priority, b.Priority)
		}
		return cmp.Compare(b.UpdatedAt, a.UpdatedAt)
	})
	slices.SortFunc(res.Recent, func(a, b switcherBranch) int {
		return cmp.Compare(b.UpdatedAt, a.UpdatedAt)
	})

	return res
}

func formatSwitcherTime(updatedAtMs, nowMs int64) string {
	if updatedAtMs <= 0 {
		return ""
	}
	minutes := (nowMs - updatedAtMs) / 60_000
	if minutes < 1 {
		return "Now"
	}
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	if minutes < 24*60 {
		return fmt.Sprintf("%dh", minutes/60)
	}
	t := time.UnixMilli(updatedAtMs)
	yesterday := time.UnixMilli(nowMs).AddDate(0, 0, -1)
	if t.Year() == yesterday.Year() && t.YearDay() == yesterday.YearDay() {
		return "Yesterday"
	}
	return t.Format("Jan 2")
}

// switcherCycleOrder returns the ordered session IDs (0 = Main chat) for ⌘[ / ⌘] cycling.
func switcherCycleOrder(botID string, sessions []apitypes.Session, nowMs int64, unreadKeys map[string]bool, attentionTasks map[string]string) []int64 {
	order := []int64{0}
	seen := map[int64]bool{0: true}

	merged := mergeSwitcherSessions([]string{botID}, map[string][]apitypes.Session{botID: sessions})
	view := buildSwitcherView(merged, switcherViewOpts{
		NowMs:          nowMs,
		UnreadKeys:     unreadKeys,
		AttentionTasks: attentionTasks,
	})
	addBranch := func(branches []switcherBranch) {
		for _, b := range branches {
			if b.Root.Session.OwnerBotID == botID && !seen[b.Root.Session.Id] {
				seen[b.Root.Session.Id] = true
				order = append(order, b.Root.Session.Id)
			}
			for _, d := range b.Descendants {
				if d.Session.OwnerBotID == botID && !seen[d.Session.Id] {
					seen[d.Session.Id] = true
					order = append(order, d.Session.Id)
				}
			}
		}
	}
	addBranch(view.Active)
	addBranch(view.Recent)
	return order
}
