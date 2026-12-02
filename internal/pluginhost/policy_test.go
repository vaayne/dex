package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/vmbudget"
)

// The tests in this file do not call t.Parallel, for the same reason as the poll tests.

// policyManifest declares a fetch origin, so the test can show that a policy still cannot fetch.
const policyManifest = `{"apiVersion":1,"name":"%s","version":"1","config":{"schema":{"type":"object"},"secrets":["token"]},
"fetch":{"origins":["%s"]},"trigger":{"webhook":{"maxBody":1024},"objects":["item"],"events":{}}%s}`

// policyScript returns the decision in its config mode, or fails. It tries dex.fetch on its
// declared origin and fails if the call reaches the network.
const policyScript = `globalThis.dexPlugin = {
  webhook() { return { response: { status: 204 }, events: [] }; },
  hooks: { async toolBefore(r) {
    if (r.type !== "toolBefore" || r.botId !== "default" || r.secrets !== undefined || typeof r.arguments !== "object") throw new Error("bad request");
    if (r.caller !== (r.arguments.nested ? "code" : "model")) throw new Error("bad caller");
    let reached = false;
    try { await dex.fetch({ url: "ORIGIN/page/1" }); reached = true; } catch {}
    if (reached) throw new Error("fetch ran");
    const mode = r.config.mode;
    if (mode === "throw") throw new Error("policy failed");
    if (mode === "spin") while (true) {}
    if (mode === "bad") return { decision: "maybe" };
    if (mode === "long") return { decision: "ask", reason: "x".repeat(501) };
    return { decision: mode, reason: r.config.name + " checks " + r.tool + "." };
  } },
};`

const policyHooks = `,"hooks":["toolBefore"],"toolBefore":{"tools":["notes_file","bash"]}`

func (h *pollHost) installPolicy(name, mode string) {
	h.t.Helper()
	h.install(fmt.Sprintf(policyManifest, name, h.feed.srv.URL, policyHooks), strings.ReplaceAll(policyScript, "ORIGIN", h.feed.srv.URL))
	h.setPolicy(name, mode)
	h.must(h.SetPluginEnabled(h.t.Context(), api.SetPluginEnabledRequestObject{Name: name, Body: &api.SetPluginEnabledJSONRequestBody{Enabled: true}}))
}

func (h *pollHost) setPolicy(name, mode string) {
	h.t.Helper()
	h.must(h.SetPluginConfig(h.t.Context(), api.SetPluginConfigRequestObject{Name: name, Body: &api.PluginConfig{"mode": mode, "name": name}}))
}

func (h *pollHost) check(ctx context.Context, tool string, nested bool) ToolDecision {
	h.t.Helper()
	d, err := h.CheckTool(ctx, ToolCheck{BotID: "default", Tool: tool, Arguments: map[string]any{"command": "ls", "nested": nested}, Nested: nested})
	if err != nil {
		h.t.Fatal(err)
	}
	return d
}

func TestUserToolPoliciesDecideTogetherAndEveryFailureDenies(t *testing.T) {
	h := newPollHost(t)
	// Given no policy, a call is allowed.
	if d := h.check(t.Context(), "bash", false); d.Decision != Allow || d.Binding != nil {
		t.Fatalf("without a policy: %+v", d)
	}

	// Given two policies for bash. An ask and an allow ask the Owner.
	h.installPolicy("alpha", Ask)
	h.installPolicy("beta", Allow)
	if d := h.check(t.Context(), "bash", false); d.Decision != Ask || d.Reason != "alpha checks bash." || d.Binding != nil {
		t.Fatalf("ask and allow: %+v", d)
	}
	if d := h.check(t.Context(), "bash", true); d.Decision != Ask {
		t.Fatalf("a nested call: %+v", d)
	}
	// A tool that no policy names is allowed.
	if d := h.check(t.Context(), "read", false); d.Decision != Allow {
		t.Fatalf("an unnamed tool: %+v", d)
	}

	// When one policy denies, fails, runs too long, or returns an invalid decision, the call is denied.
	for _, c := range []struct{ mode, reason string }{
		{Deny, "The tool policy beta denied the call. beta checks bash."},
		{"throw", "The tool policy beta failed"},
		{"spin", "The tool policy beta failed"},
		{"bad", "The tool policy beta returned an invalid decision."},
		{"long", "The tool policy beta returned an invalid decision."},
	} {
		h.setPolicy("beta", c.mode)
		if d := h.check(t.Context(), "bash", false); d.Decision != Deny || !strings.HasPrefix(d.Reason, c.reason) || !strings.HasSuffix(d.Reason, toolNotRun) {
			t.Fatalf("%s: %+v", c.mode, d)
		}
	}

	// When the Owner disables a policy, it does not decide.
	h.must(h.SetPluginEnabled(t.Context(), api.SetPluginEnabledRequestObject{Name: "beta", Body: &api.SetPluginEnabledJSONRequestBody{Enabled: false}}))
	if d := h.check(t.Context(), "bash", false); d.Decision != Ask {
		t.Fatalf("with a disabled deny: %+v", d)
	}
	// Then no policy reached the network.
	if seen := h.feed.seen(); len(seen) != 0 {
		t.Fatalf("a policy fetched %v", seen)
	}
}

