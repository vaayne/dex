package codemode

import (
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	cm "github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
)

type catalogTool struct {
	cm.Declaration
	Schema ai.JSONObject `json:"inputSchema"`
}

type catalog struct {
	Tools []catalogTool `json:"tools"`
}

func catalogOf(agent durable.Agent) catalog {
	var result catalog
	seen := map[string]bool{}
	for _, tool := range agent.Callable {
		if tool == nil || tool.Name == ToolName || seen[tool.Name] ||
			len(tool.Callers) > 0 && !slices.Contains(tool.Callers, durable.CallerTools) ||
			strings.HasPrefix(tool.Name, "__codemode_") {
			continue
		}
		seen[tool.Name] = true
		result.Tools = append(result.Tools, catalogTool{
			Name: tool.Name, JSName: cm.ToCodemodeIdentifier(tool.Name),
			Description: tool.Description, Structured: tool.StructuredOutputSchema != nil,
			Schema: tool.Parameters,
		})
	}
	return result
}

func (c catalog) discover(name, query string) any {
	query = strings.ToLower(strings.TrimSpace(query))
	var matches []catalogTool
	for _, tool := range c.Tools {
		if name == "describeTool" {
			if query == strings.ToLower(tool.Name) || query == strings.ToLower(tool.JSName) {
				return tool
			}
			continue
		}
		if strings.Contains(strings.ToLower(tool.Name+" "+tool.Description), query) {
			matches = append(matches, tool)
		}
	}
	return matches
}
