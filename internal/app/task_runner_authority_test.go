package app_test

import (
	"net/http"
	"testing"
)

func TestUserNeedsOwnerAuthenticationToConfigureTaskRunner(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	for _, config := range []map[string]any{
		{"enabled": true},
		{"enabled": true, "collaboratorBotIds": []string{"default"}},
	} {
		d.must(t, http.MethodPost, "/api/tasks", map[string]any{
			"title": "Unauthorized workspace", "assigneeBotId": "default", "ephemeralRunner": config,
		}, nil, http.StatusForbidden)
	}
	d.must(t, http.MethodDelete, "/api/tasks/T-1/ephemeral-runner", nil, nil, http.StatusForbidden)
	d.must(t, http.MethodDelete, "/api/tasks/T-1/ephemeral-runner/collaborators/default", nil, nil, http.StatusForbidden)
}
