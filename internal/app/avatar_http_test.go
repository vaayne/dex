package app_test

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"mime/multipart"
	"net/http"
	"testing"
)

func putAvatarImage(t *testing.T, d *dex, botID string, data []byte) (int, []byte) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	part, err := mw.CreateFormFile("file", "avatar.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, d.srv.URL+"/api/bots/"+botID+"/avatar-image", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, raw
}

func TestUserSetsBotAvatarOverHTTP(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	img := pngImage(t)

	// No uploaded image yet.
	d.must(t, http.MethodGet, "/api/bots/default/avatar-image", nil, nil, http.StatusNotFound)

	// A Bloub avatar can be chosen at create and refused when unknown or legacy.
	var created apiBot
	d.must(t, http.MethodPost, "/api/bots", map[string]any{"name": "Writer", "provider": "faux", "modelId": "echo", "thinkingLevel": "off", "avatar": "bloub:plush:flower:pink"}, &created, http.StatusCreated)
	if created.Avatar != "bloub:plush:flower:pink" {
		t.Fatalf("created avatar: %+v", created)
	}
	d.must(t, http.MethodPost, "/api/bots", map[string]any{"name": "Bad", "avatar": "bloub:plush:nope"}, nil, http.StatusBadRequest)
	d.must(t, http.MethodPost, "/api/bots", map[string]any{"name": "BadLegacy", "avatar": "mascot:fox"}, nil, http.StatusBadRequest)
	d.must(t, http.MethodPost, "/api/bots", map[string]any{"name": "Bad", "avatar": "upload"}, nil, http.StatusBadRequest)

	base := "/api/bots/" + created.ID
	// Non-images are refused, and the claimed file name does not matter.
	if status, raw := putAvatarImage(t, d, created.ID, []byte("<html>not an image</html>")); status != http.StatusBadRequest {
		t.Fatalf("html avatar: %d %s", status, raw)
	}
	// A PNG uploads, selects itself, and comes back from the authenticated route.
	status, raw := putAvatarImage(t, d, created.ID, img)
	if status != http.StatusOK {
		t.Fatalf("upload avatar: %d %s", status, raw)
	}
	var saved apiBot
	if err := json.Unmarshal(raw, &saved); err != nil || saved.Avatar != "upload" {
		t.Fatalf("upload reply: %+v %v", saved, err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, d.srv.URL+base+"/avatar-image", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := d.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	served, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "image/png" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || resp.Header.Get("ETag") == "" || !bytes.Equal(served, img) {
		t.Fatalf("served avatar: %d %v %d bytes err=%v", resp.StatusCode, resp.Header, len(served), err)
	}
	t.Logf("artifact: bot %s avatar upload served as image/png (%d bytes)", created.ID, len(img))

	// Choosing a Bloub avatar through PUT drops the upload; omitting avatar keeps the choice.
	put := map[string]any{"name": "Writer", "provider": "faux", "modelId": "echo", "thinkingLevel": "off", "avatar": "bloub:flat:ghost:purple"}
	d.must(t, http.MethodPut, base, put, &saved)
	if saved.Avatar != "bloub:flat:ghost:purple" {
		t.Fatalf("bloub put: %+v", saved)
	}
	d.must(t, http.MethodGet, base+"/avatar-image", nil, nil, http.StatusNotFound)
	omit := map[string]any{"name": "Writer2", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}
	d.must(t, http.MethodPut, base, omit, &saved)
	if saved.Avatar != "bloub:flat:ghost:purple" || saved.Name != "Writer2" {
		t.Fatalf("omitted avatar: %+v", saved)
	}
	put["avatar"] = "bloub:flat:nope:purple"
	d.must(t, http.MethodPut, base, put, nil, http.StatusBadRequest)
	put["avatar"] = ""
	d.must(t, http.MethodPut, base, put, &saved)
	if saved.Avatar != "" {
		t.Fatalf("reset avatar: %+v", saved)
	}

	// Regression: an existing Bot storing a legacy mascot:fox in the database keeps its
	// avatar when renamed over HTTP, whether avatar is omitted or echoed back unchanged.
	if _, err := sessionDB(t, d).ExecContext(t.Context(), `UPDATE bots SET avatar = 'mascot:fox' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPut, base, map[string]any{"name": "Writer Legacy Omitted", "provider": "faux", "modelId": "echo", "thinkingLevel": "off"}, &saved)
	if saved.Name != "Writer Legacy Omitted" || saved.Avatar != "mascot:fox" {
		t.Fatalf("legacy mascot omitted-avatar rename: %+v", saved)
	}
	d.must(t, http.MethodPut, base, map[string]any{"name": "Writer Legacy Echoed", "provider": "faux", "modelId": "echo", "thinkingLevel": "off", "avatar": "mascot:fox"}, &saved)
	if saved.Name != "Writer Legacy Echoed" || saved.Avatar != "mascot:fox" {
		t.Fatalf("legacy mascot echoed-avatar rename: %+v", saved)
	}
}
