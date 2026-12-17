package engine

import (
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

func TestUserDiscoversOARModelsAndQuota(t *testing.T) {
	t.Parallel()
	command := filepath.Join(t.TempDir(), "runtime")
	if err := os.WriteFile(command, []byte(`#!/bin/sh
set -eu
case "$*" in
"installation demo --json") echo '[{"runtimeId":"demo","installation":{"kind":"available"},"capabilities":{"images":true}}]';;
"models demo --cwd $PWD --timeout 30000 --json") echo '[{"runtimeId":"demo","models":{"kind":"ok","models":[{"id":"other"},{"id":"m","default":true,"displayName":"Model","effortLevels":["off","high"]},{"id":"old","disabled":{"reason":"gone"}}]}}]';;
"run --json --model m --effort off --resume session-off "*|"run --json --model m --resume session "*|"run --json --model other --resume session "*)
 echo '{"kind":"request","sessionId":"session"}'
 echo '{"outcome":{"kind":"completed"}}';;
"account usage demo --json") echo '[{"runtimeId":"demo","accountUsage":{"kind":"available","plan":"Pro","rateLimited":true,"windows":[{"label":"Daily","durationMs":86400000,"usedRatio":0.25,"resetsAt":"2026-01-01T00:00:00Z"}]}}]';;
*) echo "unexpected arguments: $*" >&2; exit 7;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	a := coreEngine(t, Config{})
	c := a.Catalog
	p := ProviderSettings{ID: "test-oar", API: "oar", Command: command, Args: "demo"}
	op, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	models, err := c.ListProviderModels(t.Context(), p)
	if err != nil || len(models) != 2 || models[0].ID != "m" || models[0].Name != "Model" || !models[0].SupportsImages || !models[0].Reasoning {
		t.Fatal(models, err)
	}
	q, err := c.CLIQuota(t.Context(), p.ID)
	if err != nil || !q.Supported || q.Plan != "Pro" || len(q.Windows) != 1 || q.Windows[0] != (CLIQuotaWindow{Label: "Daily", UsedPercent: 25, DurationMs: 86400000, ResetsAt: "2026-01-01T00:00:00Z"}) {
		t.Fatal(q, err)
	}
	data, err := json.Marshal(q)
	if err != nil || !strings.Contains(string(data), `"rateLimited":true`) || !strings.Contains(string(data), `"windows":[`) || strings.Contains(string(data), `"pools"`) {
		t.Fatalf("account quota: %s (%v)", data, err)
	}
	t.Run("resume with off only when listed", func(t *testing.T) {
		b, err := a.pinCLI(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		b.Command, b.Runtime = command, p.Args
		for _, tc := range []struct{ id, level, session string }{{"m", "off", "session-off"}, {"m", "", "session"}, {"other", "off", "session"}} {
			id := tc.id
			b.ExternalID = tc.session
			target := &CLITarget{Model: ModelRef{Provider: p.ID, ModelID: id}, ThinkingLevel: tc.level}
			prompt := CLIPrompt{Request: CLIRequest{Target: target, Text: "next"}}
			if _, failure := a.PromptCLI(t.Context(), b, prompt, CLIStream{}, fixtureCLIHooks(&b)); failure != "" {
				t.Fatalf("resume %s: %s", id, failure)
			}
		}
	})
}

func oarFixture(t *testing.T, remote bool, caps, script string) (*Bots, *CLIBinding, CLIPrompt) {
	t.Helper()
	dir := t.TempDir()
	a := coreEngine(t, Config{CLITimeout: 15 * time.Second, OpenUpload: func(_ string, id string) (io.ReadCloser, Attachment, error) {
		if id == "notes" {
			return io.NopCloser(strings.NewReader(id)), Attachment{MimeType: "text/plain"}, nil
		}
		return io.NopCloser(strings.NewReader(id)), Attachment{MimeType: "image/png"}, nil
	}})
	b, err := a.pinCLI(t.Context(), dir)
	if remote {
		a.Catalog.cliRunners = newCLIRunner(t).Runners()
		b, err = a.PinCLITurn(t.Context(), "remote", "bot", 1, CLITarget{RunnerID: "remote", Cwd: dir})
	}
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Runtime = "/bin/sh", "demo"
	target := &CLITarget{Model: ModelRef{Provider: "demo-cli"}, Instructions: "bot instructions"}
	b.bridge = &cliBridge{command: "dex", url: "http://example.invalid", token: "test-value", routing: "bridge enabled"}
	shell := `#!/bin/sh
set -eu
if [ "$0" = installation ]; then
 printf x >> probes
 echo '[{"runtimeId":"demo","installation":{"kind":"available"},"capabilities":` + caps + `}]'
 exit 0
fi
[ "$0 $1" = "run --json" ]
shift
` + script
	// Pass the script as argv[0] to sh. Parallel forks can keep a new executable open for writing.
	for _, name := range []string{"installation", "run"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(shell), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: target.Model.Provider, API: "oar", Command: b.Command, Args: b.Runtime, RunnerID: b.RunnerID, Models: []string{"m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "probes")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("static configuration started a probe")
	}
	return a, &b, CLIPrompt{Request: CLIRequest{Target: target, EntryKind: "dex.user", Text: "hello"}}
}

func TestUserStreamsOARWithImagesAndResumes(t *testing.T) {
	t.Parallel()
	a, b, p := oarFixture(t, false, `{"images":true,"mcpTransports":["stdio","http"]}`, `
[ "$1 $2 $3 $4" = "--model m --effort high" ]
shift 4
if [ "$1" = "--resume" ]; then
 [ "$2" = session ]
 echo '{"kind":"request","sessionId":"session"}'
 echo '{"disposition":{"kind":"handled"}}'
 exit 0
fi
[ "$1" = --mcp-config ]
grep -q '"env":{' "$2"
grep -q '"DEX_MCP_TOKEN":"test-value"' "$2"
if grep -q '"type"' "$2"; then exit 3; fi
[ "$3" = --append-system-prompt-file ]
grep -q 'bridge enabled' "$4"
[ "$5" = --image ]
[ "${6##*/} ${7##*/}" = "image-1.png image-2.png" ]
[ "$(cat "$6")" = first ]
[ "$(cat "$7")" = second ]
[ "$8 $9" = "-- demo" ]
shift 9
[ "$#" = 1 ]
[ "$1" = '-hello world
line two

Attached files:
- /notes.txt

Attached images:
- A
- B' ]
echo '{"kind":"request","sessionId":"session"}'
printf '{"kind":"frame","sessionId":"session","body":{"native":"%070000d","events":' 1
printf '%s\n' '[{"kind":"reasoning","content":{"kind":"text","text":"think"}},{"kind":"text_delta","text":"reply"},{"kind":"tool_call_started","server":"dex","toolName":"read","tool":"mcp","callId":"1","input":"{\u0022path\u0022:\u0022a\u0022}"},{"kind":"tool_call_input_delta","callId":"1","delta":"{"},{"kind":"tool_call_input_delta","callId":"1","delta":"\u0022path\u0022:2}"},{"kind":"tool_call_input","callId":"1","input":"{\u0022path\u0022:3}"},{"kind":"tool_call_ended","callId":"1","content":[{"type":"text","text":"ok"}],"result":"ok"},{"kind":"usage","usage":{"tokens":{"input":10,"output":2,"cacheRead":3},"context":{"tokens":4,"contextWindow":100}}},{"kind":"turn_ended","outcome":{"kind":"completed"}}]}}'
echo '{"outcome":{"kind":"completed"}}'
`)
	p.Request.Target.Model.ModelID, p.Request.Target.ThinkingLevel = "m", "high"
	p.Request.Text = "-hello world\nline two\n\nAttached files:\n- /a\n- /notes.txt\n- /b"
	p.Request.Attachments = []Attachment{
		{ID: "first", Name: "A", Path: "/a"},
		{ID: "notes", Name: "notes.txt", Path: "/notes.txt"},
		{ID: "second", Name: "B", Path: "/b"},
	}
	var text, thinking string
	var tools []CLIToolUpdate
	var usage ai.Usage
	var metadata CLIUsage
	hooks := fixtureCLIHooks(b)
	hooks.OnContextUsage = func(m CLIUsage) { metadata = m }
	answer, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{
		OnText: func(s string) {
			if b.ExternalID != "session" {
				t.Error("unconfirmed session")
			}
			text += s
		},
		OnThinking: func(s string) { thinking += s },
		OnTool:     func(u CLIToolUpdate) { tools = append(tools, u) },
		OnUsage:    func(u ai.Usage) { usage = u },
	}, hooks)
	if failure != "" || answer != "reply" || text != answer || thinking != "think" || usage.TotalTokens != 12 || usage.Input != 7 || metadata.Used != 4 {
		t.Fatalf("%q %q %q %q %+v %+v", answer, failure, text, thinking, usage, metadata)
	}
	if len(tools) != 4 || tools[0].Name != "mcp__dex__read" || tools[3].Status != "completed" || tools[3].Output == nil || *tools[3].Output != "ok" {
		t.Fatalf("tools: %+v", tools)
	}
	for i, want := range []any{"a", float64(2), float64(3)} {
		args, _ := tools[i].Input.(map[string]any)
		if args["path"] != want {
			t.Fatal(tools)
		}
	}
	p.Request.Text, p.Request.Attachments = "next", nil
	if _, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, hooks); failure != "" {
		t.Fatal(failure)
	}
	if data, err := os.ReadFile(filepath.Join(b.Cwd, "probes")); err != nil || string(data) != "x" {
		t.Fatal(string(data), err)
	}
}

func TestUserGetsOARRootAnswerAfterChildFailure(t *testing.T) {
	t.Parallel()
	a, b, p := oarFixture(t, false, "{}", `
echo '{"kind":"request","sessionId":"root"}'
echo '{"kind":"frame","sessionId":"child","agentPath":[],"body":{"events":[{"kind":"text_delta","text":"child"},{"kind":"turn_ended","outcome":{"kind":"failed","reason":"child failed"}}]}}'
echo '{"kind":"frame","sessionId":"root","agentPath":["child"],"body":{"events":[{"kind":"text_delta","text":"nested"}]}}'
echo '{"kind":"frame","sessionId":"root","body":{"events":[{"kind":"text_delta","text":"answer"},{"kind":"turn_ended","outcome":{"kind":"completed"}}]}}'
echo '{"outcome":{"kind":"completed"}}'
`)
	var text string
	answer, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{OnText: func(s string) { text += s }}, fixtureCLIHooks(b))
	if failure != "" || answer != "answer" || text != answer || b.ExternalID != "root" {
		t.Fatalf("answer=%q stream=%q session=%q failure=%q", answer, text, b.ExternalID, failure)
	}
}

func TestUserRetriesOARAfterOpenFailure(t *testing.T) {
	t.Parallel()
	a, b, p := oarFixture(t, false, `{"mcpTransports":["stdio"],"refusedSessionOptions":{"mcpServers":"unsupported","appendSystemPrompt":"unsupported"}}`, `
[ "$1 $2" = "-- demo" ]
printf '%s' "$3" | grep -q 'Do not start background work'
if [ ! -f retry ]; then
 touch retry
 printf '%09000d session did not open\nhttp://example.invalid test-value\n' 0 >&2
 exit 7
fi
echo '{"kind":"frame","sessionId":"retry","body":{"events":[]}}'
echo '{"outcome":{"kind":"completed"}}'
`)
	hooks := fixtureCLIHooks(b)
	_, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, hooks)
	if !strings.Contains(failure, "session did not open") || strings.ContainsAny(failure, "\r\n") || strings.Contains(failure, "test-value") || strings.Contains(failure, "example.invalid") || len(failure) > 360 || b.ProcessGroup != 0 {
		t.Fatalf("failure=%q", failure)
	}
	if _, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, fixtureCLIHooks(b)); failure != "" || b.ExternalID != "retry" {
		t.Fatal(failure)
	}
}

func TestUserKeepsOARInstructionsAcrossResumeAndReplacement(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"file", "inline"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			caps := `{"mcpTransports":["stdio"],"refusedSessionOptions":{"mcpServerCredentials":"unsupported"}}`
			if mode == "inline" {
				caps = `{"refusedSessionOptions":{"appendSystemPrompt":"unsupported"}}`
			}
			a, b, p := oarFixture(t, false, caps, `
if [ "$1" = --resume ]; then
 shift 2
 resume=yes
fi
if [ "$1" = --mcp-config ]; then
 dir=$(dirname "$2")
 grep -Fq '"--token-file","'"$dir"'/token"' "$2"
 ! grep -Eq 'test-value|"env"|"headers"' "$2" || exit 3
 [ "$(cat "$dir/token")" = test-value ]
 if [ -f last ]; then [ "$(cat last)" != "$dir" ] && [ ! -e "$(cat last)" ] || exit 4; fi
 printf %s "$dir" > last
 shift 2
elif [ "$1" = --append-system-prompt-file ]; then
 echo "missing file bridge" >&2
 exit 5
fi
if [ "${resume:-}" = yes ]; then
 if [ -f refuse ]; then echo 'demo session did not open: missing session' >&2; exit 1; fi
fi
if [ "$1" = --append-system-prompt-file ]; then
 grep -q 'instructions' "$2"
else
 case "$3" in
  same) ;;
  *same) exit 2;;
  *changed) printf '%s' "$3" | grep -q 'Updated Bot Instructions';;
  *) printf '%s' "$3" | grep -q '\[Bot Instructions\]';;
 esac
fi
echo '{"kind":"request","sessionId":"saved"}'
echo '{"outcome":{"kind":"completed"}}'
`)
			writes := 0
			hooks := fixtureCLIHooks(b)
			hooks.OnInstructions = func(hash string) { writes++; b.InstructionsHash = hash }
			for _, step := range []struct {
				text   string
				writes int
			}{{"first", 1}, {"same", 1}, {"changed", 2}, {"reopen", 3}} {
				text := step.text
				switch text {
				case "changed":
					p.Request.Target.Instructions = "new instructions"
				case "reopen":
					if err := os.WriteFile(filepath.Join(b.Cwd, "refuse"), nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				p.Request.Text = text
				if _, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, hooks); failure != "" || writes != step.writes {
					t.Fatalf("%s: %s (%d instruction writes)", text, failure, writes)
				}
			}
		})
	}
}

func TestUserNeedsAnAvailableBridgeForAnotherRunner(t *testing.T) {
	t.Parallel()
	// Given a project on a different Runner and an unavailable transport.
	for _, tc := range []struct {
		name, caps string
		remote     bool
	}{
		{"old agent", `{"mcpTransports":["stdio"],"refusedSessionOptions":{"mcpServerCredentials":"unsupported"}}`, true},
		{"HTTP only", `{"mcpTransports":["http"],"refusedSessionOptions":{"mcpServerCredentials":"unsupported"}}`, false},
		{"servers refused", `{"mcpTransports":["stdio"],"refusedSessionOptions":{"mcpServers":"unsupported"}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, b, p := oarFixture(t, tc.remote, tc.caps, `touch started
[ "$1" = --append-system-prompt-file ]
echo '{"kind":"request","sessionId":"unbridged"}'
echo '{"outcome":{"kind":"completed"}}'`)
			other := *b
			other.project = CLIToolProject{RunnerID: "other", Remote: true}
			// When the user sends a prompt, Dex rejects it before starting the CLI.
			_, failure := a.PromptCLI(t.Context(), other, p, CLIStream{}, fixtureCLIHooks(&other))
			if !strings.Contains(failure, "Dex MCP bridge") || tc.remote && !strings.Contains(failure, "dex-agent") {
				t.Fatal(failure)
			}
			if _, err := os.Stat(filepath.Join(b.Cwd, "started")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected launch", err)
			}
			if _, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, fixtureCLIHooks(b)); failure != "" || b.ExternalID != "unbridged" {
				t.Fatalf("same Runner: %s", failure)
			}
		})
	}
}

