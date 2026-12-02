package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/vault/vaulttest"
)

func TestUserFindsInstalledLocalCLIs(t *testing.T) {
	// Given executable CLIs, a non-executable file, and an executable only in the current directory.
	t.Chdir(t.TempDir())
	if err := os.WriteFile("opencode", []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	agy := filepath.Join(bin, "agy")
	codex := filepath.Join(bin, "codex-acp")
	claude := filepath.Join(bin, "claude-agent-acp")
	oldClaude := filepath.Join(bin, "claude-code-acp")
	for _, path := range []string{agy, claude, oldClaude, codex} {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n: > \"$0-ran\"\nexit 1\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bin, "gemini"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "."+string(os.PathListSeparator)+bin)
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	dataDir := t.TempDir()
	bots, err := engine.New(engine.Config{DataDir: dataDir, Vault: vaulttest.New(t, dataDir), Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.WithoutCancel(ctx)) })

	// When the owner reads Settings without adding a provider.
	view, err := New(sqlc.New(conn), bots.Catalog, bots, nil).Get(ctx)
	if err != nil {
		t.Fatal(err)
	}

	// Then runnable files come first in registry order. Detection does not require a successful launch.
	want := []engine.DetectedCLI{
		{ID: "agy", Name: "Antigravity", Command: "agy", Path: agy, Detected: true},
		{ID: "claude-code", Name: "Claude Code", Command: "claude-agent-acp", Path: claude, Detected: true},
		{ID: "codex", Name: "Codex", Command: "codex-acp", Path: codex, Detected: true},
		{ID: "gemini", Name: "Gemini CLI", Command: "gemini"},
		{ID: "opencode-acp", Name: "OpenCode", Command: "opencode"},
	}
	if !slices.Equal(view.LocalCLIs, want) {
		t.Fatalf("local CLIs = %+v, want %+v", view.LocalCLIs, want)
	}
	for _, path := range []string{agy, claude, oldClaude, codex} {
		if _, err := os.Stat(path + "-ran"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("reading settings must not run %s: %v", path, err)
		}
	}
}

func TestUserManagesLocalACPProvider(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	dataDir := t.TempDir()
	bots, err := engine.New(engine.Config{DataDir: dataDir, Vault: vaulttest.New(t, dataDir), Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bots.Close(context.WithoutCancel(ctx)) })
	q := sqlc.New(conn)
	service := New(q, bots.Catalog, nil, nil)
	fixture := t.TempDir()
	good := filepath.Join(fixture, "agy")
	bad := filepath.Join(fixture, "bad-agent")
	missing := filepath.Join(fixture, "missing-agent")
	login := filepath.Join(fixture, "login-agent")
	unsupported := filepath.Join(fixture, "unsupported-agent")
	for path, script := range map[string]string{
		good: `#!/bin/sh
[ "$*" = 'acp --disable-telemetry --cli_log_file /dev/null' ] || exit 1
IFS= read -r line || exit 1
case "$line" in *'"method":"initialize"'*'"protocolVersion":2'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}}}}'
IFS= read -r line || exit 1
case "$line" in *'"method":"session/new"'*'"mcpServers":[]'*) ;; *) exit 1 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"probe","configOptions":[{"configId":"model","type":"select","currentValue":"one","options":[{"value":"one","name":"Model One"}]},{"configId":"mode","type":"select","currentValue":"normal","options":[{"value":"normal","name":"Normal","description":"Ask before changes"}]}]}}'
`,
		bad: `#!/bin/sh
[ "$*" = 'acp' ] || exit 1
IFS= read -r line || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}'
`,
		unsupported: `#!/bin/sh
IFS= read -r line || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"error":{"code":-32022,"message":"private version detail"}}'
`,
		login: `#!/bin/sh
IFS= read -r line || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":2,"capabilities":{"session":{}}}}'
IFS= read -r line || exit 1
printf '%s\n' '{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"private login detail"}}'
`,
	} {
		if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	input := func(command string) Provider {
		return Provider{ID: "local-cli", API: "acp", Command: command}
	}

	// Given a CLI that supports ACP v2 sessions, listing models saves nothing.
	listed, err := service.ListProviderModels(ctx, input(good))
	if err != nil || len(listed) != 1 || listed[0] != (engine.ListedModel{ID: "one", Name: "Model One"}) {
		t.Fatalf("list ACP models: %v, %v", listed, err)
	}
	if view, err := service.Get(ctx); err != nil || len(view.Providers) != 0 {
		t.Fatalf("unsaved provider list = %+v, %v", view.Providers, err)
	}

	// When the user saves the CLI, any previous HTTP credentials are removed.
	if _, err := service.SetProvider(ctx, Provider{
		ID: "local-cli", API: "openai-completions", BaseURL: "https://example.test", APIKey: "old-key", Models: []string{"http"},
	}); err != nil {
		t.Fatal(err)
	}
	p := input(" " + good + " ")
	p.BaseURL, p.APIKey = "not a URL", "unused-key"
	saved, err := service.SetProvider(ctx, p)
	if err != nil || saved.Error != "" || saved.ModelCount != 1 || saved.Name != p.ID || saved.Command != good || saved.KeySet || saved.BaseURL != "" {
		t.Fatalf("save ACP provider: %+v, %v", saved, err)
	}
	wantModes := []engine.ACPMode{{ID: "normal", Name: "Normal", Description: "Ask before changes"}}
	view, err := service.Get(ctx)
	if err != nil || len(view.Providers) != 1 || !slices.Equal(view.Providers[0].ACPModes, wantModes) || !slices.Equal(saved.ACPModes, wantModes) {
		t.Fatalf("discovered modes: saved=%+v, providers=%+v, err=%v", saved.ACPModes, view.Providers, err)
	}
	if !bots.Catalog.IsACP(p.ID) {
		t.Fatal("saved provider is not registered as ACP")
	}
	models, err := bots.Catalog.Available(ctx)
	if err != nil || !slices.ContainsFunc(models, func(m engine.ModelInfo) bool {
		return m.Provider == p.ID && m.ID == "one" && m.Name == "Model One"
	}) {
		t.Fatalf("ACP model not available: %v, %v", models, err)
	}
	if _, err := service.SpeechEndpoint(ctx, p.ID); err == nil {
		t.Fatal("speech accepted an ACP provider")
	}

	// Then replacing only the command runs discovery again and shows the cause of failures.
	const upgrade = "The CLI must support ACP v2. Update the CLI or its ACP adapter."
	for _, test := range []struct{ command, want string }{
		{bad, upgrade}, {unsupported, upgrade}, {login, "Log in to the CLI on the Dex host."}, {missing, "executable"},
	} {
		listed, err := service.ListProviderModels(ctx, input(test.command))
		if len(listed) != 0 || err == nil || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "private") {
			t.Fatalf("list models for %s: %v, %v", test.command, listed, err)
		}
		saved, err := service.SetProvider(ctx, input(test.command))
		if err != nil || !strings.Contains(saved.Error, test.want) || saved.ModelCount != 0 {
			t.Fatalf("provider failure for %s: %+v, %v", test.command, saved, err)
		}
		view, err := service.Get(ctx)
		if err != nil || len(view.Providers) != 1 || view.Providers[0].Error != saved.Error || view.Providers[0].Command != test.command || len(view.Providers[0].ACPModes) != 0 {
			t.Fatalf("saved provider failure: %+v, %v", view.Providers, err)
		}
	}
	for _, command := range []string{"", "bin/agy", "agy --arg", "ag\x00y"} {
		if _, err := service.SetProvider(ctx, input(command)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("save command %q: %v", command, err)
		}
		if _, err := service.ListProviderModels(ctx, input(command)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("list models for command %q: %v", command, err)
		}
	}
	p = input(missing)
	p.Models = []string{"fixed"}
	if saved, err := service.SetProvider(ctx, p); err != nil || saved.Error != "" || saved.ModelCount != 1 {
		t.Fatalf("save static model without probing: %+v, %v", saved, err)
	}
	settings, ok := bots.Catalog.ACPProvider(p.ID)
	if !ok || settings.Command != p.Command || !slices.Equal(settings.Models, []string{"fixed"}) {
		t.Fatalf("ACP settings = %+v, %v", settings, ok)
	}
	settings.Models[0] = "edited copy"
	if again, ok := bots.Catalog.ACPProvider(p.ID); !ok || !slices.Equal(again.Models, []string{"fixed"}) {
		t.Fatalf("ACP settings changed after editing a copy: %+v, %v", again, ok)
	}
	if err := service.DeleteProvider(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if bots.Catalog.IsACP(p.ID) {
		t.Fatal("deleted provider is still registered as ACP")
	}
	if err := service.CheckModel(ctx, p.ID, "fixed"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("deleted provider still has a model: %v", err)
	}
	if preset, err := service.SetProvider(ctx, Provider{ID: "agy", API: "acp", Models: []string{"fixed"}}); err != nil || preset.Command != "agy" {
		t.Fatalf("save agy with a default command: %+v, %v", preset, err)
	}
}
