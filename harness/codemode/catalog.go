package codemode

import (
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

type catalogTool struct {
	Declaration
	Schema ai.JSONObject `json:"inputSchema"`
}

type catalog struct {
	Namespaces []durable.ToolNamespace `json:"namespaces,omitempty"`
	Tools      []catalogTool           `json:"tools"`
}

func catalogOf(agent durable.Agent) catalog {
	var result catalog
	result.Namespaces = agent.DeclaredNamespaces()
	seen := map[string]bool{}
	for _, tool := range agent.Callable {
		if tool == nil || tool.Name == ToolName || seen[tool.Name] ||
			len(tool.Callers) > 0 && !slices.Contains(tool.Callers, durable.CallerTools) ||
			strings.HasPrefix(tool.Name, "__codemode_") {
			continue
		}
		seen[tool.Name] = true
		result.Tools = append(result.Tools, catalogTool{
			Name: tool.Name, JSName: ToCodemodeIdentifier(tool.Name),
			Description: tool.Description, Structured: tool.StructuredOutputSchema != nil,
			Schema: tool.Parameters,
		})
	}
	return result
}

func (c catalog) discover(name, query string) any {
	query = strings.ToLower(strings.TrimSpace(query))
	if name == "describeNamespace" {
		for _, ns := range c.Namespaces {
			if strings.EqualFold(ns.Name, query) {
				return ns
			}
		}
		return nil
	}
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

func (c catalog) pending() []string {
	var names []string
	for _, ns := range c.Namespaces {
		if ns.Pending {
			names = append(names, ns.Name)
		}
	}
	return names
}
