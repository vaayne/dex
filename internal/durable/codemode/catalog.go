package codemode

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vaayne/dex/internal/ai"
	cm "github.com/vaayne/dex/internal/codemode"
	"github.com/vaayne/dex/internal/durable"
)

type catalogTool struct {
	cm.Declaration
	Namespace string        `json:"namespace,omitempty"`
	Schema    ai.JSONObject `json:"inputSchema"`
}

type catalog struct {
	Tools      []catalogTool           `json:"tools"`
	Namespaces []durable.ToolNamespace `json:"namespaces"`
}

func catalogOf(agent durable.Agent) catalog {
	var result catalog
	namespaces := make(map[string]durable.ToolNamespace)
	toolNamespace := make(map[string]string)
	for _, extension := range agent.Extensions {
		if extension == nil {
			continue
		}
		for _, ns := range append(slices.Clone(extension.Namespaces), extension.Namespace) {
			if ns != nil {
				namespaces[ns.Name] = *ns
			}
		}
		for _, tool := range extension.Tools {
			if tool == nil {
				continue
			}
			if _, found := toolNamespace[tool.Name]; found {
				continue
			}
			ns := tool.Namespace
			if ns == nil {
				ns = extension.Namespace
			}
			toolNamespace[tool.Name] = ""
			if ns != nil {
				toolNamespace[tool.Name] = ns.Name
				namespaces[ns.Name] = *ns
			}
		}
	}
	seen := map[string]bool{}
	for _, tool := range agent.Callable {
		if tool == nil || tool.Name == ToolName || seen[tool.Name] ||
			len(tool.Callers) > 0 && !slices.Contains(tool.Callers, durable.CallerTools) ||
			strings.HasPrefix(tool.Name, "__codemode_") {
			continue
		}
		seen[tool.Name] = true
		ns := toolNamespace[tool.Name]
		if tool.Namespace != nil {
			ns = tool.Namespace.Name
			namespaces[ns] = *tool.Namespace
		}
		result.Tools = append(result.Tools, catalogTool{
			Name: tool.Name, JSName: cm.ToCodemodeIdentifier(tool.Name),
			Description: tool.Description, Structured: tool.StructuredOutputSchema != nil,
			Namespace: ns, Schema: tool.Parameters,
		})
	}
	for _, ns := range namespaces {
		result.Namespaces = append(result.Namespaces, ns)
	}
	slices.SortFunc(result.Namespaces, func(a, b durable.ToolNamespace) int { return strings.Compare(a.Name, b.Name) })
	return result
}

func (c catalog) section(budget int) string {
	if len(c.Tools) == 0 && len(c.Namespaces) == 0 {
		return ""
	}
	var text strings.Builder
	text.WriteString("<codemode>\nCall tools with `await tools.name(args)`. Use `await api(query)` for declarations.\n")
	for _, ns := range c.Namespaces {
		fmt.Fprintf(&text, "- %s: %s\n", ns.Name, ns.Description)
	}
	for _, tool := range c.Tools {
		fmt.Fprintf(&text, "- tools.%s", tool.JSName)
		if cost := ai.EstimateTextTokens(tool.Description); cost > 0 && cost <= budget {
			fmt.Fprintf(&text, ": %s", tool.Description)
			budget -= cost
		}
		text.WriteByte('\n')
	}
	text.WriteString("</codemode>")
	return text.String()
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
		text := strings.ToLower(tool.Name + " " + tool.Namespace + " " + tool.Description)
		if strings.Contains(text, query) {
			matches = append(matches, tool)
		}
	}
	return matches
}
