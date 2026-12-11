package engine

import (
	"encoding/json/v2"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
)

func TestUserFindsEveryEmbeddedDexReferenceInTheIndex(t *testing.T) {
	t.Parallel()
	// Given the same index and reference files served by skill_read.
	index, err := builtinSkills.readFile(builtinDexRoot + "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	refs, err := fs.Glob(builtinFiles, builtinDexRoot+"references/*.md")
	if err != nil {
		t.Fatal(err)
	}
	// When the user reads the index, it lists each reference exactly once.
	var links []string
	for line := range strings.SplitSeq(string(index), "\n") {
		if rel, ok := strings.CutPrefix(line, "- `references/"); ok {
			name, ok := strings.CutSuffix(rel, "`")
			if !ok {
				t.Fatalf("malformed reference index entry: %q", line)
			}
			links = append(links, builtinDexRoot+"references/"+name)
		}
	}
	slices.Sort(links)
	if !slices.Equal(links, refs) {
		t.Fatalf("index paths %v do not match embedded references %v", links, refs)
	}
	// Then every listed reference has something to show before it is opened.
	for _, ref := range refs {
		doc, err := builtinSkills.readFile(ref)
		if err != nil {
			t.Fatal(err)
		}
		if skillIntroduction(string(doc)) == "" {
			t.Errorf("%s has no introduction", ref)
		}
	}
}

func TestUserSeesOnlyTheReferenceIntroduction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, text, want string }{
		{"wrapped paragraph", "# Title\r\n\r\n\r\nRead before sending\r\n a report.\r\n \t\r\nNext paragraph.", "Read before sending a report."},
		{"next section", "# Title\n\nIntro.\n## Next section\nSection body.", "Intro."},
		{"no introduction", "# Title\n\n## First section\n\nSection body.", ""},
		{"no title", "Read before sending a report.\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := skillIntroduction(tc.text); got != tc.want {
				t.Errorf("introduction = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestUserReadsAnotherBuiltinSkillWithoutChangingSkillPrecedence(t *testing.T) {
	t.Parallel()
	// Given two embedded skills and a second name also in managed and project skills.
	const refPath = "builtin/quickstart/references/note.md"
	const refText = "This built-in reference has no Dex rules.\n"
	const indexOnly = "builtin/standalone/SKILL.md"
	const indexText = "---\ndescription: Index-only fixture\n---\n"
	store := builtinSkillStore{files: fstest.MapFS{
		"builtin/dex/SKILL.md":              {Data: []byte("---\ndescription: Dex fixture\n---\n")},
		"builtin/quickstart/SKILL.md":       {Data: []byte("---\ndescription: Quickstart fixture\n---\n")},
		refPath:                             {Data: []byte(refText)},
		indexOnly:                           {Data: []byte(indexText)},
		"builtin/quickstart/assets/binary":  {Data: []byte{0, 255}},
		"builtin/orphan/references/note.md": {Data: []byte("Not a listed skill\n")},
	}}
	a, _, _ := extensionFixture(t)
	for _, level := range a.levels {
		root := filepath.Join(level.Dir, "skills")
		a.stores[level.Scope].repo = newMemoryRepo(root, nil)
		extensionFile(t, filepath.Join(root, "quickstart", "SKILL.md"), "---\ndescription: "+level.Scope+" fixture\n---\n")
	}
	project := t.TempDir()
	extensionFile(t, filepath.Join(project, ".agents", "skills", "quickstart", "SKILL.md"), "---\ndescription: Project fixture\n---\n")
	acp := newAcpTools()
	ext := a.skillExtension(acp, nil, store)
	tool := func(name string) *durable.ToolRegistration {
		t.Helper()
		for _, tool := range ext.Tools {
			if tool.Name == name {
				return tool
			}
		}
		t.Fatalf("missing tool %s", name)
		return nil
	}
	// When the user lists skills, the embedded path is independent from both host scopes.
	ctx := t.Context()
	out, err := tool("skill_list").Execute(ctx, nil, memoryToolAPI{})
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Skills []SkillInfo `json:"skills"`
	}
	if err := json.Unmarshal([]byte(ai.ContentText(out.Output)), &catalog); err != nil {
		t.Fatal(err)
	}
	want := []string{"builtin/dex/SKILL.md", "builtin/quickstart/SKILL.md", indexOnly, "dex", "agent"}
	var got []string
	for _, skill := range catalog.Skills {
		if skill.Scope == builtinSkillScope {
			if skill.Path == "builtin/quickstart/SKILL.md" && (skill.Name != "quickstart" || skill.Description != "Quickstart fixture") {
				t.Errorf("embedded index metadata did not reach skill_list: %+v", skill)
			}
			if skill.Overrides {
				t.Error("an embedded skill cannot override a managed skill")
			}
			got = append(got, skill.Path)
		} else {
			got = append(got, skill.Scope)
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listed skill paths/scopes %v; want %v", got, want)
	}
	var warnings []string
	visible := a.skillsContext(ctx, nil, project, &warnings, true)
	if len(visible) != 1 || visible[0].Scope != "project" || visible[0].Description != "Project fixture" || !visible[0].Overrides {
		t.Fatalf("project skill lost normal precedence: %+v, warnings: %v", visible, warnings)
	}
	if len(ext.Sections) != 0 {
		t.Fatal("generic skill registration added a prompt section")
	}

	// Then both registered read adapters return the same embedded bytes.
	read := tool("skill_read")
	standalone, err := read.Execute(ctx, map[string]any{"path": indexOnly}, nil)
	if err != nil || ai.ContentText(standalone.Output) != indexText {
		t.Fatalf("index-only skill_read = %q, %v", ai.ContentText(standalone.Output), err)
	}
	args := map[string]any{"path": refPath}
	native, err := read.Execute(ctx, args, nil)
	if err != nil || ai.ContentText(native.Output) != refText {
		t.Fatalf("native skill_read = %q, %v", ai.ContentText(native.Output), err)
	}
	invoke, err := acp.tools[read].tool.decode(args)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := invoke(ctx, TaskContext{}); err != nil || got != refText {
		t.Fatalf("ACP skill_read = %q, %v", got, err)
	}
	managed, err := read.Execute(ctx, map[string]any{"path": "agent/quickstart/SKILL.md"}, nil)
	if err != nil || !strings.Contains(ai.ContentText(managed.Output), "agent fixture") {
		t.Fatalf("same-name managed skill_read = %q, %v", ai.ContentText(managed.Output), err)
	}
	extensionFile(t, filepath.Join(a.stores["agent"].repo.Dir, "quickstart", "references", "extra.md"), "Managed content only\n")
	for _, path := range []string{
		"builtin/orphan/references/note.md", "builtin/quickstart/references/extra.md",
		"builtin/quickstart/../standalone/SKILL.md", "builtin/quickstart/assets/binary",
	} {
		if _, err := read.Execute(ctx, map[string]any{"path": path}, nil); err == nil {
			t.Errorf("skill_read accepted an invalid embedded file: %s", path)
		}
	}
	for _, name := range []string{"skill_write", "skill_edit", "skill_delete"} {
		if _, err := tool(name).Execute(ctx, args, nil); err == nil || !strings.Contains(err.Error(), "read-only") {
			t.Errorf("%s did not reject an embedded path: %v", name, err)
		}
	}
}

func TestUserReadsACompiledBuiltinExampleOutsideReferences(t *testing.T) {
	t.Parallel()
	// Given a text resource in the production embedded filesystem, outside the
	// documentation directory, read it through the built-in skill store.
	result, err := builtinSkills.read(map[string]any{"path": builtinDexRoot + "examples/pause-automation.json"})
	if err != nil {
		t.Fatal(err)
	}
	// Then it is text with an existing automation ID and only the enabled setting.
	var args map[string]any
	if err := json.Unmarshal([]byte(ai.ContentText(result.Output)), &args); err != nil {
		t.Fatal(err)
	}
	if len(args) != 2 || args["id"] != "existing-automation-id" || args["enabled"] != false {
		t.Fatalf("unexpected pause example: %v", args)
	}
}
