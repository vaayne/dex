// Package prompts contains the text of Dex model prompts.
package prompts

import (
	"embed"
	"slices"
	"strings"
)

//go:embed *.md
var templates embed.FS

var (
	FrontDesk               = read("front_desk")
	WorkLoop                = read("work_loop")
	Child                   = read("child")
	SessionRules            = read("session_rules")
	AskUser                 = read("ask_user")
	AutomationCheck         = read("automation_check")
	AutomationRules         = read("automation_rules")
	BotReadRules            = read("bot_read_rules")
	BotManageRules          = read("bot_manage_rules")
	TaskRules               = read("task_rules")
	ChildTaskRules          = read("child_task_rules")
	OnePasswordSecrets      = read("onepassword_secrets")
	AcpNoDexTools           = read("acp_no_tools")
	AcpClearedInstructions  = read("acp_cleared_instructions")
	BoundRoutineCheckSuffix = strings.ReplaceAll(read("bound_routine_check_suffix"), "{{rules}}", AutomationCheck)

	memoryRules      = read("memory_rules")
	artifactDelivery = read("artifact_delivery")
	dream            = read("dream")
	dreamUser        = read("dream_user")
	extensionGuide   = read("extension_guide")
	acpRoutingBase   = read("acp_routing_base")
	acpDelegation    = read("acp_routing_delegation")
	acpProcess       = read("acp_routing_process")
	acpAutomation    = read("acp_routing_automation")
	acpMemory        = read("acp_routing_memory")
	acpSkill         = read("acp_routing_skill")
)

func read(name string) string {
	data, err := templates.ReadFile(name + ".md")
	if err != nil {
		panic(err)
	}
	text, hasNewline := strings.CutSuffix(string(data), "\n")
	if hasNewline {
		return strings.TrimSuffix(text, "\r")
	}
	return text
}

func MemoryRules(dir, botID string) string {
	return strings.NewReplacer("{{dir}}", dir, "{{botId}}", botID).Replace(memoryRules)
}

func ArtifactDelivery(workspace string) string {
	return strings.ReplaceAll(artifactDelivery, "{{workspace}}", workspace)
}

func Dream(botID, user string) string {
	text := strings.ReplaceAll(dream, "{{botId}}", botID)
	if user != "" {
		text += strings.ReplaceAll(dreamUser, "{{user}}", user)
	}
	return text
}

// ExtensionGuide takes formatted level lines, each with a final newline.
func ExtensionGuide(levels, secrets string) string {
	return strings.NewReplacer("{{levels}}", levels, "{{secrets}}", secrets).Replace(extensionGuide)
}

func AcpToolRouting(tools []string) string {
	notes := []string{acpRoutingBase}
	has := func(name string) bool { return slices.Contains(tools, name) }
	if has("session_new") {
		delegation := []string{"session_new"}
		for _, name := range []string{"session_send", "session_fork"} {
			if has(name) {
				delegation = append(delegation, name)
			}
		}
		notes = append(notes, strings.ReplaceAll(acpDelegation, "{{tools}}", strings.Join(delegation, ", ")))
	}
	if has("process_start") {
		notes = append(notes, acpProcess)
	}
	if has("automation_create") || has("automation_list") {
		notes = append(notes, acpAutomation)
	}
	if has("memory_read") {
		notes = append(notes, acpMemory)
	}
	if has("skill_list") {
		notes = append(notes, acpSkill)
	}
	return strings.Join(notes, " ")
}
