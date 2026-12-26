package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/durable"
	"github.com/vaayne/dex/internal/vault"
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
	metadata := memoryContextExtension("a", CLITools{}, func(context.Context, durable.ConversationID) (string, error) { return from, nil })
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
	got, err := repo.searchFiles("mine", "matching", "", false, 0)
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
