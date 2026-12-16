package engine

import (
	"context"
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
"run --json --model m --effort off --resume session "*|"run --json --model other --resume session "*)
 echo '{"kind":"request","sessionId":"session"}'
 echo '{"outcome":{"kind":"completed"}}';;
"account usage demo --json") echo '[{"runtimeId":"demo","accountUsage":{"kind":"available","plan":"Pro","windows":[{"label":"Daily","usedRatio":0.25,"resetsAt":"2026-01-01T00:00:00Z"}]}}]';;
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
	if modes := c.ACPModes(p.ID); len(modes) != 1 || modes[0].Name != "Full access" || c.ACPCanSteer(p.ID) {
		t.Fatal(modes)
	}
	q, err := c.ACPQuota(t.Context(), p.ID)
	if err != nil || !q.Supported || len(q.Pools) != 1 || len(q.Pools[0].Meters) != 1 || q.Pools[0].Meters[0].UsedPercent == nil || *q.Pools[0].Meters[0].UsedPercent != 25 {
		t.Fatal(q, err)
	}
	if u, err := c.ACPUpdateStatus(t.Context(), p.ID); err != nil || u.Supported {
		t.Fatal(u, err)
	}
	t.Run("resume with off only when listed", func(t *testing.T) {
		b, err := a.PinAcp(t.Context(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		b.Command, b.Args, b.API, b.ProviderID = command, p.Args, p.API, p.ID
		b.ExternalID, b.ThinkingLevel = "session", "off"
		for _, id := range []string{"m", "other"} {
			b.ModelID = id
			if _, failure := runACPFixture(t, a, &b, "next"); failure != "" {
				t.Fatalf("resume %s: %s", id, failure)
			}
		}
	})
}

func oarFixture(t *testing.T, remote bool, caps, script string) (*Bots, *AcpBinding) {
	t.Helper()
	dir := t.TempDir()
	a := coreEngine(t, Config{AcpTimeout: 15 * time.Second, OpenUpload: func(_ string, id string) (io.ReadCloser, Attachment, error) {
		return io.NopCloser(strings.NewReader(id)), Attachment{MimeType: "image/png"}, nil
	}})
	b, err := a.PinAcp(t.Context(), dir)
	if remote {
		a.Catalog.acpRunners = newCLIRunner(t).Runners()
		b, err = a.PinAcpTurn(t.Context(), "remote", "bot", dir)
	}
	if err != nil {
		t.Fatal(err)
	}
	b.Command, b.Args, b.API, b.ProviderID = "/bin/sh", "demo", "oar", "demo-cli"
	b.Instructions = "bot instructions"
	b.DexRouting = "bridge enabled"
	b.MCPServers = []AcpMCPServer{{Name: "dex", Command: "dex", Args: []string{"acp-mcp-bridge"}, Env: []acpMCPEnvVar{{Name: "DEX_MCP_URL", Value: "http://example.invalid"}, {Name: "DEX_MCP_TOKEN", Value: "test-value"}}}}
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
	op, err := a.Catalog.ConfigureAsync(t.Context(), []ProviderSettings{{ID: b.ProviderID, API: b.API, Command: b.Command, Args: b.Args, RunnerID: b.RunnerID, Models: []string{"m"}}})
	if err != nil {
		t.Fatal(err)
	}
	if failures, err := op.Wait(t.Context()); err != nil || len(failures) > 0 {
		t.Fatal(failures, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "probes")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("static configuration started a probe")
	}
	return a, &b
}

func TestUserStreamsOARWithImagesAndResumes(t *testing.T) {
	t.Parallel()
	a, b := oarFixture(t, false, `{"images":true,"mcpTransports":["stdio","http"]}`, `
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
[ "$(cat "$6")" = first ]
[ "$(cat "$7")" = second ]
[ "$8 $9" = "-- demo" ]
shift 9
[ "$#" = 1 ]
[ "$1" = '-hello world
line two

Attached images:
- A
- B' ]
echo '{"kind":"request","sessionId":"session"}'
printf '{"kind":"frame","sessionId":"session","body":{"native":"%070000d","events":' 1
printf '%s\n' '[{"kind":"reasoning","content":{"kind":"text","text":"think"}},{"kind":"text_delta","text":"reply"},{"kind":"tool_call_started","server":"dex","toolName":"read","tool":"mcp","callId":"1","input":"{\u0022path\u0022:\u0022a\u0022}"},{"kind":"tool_call_input_delta","callId":"1","delta":"{"},{"kind":"tool_call_input_delta","callId":"1","delta":"\u0022path\u0022:2}"},{"kind":"tool_call_input","callId":"1","input":"{\u0022path\u0022:3}"},{"kind":"tool_call_ended","callId":"1","content":[{"type":"text","text":"ok"}],"result":"ok"},{"kind":"usage","usage":{"tokens":{"input":10,"output":2,"cacheRead":3},"context":{"tokens":4,"contextWindow":100}}},{"kind":"turn_ended","outcome":{"kind":"completed"}}]}}'
echo '{"outcome":{"kind":"completed"}}'
`)
	b.ModelID, b.ThinkingLevel = "m", "high"
	prompt := AcpPrompt{Handoff: func() string { return "-hello world\nline two\n\nAttached files:\n- /a\n- /b" }, Attachments: []Attachment{{ID: "first", Name: "A", Path: "/a"}, {ID: "second", Name: "B", Path: "/b"}}}
	var text, thinking string
	var tools []AcpToolUpdate
	var usage ai.Usage
	var metadata AcpMetadata
	hooks := fixtureAcpHooks(b)
	hooks.OnMetadata = func(m AcpMetadata) { metadata = m }
	answer, failure := a.PromptAcp(t.Context(), *b, prompt, AcpStream{
		OnText: func(s string) {
			if b.ExternalID != "session" {
				t.Error("unconfirmed session")
			}
			text += s
		},
		OnThinking: func(s string) { thinking += s },
		OnTool:     func(u AcpToolUpdate) { tools = append(tools, u) },
		OnUsage:    func(u ai.Usage) { usage = u },
	}, hooks)
	if failure != "" || answer != "reply" || text != answer || thinking != "think" || usage.TotalTokens != 12 || usage.Input != 7 || metadata.Usage == nil || metadata.Usage.Used != 4 {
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
	if _, failure := runACPFixture(t, a, b, "next"); failure != "" {
		t.Fatal(failure)
	}
	if data, err := os.ReadFile(filepath.Join(b.Cwd, "probes")); err != nil || string(data) != "x" {
		t.Fatal(string(data), err)
	}
}

func TestUserGetsOARRootAnswerAfterChildFailure(t *testing.T) {
	t.Parallel()
	a, b := oarFixture(t, false, "{}", `
echo '{"kind":"request","sessionId":"root"}'
echo '{"kind":"frame","sessionId":"child","agentPath":[],"body":{"events":[{"kind":"text_delta","text":"child"},{"kind":"turn_ended","outcome":{"kind":"failed","reason":"child failed"}}]}}'
echo '{"kind":"frame","sessionId":"root","agentPath":["child"],"body":{"events":[{"kind":"text_delta","text":"nested"}]}}'
echo '{"kind":"frame","sessionId":"root","body":{"events":[{"kind":"text_delta","text":"answer"},{"kind":"turn_ended","outcome":{"kind":"completed"}}]}}'
echo '{"outcome":{"kind":"completed"}}'
`)
	var text string
	answer, failure := runACPFixtureStream(t.Context(), a, b, "hello", AcpStream{OnText: func(s string) { text += s }})
	if failure != "" || answer != "answer" || text != answer || b.ExternalID != "root" {
		t.Fatalf("answer=%q stream=%q session=%q failure=%q", answer, text, b.ExternalID, failure)
	}
}

func TestUserRetriesOARAfterOpenFailure(t *testing.T) {
	t.Parallel()
	a, b := oarFixture(t, false, `{"mcpTransports":["stdio"],"refusedSessionOptions":{"mcpServerCredentials":"unsupported","appendSystemPrompt":"unsupported"}}`, `
[ "$1 $2" = "-- demo" ]
printf '%s' "$3" | grep -q 'Do not start background work'
if [ ! -f retry ]; then
 touch retry
 printf '%09000d session did not open\ntest-value\n' 0 >&2
 exit 7
fi
echo '{"kind":"frame","sessionId":"retry","body":{"events":[]}}'
echo '{"outcome":{"kind":"completed"}}'
`)
	hooks := fixtureAcpHooks(b)
	var seen int64
	hooks.SetInput = func(_ context.Context, id int64) error { seen = id; return nil }
	hooks.ReleaseCreation = func(context.Context) error { b.CreationStarted = false; return nil }
	p := AcpPrompt{Text: "hello", UserMessage: true, InputID: 9, SeenInput: 4}
	_, failure := a.PromptAcp(t.Context(), *b, p, AcpStream{}, hooks)
	if !strings.Contains(failure, "session did not open") || strings.ContainsAny(failure, "\r\n") || strings.Contains(failure, "test-value") || len(failure) > 360 || seen != 4 || b.CreationStarted || b.ProcessGroup != 0 {
		t.Fatalf("failure=%q seen=%d", failure, seen)
	}
	if _, failure := a.PromptAcp(t.Context(), *b, p, AcpStream{}, hooks); failure != "" || b.ExternalID != "retry" || seen != 9 {
		t.Fatal(failure, seen)
	}
}

func TestUserCancelsOARAndRemovesPrivateFiles(t *testing.T) {
	t.Parallel()
	for _, host := range []string{"local", "remote"} {
		t.Run(host, func(t *testing.T) {
			t.Parallel()
			a, b := oarFixture(t, host == "remote", `{"mcpTransports":["http"]}`, `
[ "$1" = --mcp-config ]
grep -q '"Authorization":"Bearer test-value"' "$2"
grep -q '"type":"http"' "$2"
printf '%s' "$2" > config-path
trap 'exit 0' TERM
echo '{"kind":"frame","sessionId":"opened","body":{"events":[{"kind":"text_delta","text":"ready"}]}}'
read -r line
`)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var dir string
			_, failure := runACPFixtureStream(ctx, a, b, "hello", AcpStream{OnText: func(string) {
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
			}})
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
"account usage") echo '[{"runtimeId":"demo","accountUsage":{"kind":"unsupported"}}]';;
*) echo '[]';;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	p := ProviderSettings{ID: "test", Command: command, API: "oar", Args: "demo", Models: []string{"m"}}
	if _, err := c.ConfigureAsync(t.Context(), []ProviderSettings{p}); err != nil {
		t.Fatal(err)
	}
	if q, err := c.ACPQuota(t.Context(), p.ID); err != nil || q.Supported || len(q.Pools) != 0 {
		t.Fatal(q, err)
	}
	for runtime, want := range map[string]string{"missing": "not_found", "outdated": "upgrade required", "demo": "Log in", "invalid": "Invalid OAR"} {
		p.Args = runtime
		if _, err := c.ListProviderModels(t.Context(), p); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", runtime, err)
		}
	}
}

func TestUserKeepsConfirmedOARSessionOnTurnFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, ending, want string }{
		{"no outcome", "echo 'no result' >&2", "no result"},
		{"failed", `echo '{"outcome":{"kind":"failed","reason":"quota exceeded"}}'; exit 1`, "quota exceeded"},
		{"nonzero", `echo '{"outcome":{"kind":"completed"}}'; echo 'exit failure' >&2; exit 1`, "exit failure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, b := oarFixture(t, false, "{}", `echo '{"kind":"request","sessionId":"kept"}'
`+tc.ending)
			_, failure := runACPFixture(t, a, b, "prompt")
			if !strings.Contains(failure, tc.want) || b.ExternalID != "kept" || b.ProcessGroup != 0 {
				t.Fatalf("failure=%q session=%q group=%d", failure, b.ExternalID, b.ProcessGroup)
			}
		})
	}
}
