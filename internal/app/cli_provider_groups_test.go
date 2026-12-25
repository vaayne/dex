package app_test

import (
	"encoding/json/v2"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func TestUserSavesProviderGroup(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	registerCLIProvider(t, d)
	d.must(t, http.MethodPut, "/api/settings/providers/other-cli", map[string]string{"api": "oar", "args": "demo"}, nil)
	const path = "/api/settings/provider-groups"
	groups := []map[string]any{{"runtime": "demo", "members": []string{"other-cli", cliProviderID}}}
	d.must(t, http.MethodPut, path, groups, nil, http.StatusNoContent)

	var view api.Settings
	d.must(t, http.MethodGet, "/api/settings", nil, &view)
	if len(view.ProviderGroups) != 1 || len(view.ProviderGroups[0].Members) != 2 ||
		view.ProviderGroups[0].Members[0] != "other-cli" || view.ProviderGroups[0].Threshold != 95 {
		t.Fatalf("saved group = %+v", view.ProviderGroups)
	}
	for _, tc := range []struct{ value, status int }{
		{0, http.StatusBadRequest},
		{1, http.StatusNoContent},
		{100, http.StatusNoContent},
		{101, http.StatusBadRequest},
	} {
		groups[0]["threshold"] = tc.value
		d.must(t, http.MethodPut, path, groups, nil, tc.status)
		if tc.status == http.StatusNoContent {
			d.must(t, http.MethodGet, "/api/settings", nil, &view)
			if got := view.ProviderGroups[0].Threshold; got != tc.value {
				t.Fatalf("saved threshold = %d, want %d", got, tc.value)
			}
		}
	}
	delete(groups[0], "threshold")
	groups[0]["members"] = []string{cliProviderID, cliProviderID}
	d.must(t, http.MethodPut, path, groups, nil, http.StatusBadRequest)
	groups[0]["members"] = []string{cliProviderID, "missing"}
	d.must(t, http.MethodPut, path, groups, nil, http.StatusBadRequest)
	d.must(t, http.MethodDelete, "/api/settings/providers/other-cli", nil, nil)
	d.must(t, http.MethodGet, "/api/settings", nil, &view)
	if len(view.ProviderGroups) != 0 {
		t.Fatalf("group after deleting one of two providers = %+v", view.ProviderGroups)
	}
}

func TestUserMovesOARTurnsBetweenProviderGroupRunners(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	for _, tc := range []struct {
		name, quota, want string
	}{
		{"94 percent", `{"kind":"available","windows":[{"usedRatio":0.94}]}`, cliProviderID},
		{"95 percent", `{"kind":"available","windows":[{"usedRatio":0.95}]}`, "group-mini"},
		{"100 percent in second window", `{"kind":"available","windows":[{"usedRatio":0.94},{"usedRatio":1}]}`, "group-mini"},
		{"rate limited", `{"kind":"available","rateLimited":true}`, "group-mini"},
		{"reset", `{"kind":"available","windows":[{"usedRatio":1,"resetsAt":"2000-01-01T00:00:00Z"}]}`, cliProviderID},
		{"account limited after model reset", `{"kind":"available","rateLimited":true,"windows":[{"usedRatio":1,"resetsAt":"2000-01-01T00:00:00Z"},{"usedRatio":0.2}]}`, "group-mini"},
		{"unknown", "null", cliProviderID},
		{"unsupported model", "null", cliProviderID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			project, log := t.TempDir(), t.TempDir()
			local := writeTestDexOAR(t, groupOARFixture(t, tc.quota, filepath.Join(log, "local")))
			d := startDexWith(t, app.Config{DataDir: t.TempDir(), DexOARScript: local})
			m := startGroupRunner(t, d, log, `{"kind":"available","windows":[{"usedRatio":0.2}]}`, tc.name == "unsupported model")
			saveGroupProviders(t, d, m)
			if tc.name == "unsupported model" {
				setTestGroup(t, d, 95, "group-mini", cliProviderID)
			} else {
				setTestGroup(t, d, 95, cliProviderID, "group-mini")
			}
			id := newMachineCLISession(t, d, "local", project)
			assertTurn := func(message, provider string) {
				t.Helper()
				req := d.send(t, id, message)
				d.waitSettled(t, id)
				receipt, err := sqlc.New(sessionDB(t, d)).GetCliAttempt(t.Context(), req)
				if err != nil || !receipt.Answer.Valid || receipt.ProviderID != provider {
					t.Fatalf("turn %q: receipt = %+v, error = %v", message, receipt, err)
				}
				var info api.Session
				d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &info)
				if info.CliProviderId == nil || *info.CliProviderId != provider || info.Cwd != project || info.RunnerId == nil || *info.RunnerId != "local" {
					t.Fatalf("workdir or provider changed incorrectly: %+v", info)
				}
			}
			assertTurn("first context marker", tc.want)
			if tc.name == "95 percent" {
				setTestGroup(t, d, 20, cliProviderID, "group-mini")
				waitCLIFailure(t, d, d.send(t, id, "all accounts skipped"),
					"No OAR provider in the group is available. fixture-cli: Account quota is 95.0% used (threshold 20%); group-mini: Account quota is 20.0% used (threshold 20%)")
				// Removing the group restores ordinary CLI behavior even with a full quota window.
				d.must(t, http.MethodPut, "/api/settings/provider-groups", []any{}, nil, http.StatusNoContent)
				assertTurn("ungrouped context marker", cliProviderID)
			}
			if tc.name != "94 percent" {
				return
			}
			setTestGroup(t, d, 95, "group-mini", cliProviderID)
			assertTurn("second context marker", "group-mini")
			remote := waitTaskFile(t, filepath.Join(log, "mini-prompt"))
			if !strings.Contains(remote, "first context marker") || !strings.Contains(remote, "second context marker") {
				t.Fatalf("remote handoff lacks context: %q", remote)
			}
			setTestGroup(t, d, 95, cliProviderID, "group-mini")
			assertTurn("third context marker", cliProviderID)
			if local := waitTaskFile(t, filepath.Join(log, "local-prompt")); !strings.Contains(local, "second context marker") || !strings.Contains(local, "third context marker") {
				t.Fatalf("local handoff lacks intervening context: %q", local)
			}
		})
	}
}