func TestUserToolPolicyDeniesWhenTheVMBudgetIsFullAndStopsWithTheCall(t *testing.T) {
	h := newPollHost(t)
	h.installPolicy("alpha", Allow)

	// Given that all VM slots are in use, the call is denied.
	var releases []func()
	for range 4 {
		release, err := vmbudget.AcquireWorker()
		if err != nil {
			t.Fatal(err)
		}
		releases = append(releases, release)
	}
	d := h.check(t.Context(), "bash", false)
	for _, release := range releases {
		release()
	}
	if d.Decision != Deny || !strings.Contains(d.Reason, "VM slots are busy") {
		t.Fatalf("a full budget: %+v", d)
	}

	// When the call stops while a policy runs, the check fails, so the call does not run.
	h.setPolicy("alpha", "spin")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err := h.CheckTool(ctx, ToolCheck{BotID: "default", Tool: "bash", Arguments: map[string]any{}})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a stopped call: %v", err)
	}
}

func TestUserToolPolicyBindsAPluginToolToThePluginAndSourceState(t *testing.T) {
	h := newPollHost(t)
	h.install(strings.Replace(toolManifest, "%s", `[{"name":"file","description":"File a ticket.","parameters":{"type":"object","properties":{"title":{"type":"string"}}}}]`, 1), toolScript)
	h.must(h.SetPluginEnabled(t.Context(), api.SetPluginEnabledRequestObject{Name: "notes", Body: &api.SetPluginEnabledJSONRequestBody{Enabled: true}}))
	h.installPolicy("alpha", Ask)
	created, err := h.CreatePluginSource(t.Context(), api.CreatePluginSourceRequestObject{Name: "notes", Body: &api.PluginSourceSettings{Name: "Notes", Enabled: true, Config: api.PluginConfig{}, TaskBotId: "default"}})
	if err != nil {
		t.Fatal(err)
	}
	source := api.PluginSource(created.(api.CreatePluginSource201JSONResponse))
	bind := func(sourceID string) ToolBinding {
		t.Helper()
		d, err := h.CheckTool(t.Context(), ToolCheck{BotID: "default", Tool: "notes_file", Arguments: map[string]any{"sourceId": sourceID}})
		if err != nil || d.Decision != Ask || d.Binding == nil {
			t.Fatalf("decision: %+v %v", d, err)
		}
		return *d.Binding
	}

	// Given a call with a Source of the plugin, the binding names the plugin and the Source state.
	first := bind(source.Id)
	if first.Plugin != "notes" || first.Digest == "" || first.SourceID != source.Id || first.SourceGeneration == 0 {
		t.Fatalf("binding: %+v", first)
	}
	// A Source of another plugin is not part of the binding.
	if other := bind(h.source.Id); other.SourceID != "" || other.Generation != first.Generation {
		t.Fatalf("binding with a Source of another plugin: %+v", other)
	}

	// When the Owner changes the plugin config, the binding changes.
	h.must(h.SetPluginConfig(t.Context(), api.SetPluginConfigRequestObject{Name: "notes", Body: &api.PluginConfig{}}))
	if next := bind(source.Id); next.Generation == first.Generation && next.SourceGeneration == first.SourceGeneration {
		t.Fatalf("a config change kept the binding: %+v", next)
	}
}

func TestOwnerInstallsOnlyToolPoliciesWithAHandlerAndValidTools(t *testing.T) {
	h := newPollHost(t)
	manifest := func(extra string) string { return fmt.Sprintf(policyManifest, "alpha", h.feed.srv.URL, extra) }
	var many []string
	for i := range 33 {
		many = append(many, fmt.Sprintf(`"t%d"`, i))
	}
	// Given manifests with invalid policy declarations, Dex rejects them before it runs the script.
	for _, bad := range []string{
		`,"toolBefore":{"tools":["bash"]}`,
		`,"hooks":["toolBefore"]`,
		`,"hooks":["toolBefore"],"toolBefore":{"tools":[]}`,
		`,"hooks":["toolBefore"],"toolBefore":{"tools":["bash","bash"]}`,
		`,"hooks":["toolBefore"],"toolBefore":{"tools":["bad name"]}`,
		`,"hooks":["toolBefore"],"toolBefore":{"tools":[` + strings.Join(many, ",") + `]}`,
	} {
		if _, err := h.inspect(manifest(bad), policyScript); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: want an invalid package, got %v", bad, err)
		}
	}

	// When the script has no toolBefore function, install fails.
	pkg, err := h.inspect(manifest(policyHooks), toolScript)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.InstallPlugin(t.Context(), pkg); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a missing toolBefore function must fail the install: %v", err)
	}

	// Then the tools of a valid policy are part of the permissions that the Owner confirms.
	pkg, err = h.inspect(manifest(policyHooks), policyScript)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(pkg.Body.Permissions), `"toolPolicies":["notes_file","bash"]`) {
		t.Fatalf("permissions: %s", pkg.Body.Permissions)
	}
	unconfirmed := *pkg.Body
	unconfirmed.Permissions = []byte(strings.Replace(string(pkg.Body.Permissions), `"toolPolicies":["notes_file","bash"]`, `"toolPolicies":["bash"]`, 1))
	if _, err := h.InstallPlugin(t.Context(), api.InstallPluginRequestObject{Body: &unconfirmed}); !errors.Is(err, ErrConflict) {
		t.Fatalf("an unconfirmed policy must fail the install: %v", err)
	}
}
