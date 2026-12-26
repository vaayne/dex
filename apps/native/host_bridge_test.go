//go:build !js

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

	"github.com/nsgo-dev/nsgo/updater"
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
		Platform []hostMessage             `json:"platform"`
		Enums    map[string][]string       `json:"enums"`
	}
	if err := json.Unmarshal(read("../../docs/fixtures/host-bridge.json"), &fixture); err != nil {
		t.Fatal(err)
	}

	wantOps := []string{"ready", "unready", "authRequired", "canGoBack", "appearance", "checkAppUpdates", "notify", "badge", "haptic", "mcpOAuth", "revealArtifact", "quickLookArtifact", "previewArtifact", "saveArtifact"}
	ops, samples := map[string]bool{}, map[string]bool{}
	for _, op := range wantOps {
		ops[op] = true
	}
	for _, raw := range fixture.Messages {
		var msg hostMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if ops[msg.Op] {
			if err := json.Unmarshal(raw, &msg, json.RejectUnknownMembers(true)); err != nil {
				t.Fatalf("%s: %v", raw, err)
			}
			samples[msg.Op] = true
		}
	}
	if !maps.Equal(samples, ops) {
		t.Errorf("thin shell samples = %v, want %v", samples, ops)
	}
	for _, op := range []string{"tailRemote", "tailRemoteExternal"} {
		if !slices.ContainsFunc(fixture.Platform, func(msg hostMessage) bool { return msg.Op == op }) {
			t.Errorf("missing platform op %s", op)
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
	var geometry hostCapabilitiesPayload
	for name, detail := range map[string]any{
		"dex-native-command":      new(string),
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
	// Unified Web Surface extension handled by apps/web/src/lib/surface-bridge.ts.
	surfaceEvents := map[string]bool{"dex-native-chat-width": true}
	err = filepath.WalkDir(".", func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			for _, match := range event.FindAllSubmatch(read(path), -1) {
				name := string(match[1])
				if _, ok := fixture.Events[name]; !ok && !surfaceEvents[name] {
					t.Errorf("%s: missing %s", path, name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, option := range appearances {
		keys = append(keys, option.key)
	}
	for name, want := range map[string][]string{
		"appearance": keys,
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