func TestUserRetriesOnlyCleanOARQuotaRefusals(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("dex-agent cannot run as root")
	}
	project, log := t.TempDir(), t.TempDir()
	local := writeTestDexOAR(t, groupOARFixture(t, "null", filepath.Join(log, "local")))
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), DexOARScript: local})
	m := startGroupRunner(t, d, log, "null", false)
	saveGroupProviders(t, d, m)
	setTestGroup(t, d, 95, "group-mini", cliProviderID)
	q := sqlc.New(sessionDB(t, d))

	for _, tc := range []struct {
		message, failure string
		rerouted         bool
	}{
		{"refuse-quota", "", true},
		{"refuse-close", "close denied", false},
		{"accepted-no-output", "accepted before quota failure", false},
		{"refuse-all", "No OAR provider in the group is available", false},
	} {
		id := newMachineCLISession(t, d, "local", project)
		request := d.send(t, id, tc.message)
		d.waitSettled(t, id)
		attempt, err := q.GetCliAttempt(t.Context(), request)
		if err != nil || (tc.rerouted && (!attempt.Answer.Valid || attempt.ProviderID != cliProviderID)) ||
			(!tc.rerouted && (!attempt.Failure.Valid || !strings.Contains(attempt.Failure.String, tc.failure))) {
			t.Fatalf("%s: receipt = %+v, error = %v", tc.message, attempt, err)
		}
		d.must(t, http.MethodPost, sessionPath(id, "messages"), map[string]string{"id": request, "text": tc.message}, nil, http.StatusAccepted)
		d.waitSettled(t, id)
	}
	// The primary gets one input per turn. The fallback gets only clean refusals.
	if got := waitTaskFile(t, filepath.Join(log, "mini")); got != "refuse-quota\nrefuse-close\naccepted-no-output\nrefuse-all\n" {
		t.Fatalf("primary inputs = %q", got)
	}
	if got := waitTaskFile(t, filepath.Join(log, "local")); got != "refuse-quota\nrefuse-all\n" {
		t.Fatalf("fallback inputs = %q", got)
	}
	if got := waitTaskFile(t, filepath.Join(log, "local-effects")); got != "refuse-quota\n" {
		t.Fatalf("fallback effects = %q", got)
	}
	if got := waitTaskFile(t, filepath.Join(log, "mini-effects")); got != "accepted-no-output\n" {
		t.Fatalf("primary effects = %q", got)
	}
}

func setTestGroup(t *testing.T, d *dex, threshold int, members ...string) {
	t.Helper()
	d.must(t, http.MethodPut, "/api/settings/provider-groups", []map[string]any{
		{"runtime": "demo", "members": members, "threshold": threshold},
	}, nil, http.StatusNoContent)
}

