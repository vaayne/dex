package engine

import (
	"cmp"
	"strings"
)

func (block acpToolContent) appendDiff(out *acpToolOutput) bool {
	if block.Patch.Text != "" {
		return out.append(block.Patch.Text, false)
	}
	if block.Path != "" {
		path := acpPrefix(block.Path, 4096)
		if block.OldText == nil && block.NewText == nil {
			return true
		}
		// Leave space for both sides of a v1 diff when a file is large.
		if block.OldText != nil && !out.append("--- "+path+" (before)\n"+acpPrefix(*block.OldText, acpToolFieldLimit/2-len(path)-32), false) {
			return false
		}
		if block.NewText != nil {
			return out.append("+++ "+path+" (after)\n"+acpPrefix(*block.NewText, acpToolFieldLimit), false)
		}
		return true
	}
	for _, change := range block.Changes {
		if change.Path == "" {
			continue
		}
		path := acpPrefix(change.Path, 4096)
		operation := acpPrefix(cmp.Or(change.Operation, "Diff"), 64)
		line := operation + ": " + path
		if change.OldPath != "" {
			from := acpPrefix(change.OldPath, 4096) + " -> " + path
			if operation == "move" || operation == "rename" {
				line = from
			} else {
				line = operation + ": " + from
			}
		}
		if !out.append(line, false) {
			return false
		}
	}
	return true
}

type acpPlan struct {
	Type    string         `json:"type"`
	ID      string         `json:"planId"`
	Path    string         `json:"path"`
	Content string         `json:"content"`
	Entries []acpPlanEntry `json:"entries"`
}

type acpPlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status"`
	Priority string `json:"priority"`
}

func (u acpNotification) planUpdate(v1 bool) (AcpToolUpdate, bool) {
	update := AcpToolUpdate{Title: "Plan", Kind: "plan", Status: "in_progress", plan: true}
	switch {
	case v1 && u.Type == "plan":
		update.ID, update.Output = "legacy", new(acpPlanChecklist(u.PlanEntries))
	case !v1 && u.Type == "plan_update":
		update.ID = u.Plan.ID
		switch u.Plan.Type {
		case "items":
			update.Output = new(acpPlanChecklist(u.Plan.Entries))
		case "markdown":
			update.Output = new(acpPrefix(u.Plan.Content, acpToolFieldLimit))
		default:
			return AcpToolUpdate{}, false
		}
		update.location = &acpToolLocation{Path: acpPrefix(u.Plan.Path, 4096)}
	case !v1 && u.Type == "plan_removed":
		update.ID, update.Status = u.PlanID, "completed"
	}
	return update, update.ID != "" && len(update.ID) <= 4096
}

func acpPlanChecklist(entries []acpPlanEntry) string {
	var out acpToolOutput
	for _, entry := range entries {
		if entry.Content == "" {
			continue
		}
		marker, status := "- [ ] ", ""
		switch entry.Status {
		case "in_progress":
			status = " (in progress)"
		case "completed":
			marker = "- [x] "
		case "cancelled":
			status = " (cancelled)"
		}
		var priority string
		switch entry.Priority {
		case "high", "low":
			priority = " (" + entry.Priority + " priority)"
		}
		text := strings.ReplaceAll(acpPrefix(entry.Content, acpToolFieldLimit), "\n", "\n  ")
		if !out.append(marker+text+status+priority, false) {
			break
		}
	}
	return out.display()
}
