package engine

import (
	"testing"

	"github.com/vaayne/dex/internal/prompts"
)

func TestRoleInspectorVerifiesFullSection(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{"front-desk": prompts.MainRole(), "coordinator": prompts.CoordinatorRole(), "work-loop": prompts.WorkRole(), "task-delivery": prompts.DeliveryRole(), "child-rules": prompts.ChildRole()} {
		section := "<" + name + ">\n" + body + "\n</" + name + ">"
		if row := inspectSection(name, section); row.Content == nil || *row.Content != body {
			t.Errorf("%s missing", name)
		}
		for _, value := range []string{body, section + "private", "private" + section} {
			if inspectSection(name, value).Content != nil {
				t.Errorf("%s disclosed modified content", name)
			}
		}
		for _, key := range []string{"instructions", "memory", "agent-memory", "memory-rules", "skills", "workdir"} {
			if inspectSection(key, section).Content != nil {
				t.Errorf("%s disclosed private content", key)
			}
		}
	}
}