func TestUserCancelsOARAndRemovesPrivateFiles(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"local", "remote"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			a, b, p := oarFixture(t, host == "remote", `{"mcpTransports":["http"]}`, `
[ "$1" = --mcp-config ]
grep -q '"Authorization":"Bearer test-value"' "$2"
grep -q '"type":"http"' "$2"
printf '%s' "$2" > config-path
trap 'exit 0' TERM
echo '{"kind":"frame","sessionId":"opened","body":{"events":[{"kind":"text_delta","text":"ready"}]}}'
while :; do sleep 0.1; done
`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var dir string
			_, failure := a.PromptCLI(ctx, *b, p, CLIStream{OnText: func(string) {
				defer cancel()
				data, err := os.ReadFile(filepath.Join(b.Cwd, "config-path"))
				if err != nil {
					t.Error(err)
					return
				}
				dir = filepath.Dir(string(data))
				if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
					t.Errorf("directory %v %v", info, err)
				}
				if info, err := os.Stat(string(data)); err != nil || info.Mode().Perm() != 0600 {
					t.Errorf("config %v %v", info, err)
				}
			}}, fixtureCLIHooks(b))
			if dir == "" || failure == "" || b.ProcessGroup != 0 {
				t.Fatalf("dir=%q failure=%q", dir, failure)
			}
			if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("temporary directory still exists: %v", err)
			}
		})
	}
}

