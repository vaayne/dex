package app_test

import (
	"encoding/json/jsontext"
	"net/http"
	"path/filepath"
	"slices"
	"testing"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db"
)

// webhookSource installs and enables the built-in webhook plugin when it is not installed, and
// adds a Source with this routing and secret.
func webhookSource(t *testing.T, d *dex, settings api.PluginSourceSettings, secret string) api.PluginSource {
	t.Helper()
	var list api.PluginList
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	if !slices.ContainsFunc(list.Installed, func(p api.InstalledPlugin) bool { return p.Manifest.Name == "webhook" }) {
		i := slices.IndexFunc(list.Builtins, func(p api.PluginPackageView) bool { return p.Manifest.Name == "webhook" })
		if i < 0 {
			t.Fatal("the webhook plugin is not offered")
		}
		pkg := list.Builtins[i]
		d.must(t, http.MethodPost, pluginSettings, api.InstallPluginJSONBody{Builtin: new("webhook"), Digest: pkg.Digest, Permissions: jsontext.Value(taskJSON(t, pkg.Permissions))}, nil)
		d.must(t, http.MethodPut, pluginSettings+"/webhook/enabled", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	}
	settings.Enabled = true
	if settings.Config == nil {
		settings.Config = api.PluginConfig{}
	}
	var source api.PluginSource
	d.must(t, http.MethodPost, pluginSettings+"/webhook/sources", settings, &source, http.StatusCreated)
	d.must(t, http.MethodPut, pluginSettings+"/webhook/sources/"+source.Id+"/secrets/webhookSecret", map[string]string{"value": secret}, nil, http.StatusNoContent)
	return source
}

// webhookEvent is one event in the wire format of the webhook plugin.
type webhookEvent struct {
	Type       string          `json:"type"`
	ChangeKey  string          `json:"changeKey,omitempty"`
	Objects    []webhookObject `json:"objects"`
	Title      string          `json:"title,omitempty"`
	Content    string          `json:"content,omitempty"`
	SourceURL  string          `json:"sourceUrl,omitempty"`
	OccurredAt string          `json:"occurredAt"`
}

type webhookObject struct {
	Type string `json:"type"`
	Key  string `json:"key"`
}

// deliverWebhook posts a signed event to a webhook Source and expects 204.
func deliverWebhook(t *testing.T, d *dex, source api.PluginSource, secret, delivery string, e webhookEvent) {
	t.Helper()
	if e.OccurredAt == "" {
		e.OccurredAt = "2026-11-21T03:00:00Z"
	}
	signedPluginDelivery(t, d, source.HookPath, secret, delivery, taskJSON(t, e), http.StatusNoContent)
}

// pendingTaskAlerts returns the content of the Task wakes Main has not handled.
func pendingTaskAlerts(t *testing.T, dir string) []string {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	rows, err := conn.QueryContext(t.Context(), `SELECT s.content FROM submissions s JOIN sessions c ON c.id = s.session_id
WHERE c.channel_key = 'main' AND s.kind = 'task_wake' AND s.status = 'pending' ORDER BY s.created_at`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var alerts []string
	for rows.Next() {
		var content string
		if err := rows.Scan(&content); err != nil {
			t.Fatal(err)
		}
		alerts = append(alerts, content)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return alerts
}
