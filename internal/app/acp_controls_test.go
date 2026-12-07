package app_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/app"
	"github.com/recally-io/dex/internal/engine"
)

func acpV1ControlsFixture() string {
	return strings.NewReplacer(
		acpFixtureHello, `"protocolVersion":1,"agentCapabilities":{"sessionCapabilities":{"resume":{}}}`,
		`"configId":`, `"id":`,
		`      printf '{"jsonrpc":"2.0","id":%s,"result":{"messageId":"user"}}\n' "$next"`, `      :`,
		`      update '{"sessionUpdate":"state_update","state":"idle","stopReason":"end_turn"}' ;;`,
		`      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$next" ;;`,
	).Replace(acpSessionCLI)
}

func TestUserSeesAcpSteerCapabilityFromTheBindingBeforeDiscovery(t *testing.T) {
	t.Parallel()
	for _, probeV2 := range []bool{true, false} {
		t.Run(fmt.Sprintf("discovery-v2-%t", probeV2), func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			bin := t.TempDir()
			probe, runtime := acpSessionCLI, acpV1ControlsFixture()
			if !probeV2 {
				probe, runtime = runtime, probe
			}
			for name, script := range map[string]string{"probe": probe, "runtime": runtime} {
				if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			registerAcpFixtureCLI(t, d, "mixed-versions", fmt.Sprintf(`#!/bin/sh
if [ -f acp-runtime ]; then exec %q "$@"; fi
exec %q "$@"
`, filepath.Join(bin, "runtime"), filepath.Join(bin, "probe")))
			project := t.TempDir()
			writeFile(t, filepath.Join(project, "acp-runtime"), "")
			id := newMachineACPSession(t, d, "", project)
			check := func(want bool) {
				t.Helper()
				var session api.Session
				d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &session)
				if session.AcpCanSteer == nil || *session.AcpCanSteer != want {
					t.Fatalf("acpCanSteer = %v, want %t", session.AcpCanSteer, want)
				}
			}
			check(probeV2)
			d.send(t, id, "first")
			d.watch(t, id).until(t, "ACP turn ended", answeredWith("first"))
			check(!probeV2)
		})
	}
}

func TestUserRetriesOnlyAcpInputsThatDidNotExecute(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, marker, text, reason string
		version                    int
		safe                       bool
	}{
		{"setup", "acp-login-required", "first", "Log in to the CLI on the Dex host. Then send a new message.", 2, true},
		{"v2 rejection", "acp-reject-prompt", "first", acpRejected, 2, true},
		{"v1 error", "acp-reject-prompt", "first", "The CLI returned an error for the prompt. Earlier work may have changed the project. Check the project before sending a new message.", 1, false},
		{"disconnect", "", "disconnect", engine.AcpUnknownOutcome, 2, false},
		{"idle limit", "", "hold-idle", "The CLI sent no output for 30 minutes. Dex stopped it. Earlier work may have changed the project. Check the project before sending a new message.", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			d := startDexWith(t, app.Config{DataDir: t.TempDir(), AcpTimeout: 2 * time.Second})
			fixture := acpSessionCLI
			if tc.version == 1 {
				fixture = acpV1ControlsFixture()
			}
			registerAcpFixtureCLI(t, d, "proof-cli", fixture)
			project := t.TempDir()
			if tc.marker != "" {
				writeFile(t, filepath.Join(project, tc.marker), "")
			}
			id := newMachineACPSession(t, d, "", project)
			requestID := d.send(t, id, tc.text)
			waitACPFailure(t, d, requestID, tc.reason)
			w := d.watch(t, id)
			w.until(t, "ACP error", func(tr *transcript) bool {
				return !tr.running && lastItem(tr).Kind == "error"
			})
			check := func(got item) {
				t.Helper()
				if tc.safe {
					if got.Failure == "" || got.Retryable == nil || !*got.Retryable || got.RetryInputID != requestID {
						t.Fatalf("expected retry proof for %s: %+v", requestID, got)
					}
				} else if got.Retryable != nil && *got.Retryable || got.RetryInputID != "" {
					t.Fatalf("unsafe input can retry: %+v", got)
				}
			}
			check(lastItem(&w.tr))
			var history struct {
				Items []item `json:"items"`
			}
			d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d/history?before=9007199254740991", id), nil, &history)
			if len(history.Items) == 0 || history.Items[len(history.Items)-1].Kind != "error" {
				t.Fatalf("failure missing from history: %+v (live: %+v)", history.Items, w.tr.items)
			}
			check(history.Items[len(history.Items)-1])
			if tc.name != "v2 rejection" {
				return
			}
			d.must(t, http.MethodPost, sessionPath(id, "continue"), map[string]string{"id": uuid.NewV7().String()}, nil, http.StatusForbidden)
			if err := os.Remove(filepath.Join(project, tc.marker)); err != nil {
				t.Fatal(err)
			}
			if fresh := d.send(t, id, tc.text); fresh == requestID {
				t.Fatal("explicit retry reused the failed request")
			}
			w.until(t, "new submission answered", answeredWith(tc.text))
		})
	}
}