func saveGroupProviders(t *testing.T, d *dex, m *machine) {
	t.Helper()
	d.must(t, http.MethodPut, "/api/settings/providers/"+cliProviderID, map[string]string{"api": "oar", "args": "demo"}, nil)
	d.must(t, http.MethodPut, "/api/settings/providers/group-mini", machineCLIInput(m), nil)
}

func startGroupRunner(t *testing.T, d *dex, log, quota string, omitDefaultModel bool) *machine {
	t.Helper()
	m := enrollMachine(t, d)
	src := groupOARFixture(t, quota, filepath.Join(log, "mini"))
	if omitDefaultModel {
		src = strings.Replace(src, `{ id: "default" }, `, "", 1)
	}
	script := writeTestDexOAR(t, src)
	m.loginPath = writeDexOARNode(t, script, nil) + string(os.PathListSeparator) + os.Getenv("PATH")
	startCLIDexAgent(t, m, d.srv.URL)
	m.waitOnline(d, true)
	return m
}

func groupOARFixture(t *testing.T, quota, log string) string {
	t.Helper()
	logJSON, err := json.Marshal(log)
	if err != nil {
		t.Fatal(err)
	}
	src := strings.Replace(dexoarFixtureScript, "    case \"runtime.models\":", fmt.Sprintf(`
    case "runtime.accountUsage":
      send({ jsonrpc: "2.0", id: req.id, result: { runtimeId: p.runtimeId, accountUsage: %s } });
      return;
    case "runtime.models":`, quota), 1)
	src = strings.Replace(src, `      const text = String(p.text ?? "");`, fmt.Sprintf(`
      const text = String(p.text ?? "");
      const log = %s;
      const message = text.split("\n").at(-1);
      const mini = log.endsWith("/mini");
      fs.appendFileSync(log, message + "\n");
      fs.writeFileSync(log + "-prompt", text);
      if (message === "refuse-all" || (mini && ["refuse-quota", "refuse-close"].includes(message))) {
        active.closeDenied = message === "refuse-close";
        send({ jsonrpc: "2.0", id: req.id, result: { kind: "rejected", code: "runtime_refused", failure: "quota", reason: "fixture quota reached" } });
        return;
      }
      fs.appendFileSync(log + "-effects", message + "\n");
      if (mini && message === "accepted-no-output") {
        send({ jsonrpc: "2.0", id: req.id, result: { kind: "accepted" } });
        send({ jsonrpc: "2.0", method: "session.event", params: { handleId: active.handleId, sessionId: active.sessionId, event: { kind: "turn_ended", outcome: { kind: "failed", failure: "quota", reason: "accepted before quota failure" } } } });
        return;
      }
`, logJSON), 1)
	return strings.Replace(src, "      sessions.delete(p.handleId);", `
      if (active?.closeDenied) {
        send({ jsonrpc: "2.0", id: req.id, error: { code: -32000, message: "close denied" } });
        return;
      }
      sessions.delete(p.handleId);`, 1)
}

func TestUserStartsAnotherTurnAfterIdleOARRunnerDisconnects(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"group fallback", "ungrouped reconnect"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			project, log := t.TempDir(), t.TempDir()
			local := writeTestDexOAR(t, groupOARFixture(t, "null", filepath.Join(log, "local")))
			d := startDexWith(t, app.Config{DataDir: t.TempDir(), DexOARScript: local})
			m := enrollMachine(t, d)
			remote := writeTestDexOAR(t, groupOARFixture(t, "null", filepath.Join(log, "mini")))
			m.loginPath = writeDexOARNode(t, remote, nil) + string(os.PathListSeparator) + os.Getenv("PATH")
			info := outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath}
			m.connectWithInfo(d, info)

			grouped := name == "group fallback"
			runnerID := m.envID
			if grouped {
				saveGroupProviders(t, d, m)
				setTestGroup(t, d, 95, "group-mini", cliProviderID)
				runnerID = "local"
			} else {
				saveMachineCLI(t, d, m, machineCLIInput(m))
			}
			id := newMachineCLISession(t, d, runnerID, project)
			q := sqlc.New(sessionDB(t, d))
			first := d.send(t, id, "history marker from the remote runner")
			d.waitSettled(t, id)
			if receipt, err := q.GetCliAttempt(t.Context(), first); err != nil || !receipt.Answer.Valid {
				t.Fatalf("remote turn: %+v, %v", receipt, err)
			}
			if got := waitTaskFile(t, filepath.Join(log, "mini")); got != "history marker from the remote runner\n" {
				t.Fatalf("remote inputs before disconnect: %q", got)
			}

			m.disconnect()
			m.waitOnline(d, false)
			if !grouped {
				m.connectWithInfo(d, info)
			}
			next := d.send(t, id, "new input after disconnect")
			d.waitSettled(t, id)
			if receipt, err := q.GetCliAttempt(t.Context(), next); err != nil || !receipt.Answer.Valid || receipt.ProviderID != cliProviderID {
				t.Fatalf("new turn: %+v, %v", receipt, err)
			}
			if grouped {
				if got := waitTaskFile(t, filepath.Join(log, "local")); got != "new input after disconnect\n" {
					t.Fatalf("fallback inputs: %q", got)
				}
				prompt := waitTaskFile(t, filepath.Join(log, "local-prompt"))
				if !strings.Contains(prompt, "history marker from the remote runner") {
					t.Fatalf("fallback input lacks remote history: %q", prompt)
				}
				var session api.Session
				d.must(t, http.MethodGet, fmt.Sprintf("/api/bots/default/sessions/%d", id), nil, &session)
				if session.RunnerId == nil || *session.RunnerId != "local" || session.Cwd != project {
					t.Fatalf("workspace changed: %+v", session)
				}
			} else if got := waitTaskFile(t, filepath.Join(log, "mini")); got != "history marker from the remote runner\nnew input after disconnect\n" {
				t.Fatalf("remote inputs after reconnect: %q", got)
			}
		})
	}
}

