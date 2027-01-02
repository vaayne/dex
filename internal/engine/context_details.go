package engine

import (
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/prompts"
)

// These are the only fields allowed across the inspection boundary. Never return
// raw messages, arbitrary section keys, tool names, descriptions or parameters.
type ContextSnapshot struct {
	ID                         string
	AfterInput                 *string
	SystemTokens, SchemaTokens int
	Sections                   []ContextSection
	Tools                      []ContextTool
}

type ContextSection struct {
	Name, Source      string
	Dynamic, Repeated bool
	Tokens            int
	Content           *string
}

type ContextTool struct {
	Name, Mode string
	Tokens     int
}

func (a *Bots) ContextSnapshots(ctx context.Context, ref Ref) ([]ContextSnapshot, error) {
	if ref.ID == 0 {
		return nil, nil
	}
	if err := a.begin(ref.BotID); err != nil {
		return nil, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return nil, err
	}
	view, err := conversation.Context(ctx, nil)
	if err != nil {
		return nil, err
	}
	return inspectSnapshots(view), nil
}

// makeRequest records a full catalog only on change, before BeforeRequest.
// Use visible contributions so Reset and compaction cannot resurrect old text.
func inspectSnapshots(view durable.ContextView) []ContextSnapshot {
	const limit = 8
	var out []ContextSnapshot
	var input *string
	var previous map[string]string
	first, count := 0, 0
	for i, e := range slices.Backward(view.Entries) {
		if e.Kind == durable.SystemEntry.Kind {
			count++
			if count == limit {
				first = i
				break
			}
		}
	}
	for i, e := range view.Entries {
		// A compaction marker can follow retained entries in transcript order.
		if view.Head != nil && e.ID <= view.Head.ID {
			continue
		}
		if isDexInputEntry(e.Kind) || e.Kind == durable.UserEntry.Kind {
			input = new(strconv.FormatInt(int64(e.ID), 10))
		}
		if i < first || e.Kind != durable.SystemEntry.Kind {
			continue
		}
		for _, message := range view.Contributions[i] {
			system, ok := message.(ai.SystemMessage)
			if !ok {
				continue
			}
			snapshot := ContextSnapshot{ID: strconv.FormatInt(int64(e.ID), 10), AfterInput: input, SystemTokens: ai.EstimateTextTokens(ai.GetSystemMessageText(system))}
			current := make(map[string]string)
			for _, s := range system.Sections {
				if s.Value == nil {
					continue
				}
				row := inspectSection(s.Name, *s.Value)
				prior, seen := previous[s.Name]
				row.Repeated = seen && prior == *s.Value
				current[s.Name] = *s.Value
				snapshot.Sections = append(snapshot.Sections, row)
			}
			previous = current
			for _, tool := range system.ToolsAdded {
				row := inspectTool(tool)
				snapshot.SchemaTokens += row.Tokens
				snapshot.Tools = append(snapshot.Tools, row)
			}
			out = append(out, snapshot)
		}
	}
	slices.Reverse(out)
	return out[:min(limit, len(out))]
}

func inspectSection(key, value string) ContextSection {
	row := ContextSection{Name: "Other section", Source: "Unverified source", Dynamic: true, Tokens: ai.EstimateTextTokens(value)}
	switch key {
	case "dex-guide":
		row.Name, row.Source, row.Dynamic = "Dex guide", "Dex built-in · read-only", false
		if value == "<dex-guide>\n"+dexGuide+"\n</dex-guide>" {
			row.Content = new(dexGuide)
		}
	case "front-desk", "coordinator", "task-delivery", "child-rules", "work-loop":
		role := map[string]struct{ name, label, body string }{
			"front-desk":    {"Main role", "Main", prompts.MainRole()},
			"coordinator":   {"Project coordinator", "Project Main", prompts.CoordinatorRole()},
			"task-delivery": {"Task delivery role", "Task delivery", prompts.DeliveryRole()},
			"work-loop":     {"Work role", "Work", prompts.WorkRole()},
			"child-rules":   {"Child role", "Child", prompts.ChildRole()},
		}[key]
		row.Name, row.Source, row.Dynamic = role.name, "Dex role prompt · "+role.label, false
		if value == "<"+key+">\n"+role.body+"\n</"+key+">" {
			row.Content = &role.body
		}
	case "instructions":
		row.Name, row.Source = "Instructions", "Bot or Project settings · Instructions and AGENTS.md"
	case "memory":
		row.Name, row.Source = "Shared memory", "Global MEMORY.md or shared SUMMARY.md"
	case "agent-memory":
		row.Name, row.Source = "Scoped memory", "Bot or Project MEMORY.md"
	case "memory-rules":
		row.Name, row.Source = "Memory scope", "Session identity · automatic"
	case "skills":
		row.Name, row.Source = "Skills", "Integrations → Skills or workspace SKILL.md"
	case "extension-guide":
		row.Name, row.Source = "Extension guide", "Integrations"
		if value == "<extension-guide>\n"+opCLIGuide+"\n</extension-guide>" {
			row.Source = "Integrations → Secrets → 1Password"
		}
	case "workdir":
		row.Name, row.Source = "Working directory", "Session or Project settings · Working directory"
	case "runner-tools":
		row.Name, row.Source = "Runner", "Session or Project settings · Runner"
	}
	return row
}

func inspectTool(t ai.ToolSchema) ContextTool {
	row := ContextTool{Name: "Other tool", Mode: "unknown", Tokens: ai.EstimateMessageTokens(ai.SystemMessage{ToolsAdded: []ai.ToolSchema{t}})}
	switch {
	case slices.Contains(eagerTools, t.Name):
		row.Name, row.Mode = t.Name, "direct"
	case strings.HasPrefix(t.Name, "mcp__"):
		row.Name, row.Mode = "MCP tool", "onDemand"
	case slices.Contains(deliveryToolNames, t.Name):
		// Delivery sessions can install these up front. The saved schema lacks this flag.
		row.Name = t.Name
	case slices.Contains([]string{"memory_search", "memory_read", "skill_list", "skill_write", "session_new", "task_list", "runner_list", "runner_read", "runner_write", "runner_bash", "runner_edit"}, t.Name):
		row.Name, row.Mode = t.Name, "onDemand"
	}
	return row
}
