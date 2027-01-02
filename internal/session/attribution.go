package session

import (
	"context"
	"encoding/json/v2"
	"slices"

	"github.com/vaayne/dex/internal/db/sqlc"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// RootKind classifies the top-level grouping root of a Session.
type RootKind string

const (
	RootTask     RootKind = "task"
	RootProject  RootKind = "project"
	RootBot      RootKind = "bot"
	RootConflict RootKind = "conflict"
)

// Attribution is the single authoritative resolution of a Session's grouping root,
// validated parent link, Task association, and independent execution identity.
// Missing or conflicting references fail closed (RootConflict, EffectiveParentID=0,
// empty TaskKey) while preserving ProjectID and ExecutorBotID.
type Attribution struct {
	SessionID         int64
	RootKind          RootKind
	RootSessionID     int64
	EffectiveParentID int64
	ProjectID         string
	ExecutorBotID     string
	OwnerBotID        string
	IsProjectMain     bool
	TaskID            string
	TaskKey           string
	TaskTitle         string
	ActiveDelivery    bool
	Conflict          bool
	ConflictReason    string
}

// ResolveAttribution resolves Attribution for a single Session ID.
func (s *Service) ResolveAttribution(ctx context.Context, id int64) (Attribution, bool, error) {
	attrs, err := ResolveAttributionsIn(ctx, s.q, []int64{id})
	if err != nil {
		return Attribution{}, false, err
	}
	attr, ok := attrs[id]
	return attr, ok, nil
}

// ResolveAttributions batch-resolves Attribution for all requested Session IDs
// using two bounded SQL queries (no N+1).
func (s *Service) ResolveAttributions(ctx context.Context, ids []int64) (map[int64]Attribution, error) {
	return ResolveAttributionsIn(ctx, s.q, ids)
}

// ResolveAttributionsIn batch-resolves Attribution against any sqlc.Queries (including transactions).
func ResolveAttributionsIn(ctx context.Context, q *sqlc.Queries, ids []int64) (map[int64]Attribution, error) {
	unique := make([]int64, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		unique = append(unique, id)
	}
	out := make(map[int64]Attribution, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	slices.Sort(unique)
	rawIDs, err := json.Marshal(unique)
	if err != nil {
		return nil, err
	}
	nodeRows, err := q.ListSessionAttributionNodes(ctx, string(rawIDs))
	if err != nil {
		return nil, err
	}
	nodes := make(map[int64]sqlc.ListSessionAttributionNodesRow, len(nodeRows))
	allIDs := make([]int64, 0, len(nodeRows))
	for _, row := range nodeRows {
		nodes[row.ID] = row
		allIDs = append(allIDs, row.ID)
	}
	if len(allIDs) == 0 {
		return out, nil
	}
	slices.Sort(allIDs)
	rawAllIDs, err := json.Marshal(allIDs)
	if err != nil {
		return nil, err
	}
	linkRows, err := q.ListSessionAttributionTasks(ctx, string(rawAllIDs))
	if err != nil {
		return nil, err
	}
	linksBySession := make(map[int64][]sqlc.ListSessionAttributionTasksRow, len(allIDs))
	for _, row := range linkRows {
		if !row.SessionID.Valid {
			continue
		}
		linksBySession[row.SessionID.Int64] = append(linksBySession[row.SessionID.Int64], row)
	}

	type resolvedDirect struct {
		has      bool
		active   bool
		link     sqlc.ListSessionAttributionTasksRow
		conflict string
	}
	directCache := make(map[int64]resolvedDirect, len(nodes))
	resolveDirect := func(n sqlc.ListSessionAttributionNodesRow) resolvedDirect {
		if cached, ok := directCache[n.ID]; ok {
			return cached
		}
		links := linksBySession[n.ID]
		var res resolvedDirect
		activeTasks := map[string]struct{}{}
		for _, l := range links {
			if l.TaskProjectID != n.ProjectID {
				res = resolvedDirect{conflict: "cross_project_task_link"}
				directCache[n.ID] = res
				return res
			}
			if l.LinkKind == "responsible" && l.AssigneeBotID != n.BotID {
				res = resolvedDirect{conflict: "responsible_bot_mismatch"}
				directCache[n.ID] = res
				return res
			}
			isActive := l.Priority <= 1 && (l.TaskStatus == tasksvc.StatusInProgress || l.TaskStatus == tasksvc.StatusInReview)
			if isActive {
				activeTasks[l.TaskID] = struct{}{}
			}
			if !res.has {
				res.has = true
				res.link = l
				res.active = isActive
			} else if l.TaskID == res.link.TaskID && isActive {
				res.active = true
			}
		}
		if len(activeTasks) > 1 {
			res = resolvedDirect{conflict: "multiple_active_tasks"}
		}
		directCache[n.ID] = res
		return res
	}

	isProjectMain := func(n sqlc.ListSessionAttributionNodesRow) bool {
		return n.IsValidMain != 0 && n.BotID == "coordinator" && n.ProjectID.Valid && n.ChannelKey == "project:"+n.ProjectID.String
	}

	conflictAttr := func(n sqlc.ListSessionAttributionNodesRow, reason string) Attribution {
		return Attribution{
			SessionID:      n.ID,
			RootKind:       RootConflict,
			RootSessionID:  n.ID,
			ProjectID:      n.ProjectID.String,
			ExecutorBotID:  n.BotID,
			IsProjectMain:  isProjectMain(n),
			Conflict:       true,
			ConflictReason: reason,
		}
	}

	for _, id := range unique {
		node, ok := nodes[id]
		if !ok {
			continue
		}
		// Walk the parent chain, validating existence, acyclicity, and Project equality.
		chain := []sqlc.ListSessionAttributionNodesRow{node}
		visited := map[int64]struct{}{node.ID: {}}
		cur := node
		var parentConflict string
		for cur.ParentID.Valid {
			pid := cur.ParentID.Int64
			if pid == cur.ID {
				parentConflict = "parent_cycle"
				break
			}
			if _, seenParent := visited[pid]; seenParent {
				parentConflict = "parent_cycle"
				break
			}
			parent, exists := nodes[pid]
			if !exists {
				parentConflict = "missing_parent"
				break
			}
			if parent.ProjectID != cur.ProjectID {
				parentConflict = "cross_project_parent"
				break
			}
			visited[pid] = struct{}{}
			chain = append(chain, parent)
			cur = parent
		}
		if parentConflict != "" {
			out[id] = conflictAttr(node, parentConflict)
			continue
		}

		// Resolve Task links across self and ancestors; any direct conflict or
		// conflicting ancestor Task fails closed.
		var chosen sqlc.ListSessionAttributionTasksRow
		var hasTask, activeDelivery bool
		var taskConflict string
		for _, member := range chain {
			d := resolveDirect(member)
			if d.conflict != "" {
				taskConflict = d.conflict
				break
			}
			if !d.has {
				continue
			}
			switch {
			case !hasTask:
				chosen = d.link
				hasTask = true
				activeDelivery = d.active
			case d.link.TaskID != chosen.TaskID:
				taskConflict = "conflicting_ancestor_task"
			case d.active:
				activeDelivery = true
			}
			if taskConflict != "" {
				break
			}
		}
		if taskConflict != "" {
			out[id] = conflictAttr(node, taskConflict)
			continue
		}

		rootNode := chain[len(chain)-1]
		attr := Attribution{
			SessionID:         node.ID,
			RootSessionID:     rootNode.ID,
			EffectiveParentID: node.ParentID.Int64,
			ProjectID:         node.ProjectID.String,
			ExecutorBotID:     node.BotID,
			IsProjectMain:     isProjectMain(node),
		}
		switch {
		case hasTask:
			own := tasksvc.ResolveOwnership(chosen.TaskProjectID, chosen.OwnerBotID, chosen.AssigneeBotID)
			attr.RootKind = RootTask
			attr.OwnerBotID = own.OwnerBotID
			attr.TaskID = chosen.TaskID
			attr.TaskKey = tasksvc.FormatKey(chosen.TaskNumber)
			attr.TaskTitle = chosen.TaskTitle
			attr.ActiveDelivery = activeDelivery
		case node.ProjectID.Valid:
			attr.RootKind = RootProject
			attr.OwnerBotID = "coordinator"
		default:
			attr.RootKind = RootBot
			attr.OwnerBotID = rootNode.BotID
		}
		out[id] = attr
	}
	return out, nil
}
