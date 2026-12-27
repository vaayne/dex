package app_test

import (
	"net/http"
	"testing"
)

func TestUserCannotSendStoredKeyToDifferentEndpoint(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	original := fakeModelsEndpoint(t, "/models", "Authorization", "Bearer k1", `{"data":[{"id":"a"}]}`)
	other := fakeModelsEndpoint(t, "/models", "Authorization", "Bearer k1", `{"data":[{"id":"b"}]}`)
	d.must(t, http.MethodPut, "/api/settings/providers/gw", map[string]any{"api": "openai-completions", "baseUrl": original, "apiKey": "k1", "models": []string{"a"}}, nil)
	payload := map[string]any{"providerId": "gw", "api": "openai-completions", "baseUrl": other, "models": []string{"b"}}
	status, _ := d.call(t, http.MethodPost, "/api/settings/provider-models", payload)
	if status != http.StatusBadRequest {
		t.Errorf("model discovery with changed endpoint returned %d", status)
	}
	delete(payload, "providerId")
	status, _ = d.call(t, http.MethodPut, "/api/settings/providers/gw", payload)
	if status != http.StatusBadRequest {
		t.Errorf("save with changed endpoint returned %d", status)
	}
}
