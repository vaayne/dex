package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/vault"
	"github.com/vaayne/dex/internal/vault/vaulttest"
)

func TestUserMemoryRecoversChangesAndRefreshesPrompt(t *testing.T) {
	t.Parallel()
	// Given a new local memory repository.
	repo := newMemoryRepo(filepath.Join(t.TempDir(), "memory"), nil)
	if err := repo.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	from := "dex:a/chat/one"
	ext := repo.Extension("a", CLITools{}, vault.Snapshot{})
	metadata := repo.memoryContextExtension("a", CLITools{}, func(context.Context, durable.ConversationID) (string, error) { return from, nil })
	if err := os.WriteFile(filepath.Join(repo.Dir, "MEMORY.md"), []byte("remember today"), 0600); err != nil {
		t.Fatal(err)
	}
	// When another owner reopens after an uncommitted edit.
	reopened := newMemoryRepo(repo.Dir, nil)
	if err := reopened.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	log, err := reopened.git(t.Context(), "log", "-1", "--format=%s")
	if err != nil || strings.TrimSpace(log) != "Recover uncommitted memory changes" {
		t.Fatalf("recovery commit: %q %v", log, err)
	}
	text, err := ext.Sections[0].Render(t.Context(), durable.PromptInput{})
	if err != nil || text == nil || *text != "remember today" {
		t.Fatalf("memory prompt: %v %v", text, err)
	}
	from = "dex:a/chat/two"
	rules, err := metadata.Sections[0].Render(t.Context(), durable.PromptInput{})
	if err != nil || *rules != "Bot ID: a. Memory provenance source for this chat: dex:a/chat/two." {
		t.Fatalf("fresh source: %v %v", rules, err)
	}
	from = "dex:a/dream/one"
	rules, err = metadata.Sections[0].Render(t.Context(), durable.PromptInput{})
	if err != nil || *rules != "Bot ID: a." {
		t.Fatalf("dream source: %v %v", rules, err)
	}
	if changed, err := repo.Commit(t.Context(), "no changes"); err != nil || changed {
		t.Fatalf("empty commit: %v %v", changed, err)
	}
}
func TestUserMemoryKeepsCaseVariantPrivatePathsScoped(t *testing.T) {
	t.Parallel()
	repo := newMemoryRepo(t.TempDir(), nil)
	const own = "AgEnTs/MINE/note.md"
	const other = "AgEnTs/OTHER/note.md"
	const metadata = "topic/.GiT/metadata"
	for _, rel := range []string{own, other, metadata} {
		file := filepath.Join(repo.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("matching note"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := repo.search(memoryTarget{owner: "mine", rel: "."}, "matching", false, 0, vault.Snapshot{})
	if err != nil || got != own+":1: matching note" {
		t.Errorf("memory search = %q, %v", got, err)
	}
	for _, rel := range []string{other, metadata} {
		if got, err := repo.confineFile("mine", rel, false); err == nil {
			t.Errorf("private path accepted: %q", got)
		}
	}
	if got, err := repo.confineFile("mine", own, false); err != nil || got != own {
		t.Errorf("own path = %q, %v", got, err)
	}
}

func TestUserMemoryCreatesNestedRepository(t *testing.T) {
	t.Parallel()
	root := newMemoryRepo(t.TempDir(), nil)
	if err := root.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	nested := newMemoryRepo(filepath.Join(root.Dir, "nested"), nil)
	if err := nested.Open(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nested.Dir, ".git")); err != nil {
		t.Fatal(err)
	}
}

func TestUserSharesOnlySelectedMemoryWithProjects(t *testing.T) {
	t.Parallel()
	// Given an ordinary chat and two projects on the same Bot.
	repo := newMemoryRepo(t.TempDir(), nil)
	ext := repo.Extension("a", CLITools{}, vault.Snapshot{})
	const (
		search = iota
		read
		write
		editTool
	)
	call := func(id durable.ConversationID, tool int, args map[string]any, allowed bool) string {
		t.Helper()
		result, err := ext.Tools[tool].Execute(t.Context(), args, cliFileToolAPI{id: id})
		if (err == nil) != allowed {
			t.Fatalf("%s %v allowed=%v: %v", ext.Tools[tool].Name, args, allowed, err)
		}
		return fmt.Sprint(result.Output)
	}
	checkRoot := func(id durable.ConversationID, scope, root string) {
		t.Helper()
		for _, name := range []string{".", "./.", root, root + "/."} {
			call(id, write, map[string]any{"scope": scope, "path": name, "content": "bad"}, false)
		}
		for _, name := range []string{root, root + "/notes/.."} {
			call(id, write, map[string]any{"path": name, "content": "bad"}, false)
		}
	}
	checkRoot(1, "bot", "agents/a")
	// When the Bot maintains private notes and shares a separate summary.
	call(1, write, map[string]any{"path": "MEMORY.md", "content": "private global"}, true)
	call(1, write, map[string]any{"scope": "bot", "path": "MEMORY.md", "content": "private role"}, true)
	if got := call(1, read, map[string]any{"path": "MEMORY.md"}, true); !strings.Contains(got, "private global") {
		t.Fatal(got)
	}
	// Then incompatible scopes cannot overwrite the global index.
	call(1, write, map[string]any{"scope": "global", "path": "agents/a/other.md", "content": "bad"}, false)
	call(1, write, map[string]any{"scope": "bot", "path": "agents/b/MEMORY.md", "content": "bad"}, false)
	call(1, write, map[string]any{"scope": "project", "path": "MEMORY.md", "content": "bad"}, false)
	call(1, write, map[string]any{"path": "agents/.project-shared/global.md", "content": "bad"}, false)
	call(1, write, map[string]any{"scope": "global_summary", "path": "SUMMARY.md", "content": "shared preference"}, true)
	call(1, write, map[string]any{"scope": "bot_summary", "path": "SUMMARY.md", "content": "shared role"}, true)
	// Another Bot can maintain its own summary without replacing this Bot's entry.
	other := repo.Extension("b", CLITools{}, vault.Snapshot{})
	if _, err := other.Tools[write].Execute(t.Context(), map[string]any{"scope": "bot_summary", "path": "SUMMARY.md", "content": "other role"}, cliFileToolAPI{id: 1}); err != nil {
		t.Fatal(err)
	}
	if got := call(1, read, map[string]any{"scope": "bot_summary", "path": "SUMMARY.md"}, true); !strings.Contains(got, "shared role") {
		t.Fatalf("Bot summary crossed scopes: %s", got)
	}
	for _, bad := range []string{"[[owner]]", "dex:a/chat/1", "https://private.example", "password=foo", "GITHUB_TOKEN=example", "sk-fakevalue", "agents/a/note.md", "[note](private)"} {
		call(1, write, map[string]any{"scope": "global_summary", "path": "SUMMARY.md", "content": bad}, false)
	}
	edit := func(id durable.ConversationID, old, next string, ok bool) {
		t.Helper()
		call(id, editTool, map[string]any{"scope": "bot_summary", "path": "SUMMARY.md", "edits": []map[string]string{{"oldText": old, "newText": next}}}, ok)
	}
	edit(1, "shared role", "pass word", true)
	edit(1, " ", "", false)
	edit(1, "pass word", "shared role", true)
	for _, scope := range []string{"global", "bot"} {
		if got := call(1, search, map[string]any{"scope": scope, "path": ".", "query": "private"}, true); strings.Count(got, "private") != 1 {
			t.Fatal(got)
		}
	}
	if got := call(1, search, map[string]any{"query": "shared"}, true); strings.Contains(got, "shared") {
		t.Fatal(got)
	}
	repo.lookup = func(_ context.Context, r Ref) (MemoryContext, error) {
		switch r.ID {
		case 2:
			return MemoryContext{ProjectID: "alpha"}, nil
		case 3:
			return MemoryContext{ProjectID: "beta"}, nil
		case 4:
			return MemoryContext{ProjectID: "converted", PrivateOwner: "a"}, nil
		default:
			return MemoryContext{}, os.ErrNotExist
		}
	}
	if got := call(4, read, map[string]any{"scope": "project", "path": "MEMORY.md"}, true); !strings.Contains(got, "private role") {
		t.Fatal(got)
	}
	call(4, write, map[string]any{"scope": "bot_summary", "path": "SUMMARY.md", "content": "bad"}, false)
	call(4, read, map[string]any{"scope": "project", "path": "../MEMORY.md"}, false)
	checkRoot(2, "project", "agents/project-alpha")
	call(2, write, map[string]any{"path": ".", "content": "bad"}, false)
	call(2, write, map[string]any{"scope": "project", "path": "MEMORY.md", "content": "only alpha"}, true)
	call(3, write, map[string]any{"path": "MEMORY.md", "content": "only beta"}, true)
	if got := call(2, search, map[string]any{"path": ".", "query": "only"}, true); !strings.Contains(got, "only alpha") || strings.Contains(got, "beta") {
		t.Fatal(got)
	}
	if got := call(3, read, map[string]any{"path": "MEMORY.md"}, true); !strings.Contains(got, "only beta") {
		t.Fatal(got)
	}
	if got := call(2, read, map[string]any{"scope": "bot_summary", "path": "SUMMARY.md"}, true); !strings.Contains(got, "shared role") {
		t.Fatal(got)
	}
	edit(2, "shared role", "bad", false)
	call(2, read, map[string]any{"scope": "bot", "path": "MEMORY.md"}, false)
	call(2, search, map[string]any{"scope": "global", "query": "private"}, false)
	call(2, write, map[string]any{"scope": "project", "path": "agents/project-beta/MEMORY.md", "content": "bad"}, false)
	call(5, read, map[string]any{"path": "MEMORY.md"}, false)
	if got, err := ext.Sections[0].Render(t.Context(), durable.PromptInput{ConversationID: 5}); err == nil || got != nil {
		t.Fatal("missing Session received ordinary memory")
	}
}

func TestUserGetsIndependentProjectMemoryBudgets(t *testing.T) {
	t.Parallel()
	// Given a Project with a long index and two independent summaries.
	data := t.TempDir()
	store := vaulttest.New(t, data)
	const value = "known fixture value"
	if err := store.Edit(t.Context(), "default", "dex", "FIXTURE", new(value)); err != nil {
		t.Fatal(err)
	}
	if err := store.Edit(t.Context(), "default", "dex", "SHORT", new("fixture")); err != nil {
		t.Fatal(err)
	}
	secrets, err := store.Load(t.Context(), "default")
	if err != nil {
		t.Fatal(err)
	}
	repo := newMemoryRepo(filepath.Join(data, "memory"), nil)
	ordinary := repo.Extension("default", CLITools{}, secrets)
	if err := os.MkdirAll(repo.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, content := range []string{"fixture", value} {
		if _, err := ordinary.Tools[2].Execute(t.Context(), map[string]any{"scope": "global_summary", "path": "SUMMARY.md", "content": content}, cliFileToolAPI{id: 1}); err == nil {
			t.Fatal("Vault value accepted")
		}
	}
	repo.lookup = func(context.Context, Ref) (MemoryContext, error) { return MemoryContext{ProjectID: "alpha"}, nil }
	ext := repo.Extension("default", CLITools{}, secrets)
	write := func(rel, text string) {
		t.Helper()
		file := filepath.Join(repo.Dir, rel)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("agents/project-alpha/MEMORY.md", value+" "+strings.Repeat("测", 2000))
	if got, err := ext.Sections[0].Render(t.Context(), durable.PromptInput{ConversationID: 1}); got != nil || err != nil {
		t.Fatal("summaries must start empty", err)
	}
	write("agents/.project-shared/bot-default.md", "Role "+strings.Repeat("角", 500))
	write("agents/.project-shared/global.md", "Owner "+strings.Repeat("偏", 500))
	// When both native and CLI prompts render, each text has its own byte budget.
	for _, ctx := range []context.Context{t.Context(), context.WithValue(t.Context(), cliToolWorkdirKey{}, CLIToolWorkdir{})} {
		render := func(i int) string {
			t.Helper()
			got, err := ext.Sections[i].Render(ctx, durable.PromptInput{ConversationID: 1})
			if err != nil || got == nil || !utf8.ValidString(*got) {
				t.Fatal("invalid memory", err)
			}
			return *got
		}
		index := render(1)
		if len(index) > 4096 || len(index) < 4093 || strings.Contains(index, value) || !strings.Contains(index, "[vault:FIXTURE]") {
			t.Fatalf("invalid index (%d bytes)", len(index))
		}
		parts := strings.Split(render(0), "\n\nGlobal summary (read-only)\n")
		if len(parts) != 2 {
			t.Fatal("missing summary")
		}
		parts[0] = strings.TrimPrefix(parts[0], "Bot summary (read-only)\n")
		for i, prefix := range []string{"Role ", "Owner "} {
			if !strings.HasPrefix(parts[i], prefix) || len(parts[i]) > 1024 || len(parts[i]) < 1022 {
				t.Fatalf("invalid summary %d (%d bytes)", i, len(parts[i]))
			}
		}
	}
	// Refresh the same prompt after out-of-band edits invalidate either or both summaries.
	shown := harness.NewOrderedMap[string]()
	for _, tc := range []struct{ bot, global, want string }{
		{"Role", "Owner", "<memory>\nBot summary (read-only)\nRole\n\nGlobal summary (read-only)\nOwner\n</memory>"},
		{"Role", value, "<memory>\nBot summary (read-only)\nRole\n</memory>"},
		{value, "Owner", "<memory>\nGlobal summary (read-only)\nOwner\n</memory>"},
		{value, value, ""},
	} {
		write("agents/.project-shared/bot-default.md", tc.bot)
		write("agents/.project-shared/global.md", tc.global)
		shown, err = harness.RenderSections(t.Context(), ext.Sections, durable.PromptInput{ConversationID: 1}, shown, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := shown.Get("memory"); got != tc.want {
			t.Fatalf("summary refresh = %q, want %q", got, tc.want)
		}
	}
}