func TestUserDoesNotRouteToRecreatedProviderDuringQuotaProbe(t *testing.T) {
	t.Parallel()
	project, log := t.TempDir(), t.TempDir()
	marker, release := filepath.Join(log, "probing"), filepath.Join(log, "release")
	src := groupOARFixture(t, `{"kind":"available","windows":[{"usedRatio":0.95}]}`, filepath.Join(log, "local"))
	src = strings.Replace(src, `    case "runtime.accountUsage":`, fmt.Sprintf(`
    case "runtime.accountUsage":
      fs.writeFileSync(%q, "probing");
      while (!fs.existsSync(%q)) Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 10);
`, marker, release), 1)
	d := startDexWith(t, app.Config{DataDir: t.TempDir(), DexOARScript: writeTestDexOAR(t, src)})
	d.must(t, http.MethodPut, "/api/settings/providers/"+cliProviderID, map[string]string{"api": "oar", "args": "demo"}, nil)
	const replaced = "group-mini"
	path := "/api/settings/providers/" + replaced
	d.must(t, http.MethodPut, path, map[string]string{"api": "oar", "args": "demo"}, nil)
	m := enrollMachine(t, d)
	remote := writeTestDexOAR(t, groupOARFixture(t, "null", filepath.Join(log, "mini")))
	m.loginPath = writeDexOARNode(t, remote, nil) + string(os.PathListSeparator) + os.Getenv("PATH")
	m.connectWithInfo(d, outbound.Ready{CLIHostKey: "test-machine", CLIMCPCommand: "dex-agent", CLIMCPURL: d.srv.URL + engine.CLIMCPPath})
	id := newMachineCLISession(t, d, "local", project)
	history := d.send(t, id, "private history marker")
	d.waitSettled(t, id)
	q := sqlc.New(sessionDB(t, d))
	if first, err := q.GetCliAttempt(t.Context(), history); err != nil || !first.Answer.Valid {
		t.Fatalf("initial local turn: %+v, %v", first, err)
	}
	setTestGroup(t, d, 95, cliProviderID, replaced)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })
	request := d.send(t, id, "new private input")
	waitTaskFile(t, marker)
	d.must(t, http.MethodDelete, path, nil, nil)
	d.must(t, http.MethodPut, path, machineCLIInput(m), nil)
	var view api.Settings
	d.must(t, http.MethodGet, "/api/settings", nil, &view)
	if len(view.ProviderGroups) != 0 {
		t.Fatalf("deleted membership was retained: %+v", view.ProviderGroups)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	d.waitSettled(t, id)
	if raw, err := os.ReadFile(filepath.Join(log, "mini-prompt")); !os.IsNotExist(err) {
		t.Fatalf("recreated provider received input or history: %q, %v", raw, err)
	}
	if got, err := q.GetCliAttempt(t.Context(), request); err != nil || !got.Failure.Valid || !strings.Contains(got.Failure.String, "provider group changed") || got.ProviderID != "" {
		t.Fatalf("changed group receipt: %+v, %v", got, err)
	}
}
