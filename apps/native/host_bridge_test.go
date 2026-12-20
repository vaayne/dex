package main

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/updater"
	"github.com/recally-io/dex/internal/api"
)

func TestHostBridgeFixture(t *testing.T) {
	t.Parallel()
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var fixture struct {
		Messages []jsontext.Value          `json:"webToHost"`
		Events   map[string]jsontext.Value `json:"hostToWeb"`
		Enums    map[string][]string       `json:"enums"`
	}
	if err := json.Unmarshal(read("../../docs/fixtures/host-bridge.json"), &fixture); err != nil {
		t.Fatal(err)
	}

	// The WebView consumes platform ops before this switch. Legacy ops have no pane handler.
	ops := map[string]bool{}
	for _, raw := range fixture.Messages {
		var msg hostMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		ops[msg.Op] = true
		if msg.Op == "navigationModel" {
			if err := json.Unmarshal(raw, &msg, json.RejectUnknownMembers(true)); err != nil {
				t.Fatal(err)
			}
			if msg.Model == nil || msg.Model.CurrentSessionID != 1 || !slices.Equal(msg.Model.Artifacts, []navigationArtifact{{"doc", "Notes", 2, "default", 1}, {"html", "Report", 3, "default", 2}}) {
				t.Fatalf("artifact sources: %+v", msg.Model)
			}
		}
	}
	cases := map[string]bool{}
	for line := range strings.SplitSeq(string(read("embedded.go")), "\n") {
		if fields, ok := strings.CutPrefix(strings.TrimSpace(line), `case "`); ok {
			for name := range strings.SplitSeq(strings.TrimSuffix(fields, `":`), `", "`) {
				cases[name] = true
			}
		}
	}
	if !maps.Equal(cases, ops) {
		t.Errorf("dispatcher %v, samples %v", cases, ops)
	}
	// Decode samples with the same payload types that the host sends.
	var result nativeOAuthResult
	var geometry hostGeometry
	for name, detail := range map[string]any{
		"dex-native-action":       new(nativeAction),
		"dex-native-geometry":     &geometry,
		"dex-native-navigate":     new(string),
		"dex-native-share":        new(sharedDraft),
		"dex-native-app-info":     new(nativeAppInfo),
		"dex-native-oauth-result": &result,
	} {
		if err := json.Unmarshal(fixture.Events[name], detail, json.RejectUnknownMembers(true)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	encoded, err := json.Marshal(geometry)
	if err != nil {
		t.Fatal(err)
	}
	actual := jsontext.Value(encoded)
	if err := actual.Canonicalize(); err != nil {
		t.Fatal(err)
	}
	sample := fixture.Events["dex-native-geometry"]
	if err := sample.Canonicalize(); err != nil || string(sample) != string(actual) {
		t.Errorf("geometry fields differ: got %s, want %s", actual, sample)
	}
	if result.Nonce == "" || !slices.Contains(fixture.Enums["oauth"], result.Status) {
		t.Errorf("invalid OAuth result sample: %+v", result)
	}
	event := regexp.MustCompile(`\.[sS]end\("(dex-native-[a-z-]+)"`)
	err = filepath.WalkDir(".", func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			for _, match := range event.FindAllSubmatch(read(path), -1) {
				if _, ok := fixture.Events[string(match[1])]; !ok {
					t.Errorf("%s: missing %s", path, match[1])
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		labels := actionLabels(cx)
		if !slices.Equal(slices.Sorted(maps.Keys(labels)), slices.Sorted(slices.Values(fixture.Enums["sessionAction"]))) {
			t.Errorf("menu actions: %v", labels)
		}
		return core.View{}
	})
	var keys []string
	for _, option := range appearances {
		keys = append(keys, option.key)
	}
	for name, want := range map[string][]string{
		"navigationItem": navigationItems,
		"dataAction":     {refreshNavigation},
		"sessionKind":    sessionKinds,
		"sessionCommand": {"fork", "compact", "clear", "markRead"},
		"sessionState":   {string(api.SessionActivityStateAttention), string(api.SessionActivityStateRunning), string(sessionStalledState), string(api.SessionActivityStateQueued), string(api.SessionActivityStateOffline), string(api.SessionActivityStateDone), string(api.SessionActivityStateFailed), string(api.SessionActivityStateIdle)},
		"appearance":     keys,
		"chatWidth":      {chatWidthCentered, chatWidthWide},
		"managed": {
			updaterManagedName(updater.ManagedSelf), updaterManagedName(updater.ManagedPage),
			updaterManagedName(updater.ManagedStore), updaterManagedName(updater.ManagedDevelopment),
			updaterManagedName(updater.ManagedChannel), updaterManagedName(updater.ManagedUnavailable),
		},
		"phase": {updaterPhaseName(updater.PhaseIdle), updaterPhaseName(updater.PhaseDownloading), updaterPhaseName(updater.PhaseInstalling)},
	} {
		if !slices.Equal(fixture.Enums[name], want) {
			t.Errorf("%s: got %v, want %v", name, fixture.Enums[name], want)
		}
	}
}
