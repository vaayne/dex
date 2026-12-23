package pluginhost

import (
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestUserChecksRecentPluginLogsWithoutCredentials(t *testing.T) {
	// Given an active handler with a secret in its context.
	s, err := New(t.Context(), nil, nil, nil, t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	ctx := callContext(t.Context(), "feed", map[string]string{"token": "private-token"}, nil)
	// When the handler logs a message and diagnostic fields.
	const script = `globalThis.dexPlugin = { async poll() {
 await dex.log.info("start");
 await dex.log.warn("private-token",{reason:"private-token", count:2});
 return await dex.log.error("failed");
 }};`
	raw, err := s.execute(ctx, []byte(script), callPoll, []byte("null"), pollTimeout)
	if err != nil || string(raw) != "true" {
		t.Fatalf("logging result %s, %v", raw, err)
	}
	// Then the settings API returns only the named plugin's redacted entries.
	for _, name := range []string{"feed", "other"} {
		response, err := s.ListPluginLogs(ctx, api.ListPluginLogsRequestObject{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		logs := response.(api.ListPluginLogs200JSONResponse)
		if name == "other" {
			if len(logs) != 0 {
				t.Fatal("another plugin can read the log")
			}
			continue
		}
		if len(logs) != 3 || logs[1].Level != "warn" || strings.Contains(logs[1].Message, "private-token") || !strings.Contains(logs[1].Message, `"count":2`) {
			t.Fatalf("unexpected logs %v", logs)
		}
	}
}
