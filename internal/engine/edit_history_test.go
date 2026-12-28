package engine

import (
	"encoding/json/v2"
	"math"
	"strings"
	"testing"

	"github.com/vaayne/dex/harness/ai"
)

func TestUserEditShorthandHistory(t *testing.T) {
	t.Parallel()
	a := coreEngine(t, Config{DataDir: t.TempDir(), Home: t.TempDir()})
	ref := coreCreate(t, a, "alpha", coreOptions("tool"))
	run := func(id, s string) { coreWait(t, coreSubmit(t, a, ref, id, s, "tool")) }
	run("write", `write {"path":"note","content":"last"}`)
	run("big", `edit {"path":"note","oldText":"last","newText":"`+strings.Repeat("x", 100000)+`"}`)
	h, err := a.History(t.Context(), ref, math.MaxInt64, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range h.Items {
		if item.Name == "edit" && strings.Contains(item.Output, "diff omitted") {
			raw, err := json.Marshal(item)
			if err != nil || len(raw) > 32<<10 || item.Args["path"] != "note" {
				t.Fatalf("history bytes=%d error=%v", len(raw), err)
			}
			return
		}
	}
	t.Fatal("no size warning")
}

func TestUserEditHistoryPatch(t *testing.T) {
	t.Parallel()
	// Given a real workspace with a CRLF file.
	a := coreEngine(t, Config{DataDir: t.TempDir(), Home: t.TempDir()})
	ref := coreCreate(t, a, "alpha", coreOptions("tool"))
	run := func(id, s string) { coreWait(t, coreSubmit(t, a, ref, id, s, "tool")) }
	run("write", `write {"path":"note","content":"first\r\nsecond\r\nthird\r\n"}`)
	// When two changes are applied in reverse order.
	run("edit", `edit {"path":"note","edits":[{"oldText":"third","newText":"last"},{"oldText":"second","newText":"next\nmore"}]}`)
	// Then transcript history carries the actual patch including the first line number.
	h, err := a.History(t.Context(), ref, math.MaxInt64, 100)
	if err != nil {
		t.Fatal(err)
	}
	conv, err := a.conversation(t.Context(), ref)
	if err != nil {
		t.Fatal(err)
	}
	view, err := conv.Context(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var patch string
	for _, message := range view.Messages {
		if tr, ok := message.(ai.ToolResultMessage); ok && tr.ToolName == "edit" {
			details, _ := tr.Details.(map[string]any)
			if details["firstChangedLine"] != float64(2) {
				t.Fatalf("edit details: %+v", details)
			}
			patch, _ = details["patch"].(string)
		}
	}
	found := false
	for _, item := range h.Items {
		if item.Name == "edit" {
			t.Logf("edit output: %q", item.Output)
			found = patch == item.Output && strings.Contains(item.Output, "@@ -2,2 +2,3 @@") && strings.Contains(item.Output, "-second\n-third\n+next\n+more\n+last")
		}
	}
	if !found {
		t.Fatal("missing edit patch")
	}
	run("overlap", `edit {"path":"note","edits":[{"oldText":"next","newText":"wrong"},{"oldText":"ext","newText":"bad"}]}`)
	b, err := a.ReadWorkspaceFile(t.Context(), TaskContext{BotID: "alpha"}, "note", 1024)
	if err != nil || string(b) != "first\r\nnext\r\nmore\r\nlast\r\n" {
		t.Fatalf("file=%q err=%v", b, err)
	}
	big, _ := json.Marshal(map[string]any{"path": "note", "edits": []map[string]string{{"oldText": "last", "newText": strings.Repeat("x", 100000)}}})
	run("big", "edit "+string(big))
	h, err = a.History(t.Context(), ref, math.MaxInt64, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range h.Items {
		if item.Name == "edit" && strings.Contains(item.Output, "diff omitted") {
			raw, err := json.Marshal(item)
			if err != nil || len(raw) > 32<<10 || item.Args["path"] != "note" || item.Args["edits"] != nil {
				t.Fatalf("omitted edit history: bytes=%d error=%v", len(raw), err)
			}
			return
		}
	}
	t.Fatal("no size warning")
}

func TestUserEditHistoryDistantChanges(t *testing.T) {
	t.Parallel()
	// Given a gap larger than the preview budget between the changes.
	a := coreEngine(t, Config{DataDir: t.TempDir(), Home: t.TempDir()})
	ref := coreCreate(t, a, "alpha", coreOptions("tool"))
	run := func(id, s string) { coreWait(t, coreSubmit(t, a, ref, id, s, "tool")) }
	content := "start\nfirst\n" + strings.Repeat("unchanged\n", 4000) + "last"
	write, err := json.Marshal(map[string]string{"path": "note", "content": content})
	if err != nil {
		t.Fatal(err)
	}
	run("write", "write "+string(write))
	// When the earlier edit adds a line, the next hunk has a different destination offset.
	run("edit", `edit {"path":"note","edits":[{"oldText":"last","newText":"end"},{"oldText":"first","newText":"one\ntwo"}]}`)
	h, err := a.History(t.Context(), ref, math.MaxInt64, 100)
	if err != nil {
		t.Fatal(err)
	}
	// Then only the two changed regions appear in the patch.
	const want = "--- a/note\n+++ b/note\n@@ -2,1 +2,2 @@\n-first\n+one\n+two\n@@ -4003,1 +4004,1 @@\n-last\n\\ No newline at end of file\n+end\n\\ No newline at end of file\n"
	for _, item := range h.Items {
		if item.Name == "edit" {
			if item.Output != want {
				t.Fatalf("distant changes: %.240q", item.Output)
			}
			return
		}
	}
	t.Fatal("missing edit history")
}