func TestUserSeesOARDiscoveryFailuresAndUnsupportedQuota(t *testing.T) {
	t.Parallel()
	c := newCatalog(false)
	defer c.Close()
	command := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(command, []byte(`#!/bin/sh
case "$1 $2" in
"installation missing") echo '[{"runtimeId":"missing","installation":{"kind":"not_found"}}]';;
"installation outdated") echo '[{"runtimeId":"outdated","installation":{"kind":"unsupported","reason":"upgrade required"}}]';;
"installation demo") echo '[{"runtimeId":"demo","installation":{"kind":"available"}}]';;
"models demo") echo '[{"runtimeId":"demo","models":{"kind":"unauthenticated"}}]';;
"account usage") case "$3" in
demo) echo '[{"runtimeId":"demo","accountUsage":{"kind":"unsupported"}}]';;
empty) echo '[{"runtimeId":"empty","accountUsage":{"kind":"available"}}]';;
login) echo '[{"runtimeId":"login","accountUsage":{"kind":"reauth_required"}}]';;
esac;;
*) echo '[]';;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	p := ProviderSettings{ID: "test", Command: command, API: "oar", Args: "demo", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	if q, err := c.CLIQuota(t.Context(), p.ID); err != nil || q.Supported || len(q.Windows) != 0 {
		t.Fatal(q, err)
	}
	for _, runtime := range []string{"empty", "login"} {
		p.Args = runtime
		if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
			t.Fatal(err)
		}
		q, err := c.CLIQuota(t.Context(), p.ID)
		if runtime == "empty" && (err != nil || !q.Supported || q.Windows == nil || len(q.Windows) != 0) {
			t.Fatal(q, err)
		}
		if runtime == "login" && (err == nil || !strings.Contains(err.Error(), "Log in")) {
			t.Fatal(q, err)
		}
	}
	for runtime, want := range map[string]string{"missing": "not_found", "outdated": "upgrade required", "demo": "Log in", "invalid": "Invalid OAR"} {
		p.Args = runtime
		if _, err := c.ListProviderModels(t.Context(), p); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", runtime, err)
		}
	}
}

func TestUserDiscardsOARSessionOnTurnFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, ending, want string }{
		{"no outcome", "echo 'no result' >&2", "no result"},
		{"failed", `echo '{"outcome":{"kind":"failed","reason":"quota exceeded"}}'; exit 1`, "quota exceeded"},
		{"nonzero", `echo '{"outcome":{"kind":"completed"}}'; echo 'exit failure' >&2; exit 1`, "exit failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, b, p := oarFixture(t, false, "{}", `echo '{"kind":"request","sessionId":"kept"}'
`+tc.ending)
			_, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, fixtureCLIHooks(b))
			if !strings.Contains(failure, tc.want) || b.ExternalID != "" || b.ProcessGroup != 0 {
				t.Fatalf("failure=%q session=%q group=%d", failure, b.ExternalID, b.ProcessGroup)
			}
		})
	}
}

func TestUserGetsConfirmedAnswerAfterCLIProviderRemoval(t *testing.T) {
	t.Parallel()
	// Given a queued input with a confirmed answer when the provider disappears.
	ctx := t.Context()
	started, release := make(chan struct{}), make(chan struct{})
	a := coreEngine(t, Config{CLITurn: func(ctx context.Context, r CLIRequest, _ CLIStream) (string, string) {
		if r.RequestID == "active" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return "", "cancelled"
			}
		}
		if r.RequestID == "queued" && r.Target != nil {
			t.Error("removed provider still executable")
		}
		return "saved " + r.RequestID, ""
	}})
	if _, err := a.Catalog.ConfigureAsync(ctx, []ProviderSettings{{ID: "saved", API: "oar", Command: "unused", Args: "demo", Models: []string{"m"}}}); err != nil {
		t.Fatal(err)
	}
	opts := Options{CLI: true, Model: ModelRef{Provider: "saved", ModelID: "m"}}
	ref := coreCreate(t, a, "alpha", opts)
	submit := func(id string) *Submission {
		s, err := a.Submit(ctx, ref, Input{Options: opts, Kind: "message", RequestID: id, Content: "prompt", Origin: "web"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	first := submit("active")
	select {
	case <-started:
	case <-time.After(15 * time.Second):
		t.Fatal("turn never started")
	}
	second := submit("queued")
	// When the next generation starts without its provider.
	_, err := a.Catalog.ConfigureAsync(ctx, nil)
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	coreWait(t, first)
	// Then recovery can return the receipt without dispatching to a model.
	if got := coreWait(t, second); got.Answer != "saved queued" {
		t.Fatalf("missing confirmed answer: %+v", got)
	}
}

func TestUserKeepsInstructionsForOAREvents(t *testing.T) {
	t.Parallel()
	for kind, body := range map[string]string{
		"dex.wake":           "/monitor\nsecond line",
		"dex.session_result": `{"session-result":{"text":"report"}}`,
		"dex.task_wake":      `{"highWaterEntryId":42,"items":[{"output":"note"}]}`,
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			// Given a runtime without system prompt files.
			connected := kind != "dex.wake"
			caps := `{"refusedSessionOptions":{"appendSystemPrompt":"unsupported"}}`
			if connected {
				caps = `{"mcpTransports":["stdio"],"refusedSessionOptions":{"appendSystemPrompt":"unsupported"}}`
			}
			a, b, p := oarFixture(t, false, caps, `
if [ "$1" = --resume ]; then
 echo 'demo session did not open: missing session' >&2
 exit 1
fi
if [ "$1" = --mcp-config ]; then shift 2; fi
printf '%s' "$3" > prompt
echo '{"kind":"request","sessionId":"saved"}'
echo '{"outcome":{"kind":"completed"}}'
`)
			b.SystemEventGuidance = "Respect Stop."
			b.bridge.prompt = "session role " + SystemTurnTrustBoundary
			p.Request.EntryKind, p.Request.Text = kind, body
			hooks := fixtureCLIHooks(b)
			hooks.OnInstructions = func(hash string) { b.InstructionsHash = hash }
			// When the event starts a session or OAR refuses a resume.
			for range 2 {
				if _, failure := a.PromptCLI(t.Context(), *b, p, CLIStream{}, hooks); failure != "" {
					t.Fatal(failure)
				}
				data, err := os.ReadFile(filepath.Join(b.Cwd, "prompt"))
				if err != nil {
					t.Fatal(err)
				}
				// Then the event follows the instructions and retains its exact payload.
				prompt := string(data)
				if strings.Contains(prompt, "session role") != connected || strings.Contains(prompt, "bridge enabled") != connected || strings.Contains(prompt, cliNoDexToolNote) == connected {
					t.Errorf("wrong bridge instructions: %q", prompt)
				}
				if !strings.HasPrefix(prompt, "[Bot Instructions]\n") || !strings.Contains(prompt, "bot instructions") ||
					strings.Count(prompt, SystemTurnTrustBoundary) != 1 || strings.Contains(prompt, "User") ||
					!strings.HasSuffix(prompt, "Current input:\n"+body) || strings.Count(prompt, body) != 1 {
					t.Errorf("wrong event prompt: %q", prompt)
				}
			}
		})
	}
}
