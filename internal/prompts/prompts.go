// Package prompts embeds versioned English system role prompts and built-in Bot templates.
package prompts

import (
	_ "embed"
	"slices"
	"strings"
)

var (
	//go:embed roles/main.md
	mainRole string
	//go:embed roles/coordinator.md
	coordinatorRole string
	//go:embed roles/work.md
	workRole string
	//go:embed roles/delivery.md
	deliveryRole string
	//go:embed roles/child.md
	childRole string
	//go:embed roles/memory.md
	projectMemoryRole string

	//go:embed templates/assistant.md
	assistantTemplate string
	//go:embed templates/coder.md
	coderTemplate string
	//go:embed templates/researcher.md
	researcherTemplate string
)

// BotTemplate is a versioned, built-in Bot instructions starter copied on creation or explicit apply.
type BotTemplate struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Version      int    `json:"version"`
	Summary      string `json:"summary"`
	Instructions string `json:"instructions"`
}

func MainRole() string          { return strings.TrimSpace(mainRole) }
func CoordinatorRole() string   { return strings.TrimSpace(coordinatorRole) }
func WorkRole() string          { return strings.TrimSpace(workRole) }
func DeliveryRole() string      { return strings.TrimSpace(deliveryRole) }
func ChildRole() string         { return strings.TrimSpace(childRole) }
func ProjectMemoryRole() string { return strings.TrimSpace(projectMemoryRole) }

var builtInTemplates = []BotTemplate{
	{
		ID:           "assistant",
		Name:         "Assistant",
		Version:      1,
		Summary:      "General-purpose everyday helper focused on clear results and verified follow-through.",
		Instructions: strings.TrimSpace(assistantTemplate),
	},
	{
		ID:           "coder",
		Name:         "Coder",
		Version:      1,
		Summary:      "Software engineering delivery lead with APOSD design, isolated worktree binding, and Advisor/Worker/Reviewer workflow.",
		Instructions: strings.TrimSpace(coderTemplate),
	},
	{
		ID:           "researcher",
		Name:         "Researcher",
		Version:      1,
		Summary:      "Evidence-first investigator prioritizing primary sources, competing explanations, and cited implications.",
		Instructions: strings.TrimSpace(researcherTemplate),
	},
}

// Templates returns a copy of the built-in Bot template catalog in display order.
func Templates() []BotTemplate {
	return slices.Clone(builtInTemplates)
}

// LookupTemplate finds a built-in Bot template by its exact ID.
func LookupTemplate(id string) (BotTemplate, bool) {
	for _, tpl := range builtInTemplates {
		if tpl.ID == id {
			return tpl, true
		}
	}
	return BotTemplate{}, false
}
