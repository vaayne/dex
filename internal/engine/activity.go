package engine

import (
	"time"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/durable/harness"
)

func (a *Bots) updateActivity(ref Ref, view harness.ConversationView, observedAt int64) (bool, error) {
	var live harness.LiveState
	if doc, ok := view.Docs.Get("pi.live"); ok {
		var err error
		live, err = durable.FromJSONValue[harness.LiveState](doc)
		if err != nil {
			return false, err
		}
	}
	if live.Run == nil {
		a.mu.Lock()
		delete(a.activity, ref)
		a.mu.Unlock()
		return false, nil
	}
	current := map[string]int64{}
	a.mu.Lock()
	prior := a.activity[ref]
	if prior != nil {
		for _, slot := range live.Tools {
			if slot.Status == harness.ToolSlotRunning {
				if started, ok := prior.toolStarted[slot.CallID]; ok {
					current[slot.CallID] = started
				}
			}
		}
	}
	for _, slot := range live.Tools {
		if slot.Status == harness.ToolSlotRunning {
			if _, ok := current[slot.CallID]; !ok {
				current[slot.CallID] = observedAt
			}
		}
	}
	var running []RunningTool
	for _, slot := range live.Tools {
		if slot.Status == harness.ToolSlotRunning {
			running = append(running, RunningTool{Name: safeToolName(slot.Name), FirstObservedAt: current[slot.CallID]})
		}
	}
	a.activity[ref] = &activityRecord{lastActivityAt: observedAt, toolStarted: current, runningTools: running}
	a.mu.Unlock()
	return true, nil
}

// Tool names from extensions and unoffered calls can contain private data.
func safeToolName(name string) string {
	switch name {
	case "bash", "read", "write", "edit", "grep", "find", "ls":
		return name
	default:
		return "other"
	}
}

func activityNow() int64 { return time.Now().UnixMilli() }
