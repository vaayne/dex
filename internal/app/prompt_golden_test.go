package app_test

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/dream"
)

func TestUserPromptSnapshots(t *testing.T) {
	t.Parallel()
	const instructions = "Follow repository coding conventions."
	for _, kind := range []struct{ name, fixture string }{
		{"main", "Main"}, {"web", "Web"}, {"child", "Child"}, {"child-task", "Child with Task"}, {"automation", "Automation"},
	} {
		for _, mode := range []string{"api", "acp"} {
			name := mode + "-" + kind.name
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// Given a Bot with fixed instructions and an empty project.
				data, project := t.TempDir(), t.TempDir()
				d := startDex(t, data, "")
				setAcpBotInstructions(t, d, instructions)
				start := acpToolListTurn(t, d, kind.fixture)

				// When a turn runs, capture only the system text sent to the provider.
				var text string
				if mode == "api" {
					requests := registerAcpTestAPI(t, d, nil)
					start("acp-test-api", "test-api", project)()
					text = apiSnapshotPrompt(t, awaitAcpTestAPI(t, requests))
				} else {
					registerAcpProvider(t, d)
					writeFile(t, filepath.Join(project, "acp-capture-mcp"), "")
					start(acpProviderID, "default", project)()
					text = acpSnapshotPrompt(t, project, "new")
					if resume := acpSnapshotPrompt(t, project, "resume"); resume != text {
						t.Fatal("ACP new and resume system prompts differ")
					}
				}

				// Then the prompt includes the Bot instructions and matches the baseline.
				if !strings.Contains(text, instructions) {
					t.Fatal("system prompt does not include Bot instructions")
				}
				assertPromptGolden(t, name, normalizeSnapshotPrompt(t, text, data, project))
			})
		}
	}
	t.Run("dream", func(t *testing.T) {
		t.Parallel()
		assertPromptGolden(t, "dream", dream.Instructions("default", instructions))
	})
}

func apiSnapshotPrompt(t *testing.T, raw string) string {
	t.Helper()
	var request struct {
		Messages []struct {
			Role    string         `json:"role"`
			Content jsontext.Value `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(raw), &request); err != nil {
		t.Fatal(err)
	}
	var system []string
	for _, message := range request.Messages {
		if message.Role == "system" {
			var text string
			if err := json.Unmarshal(message.Content, &text); err != nil {
				t.Fatal(err)
			}
			system = append(system, text)
		}
	}
	return strings.Join(system, "\n\n")
}

func acpSnapshotPrompt(t *testing.T, project, method string) string {
	t.Helper()
	var wire struct {
		Params struct {
			SystemPrompt jsontext.Value `json:"systemPrompt"`
		} `json:"params"`
	}
	raw := waitTaskFile(t, filepath.Join(project, "acp-mcp-"+method))
	if err := json.Unmarshal([]byte(raw), &wire); err != nil {
		t.Fatal(err)
	}
	return acpNativePromptText(t, wire.Params.SystemPrompt)
}

var snapshotChatSource = regexp.MustCompile("(?m)^(For entries that you learn in this chat, use `source: dex:default/chat/)[0-9]+(`\\.)$")

func normalizeSnapshotPrompt(t *testing.T, text, data, project string) string {
	t.Helper()
	type replacement struct{ path, label string }
	var paths []replacement
	for _, pair := range []replacement{{data, "<DATA_DIR>"}, {project, "<PROJECT_DIR>"}} {
		resolved, err := filepath.EvalSymlinks(pair.path)
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, pair, replacement{resolved, pair.label})
	}
	slices.SortFunc(paths, func(a, b replacement) int { return cmp.Compare(len(b.path), len(a.path)) })
	var args []string
	for _, pair := range paths {
		args = append(args, pair.path, pair.label)
	}
	text = strings.NewReplacer(args...).Replace(text)
	return snapshotChatSource.ReplaceAllString(text, "${1}<CHAT_ID>${2}")
}

func assertPromptGolden(t *testing.T, name, text string) {
	t.Helper()
	path := filepath.Join("testdata", "prompts", name+".golden")
	if os.Getenv("DEX_UPDATE_GOLDENS") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if text != string(want) {
		t.Errorf("system prompt differs from %s\ngot: %q\nwant: %q", path, text, want)
	}
}
