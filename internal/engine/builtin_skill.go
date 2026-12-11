package engine

import (
	"context"
	"embed"
	"fmt"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/tools"
)

//go:embed builtin/dex/SKILL.md builtin/dex/refs/*.md
var builtinSkills embed.FS

const builtinSkillRoot = "builtin/dex/"

func builtinSkillInfo() SkillInfo {
	return SkillInfo{Name: "dex", Description: "Dex operating guidance (read-only)", Scope: "builtin", Path: builtinSkillRoot + "SKILL.md"}
}

// DexSkillHint points to one topic from the extension that owns its workflow.
// A pointer is not useful when this model cannot call the skill reader.
func DexSkillHint(input durable.PromptInput, topic string) string {
	if !slices.ContainsFunc(input.Agent.Tools, func(t *durable.ToolRegistration) bool { return t.Name == "skill_read" }) {
		return ""
	}
	ref := builtinSkillRoot + "refs/" + topic + ".md"
	doc, err := builtinSkills.ReadFile(ref)
	if err != nil {
		return ""
	}
	title, _, _ := strings.Cut(string(doc), "\n")
	return "For " + strings.TrimPrefix(title, "# ") + ", use skill_read on `" + ref + "`."
}

// DexSkillSection adds an untagged topic pointer and any guidance that must be
// present even before the model reads that topic.
func DexSkillSection(key, topic, immediate string) *durable.PromptSection {
	return &durable.PromptSection{Key: key, Tag: new(false), Render: func(_ context.Context, input durable.PromptInput) (*string, error) {
		if text := strings.TrimSpace(immediate + " " + DexSkillHint(input, topic)); text != "" {
			return new(text), nil
		}
		return nil, nil
	}}
}

func readBuiltinSkill(raw any) (durable.ToolExecutionResult, error) {
	input, err := durable.FromJsonValue[tools.ReadToolInput](raw)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	if !strings.HasPrefix(input.Path, builtinSkillRoot) || !validSkillRel(input.Path) {
		return durable.ToolExecutionResult{}, fmt.Errorf("unknown built-in skill file %q", input.Path)
	}
	body, err := builtinSkills.ReadFile(input.Path)
	if err != nil {
		return durable.ToolExecutionResult{}, err
	}
	lines := strings.SplitAfter(string(body), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	start, end := 0, len(lines)
	if input.Offset != nil {
		if *input.Offset > float64(end) {
			return durable.ToolExecutionResult{}, fmt.Errorf("offset exceeds the file's %d lines", end)
		}
		start = int(max(0, *input.Offset-1))
	}
	if input.Limit != nil {
		end = start + int(min(float64(end-start), max(0, *input.Limit)))
	}
	return skillText(strings.Join(lines[start:end], "")), nil
}
