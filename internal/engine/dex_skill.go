package engine

import (
	"context"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/durable"
)

const builtinDexRoot = builtinSkillScope + "/dex/"

// DexSkillHint shows the reference introduction and path for an applicable workflow.
// A pointer is not useful when this model cannot call the skill reader.
func DexSkillHint(input durable.PromptInput, topic string) string {
	if !slices.ContainsFunc(input.Agent.Tools, func(t *durable.ToolRegistration) bool { return t.Name == "skill_read" }) {
		return ""
	}
	ref := builtinDexRoot + "references/" + topic + ".md"
	doc, err := builtinSkills.readFile(ref)
	if err != nil {
		return ""
	}
	intro := skillIntroduction(string(doc))
	if intro == "" {
		return ""
	}
	return intro + " Use skill_read on `" + ref + "`."
}

// skillIntroduction reads the first prose paragraph after the H1. A heading
// ends the search, including when a reference has no introduction yet.
func skillIntroduction(doc string) string {
	title, body, _ := strings.Cut(doc, "\n")
	if !strings.HasPrefix(title, "# ") {
		return ""
	}
	var lines []string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || line == "" && len(lines) > 0 {
			break
		}
		if line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, " ")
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
