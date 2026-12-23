package app_test

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
)

func TestUserManagesSharedAndBotMcpDeclarations(t *testing.T) {
	t.Parallel()
	// Given a token-protected Dex with a shared HTTP server containing hidden credentials and a Bot.
	data := t.TempDir()
	remote := httpServer(t, t.TempDir())["url"].(string) //nolint:forcetypeassert // Fixture returns a string URL.
	const token = "local-dex-owner-mcp-manage-token"
	const plainSecret = "super-secret-plain-header-value"
	const querySecret = "super-secret-query-token"
	seedMCP(t, data, "", map[string]any{
		"docs": map[string]any{
			"type": "http",
			"url":  remote + "?token=" + querySecret,
			"headers": map[string]string{
				"Authorization": plainSecret,
				"X-Custom":      "Bearer ${vault:DOCS_KEY}",
			},
		},
	})
	d := startDexWith(t, app.Config{DataDir: data, Token: token})
	send := func(method, path, body, origin string, owner bool, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, d.srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if owner {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		res, err := d.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), plainSecret) || strings.Contains(string(raw), querySecret) {
			t.Fatalf("%s %s leaked a secret: %s", method, path, raw)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, res.StatusCode, raw, want)
		}
		return string(raw)
	}

	// Unauthenticated and cross-site requests are refused.
	send(http.MethodGet, "/api/integrations/mcp/docs", "", "", false, http.StatusUnauthorized)
	send(http.MethodPut, "/api/integrations/mcp/docs/enabled", `{"enabled":false}`, "https://attacker.example", true, http.StatusForbidden)
	send(http.MethodDelete, "/api/integrations/mcp/docs", "", "https://attacker.example", true, http.StatusForbidden)

	// When the owner reads the shared declaration detail, plain secrets and URL query are redacted,
	// while vault references remain readable.
	var detail api.McpServerDetail
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/api/integrations/mcp/docs", "", "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Name != "docs" || detail.Scope != "dex" || detail.Disabled || detail.Url == nil || *detail.Url != remote+"?[hidden]" {
		t.Fatalf("shared detail: %+v", detail)
	}
	if detail.Headers == nil || (*detail.Headers)["Authorization"] != "[hidden]" || (*detail.Headers)["X-Custom"] != "Bearer ${vault:DOCS_KEY}" {
		t.Fatalf("shared headers: %+v", detail.Headers)
	}

	// When the owner sends unknown fields or plain secrets in credential headers, Dex returns 400.
	rawBad := send(http.MethodPut, "/api/integrations/mcp/docs", `{"type":"http","url":"`+remote+`","unknownField":true}`, "", true, http.StatusBadRequest)
	if !strings.Contains(rawBad, `"the request is not valid"`) {
		t.Fatalf("unknown field error: %s", rawBad)
	}
	send(http.MethodPut, "/api/integrations/mcp/docs", `{"type":"http","url":"`+remote+`","headers":{"Authorization":"Bearer raw-secret"}}`, "", true, http.StatusBadRequest)

	// When the owner updates the shared declaration while preserving [hidden] values, the update succeeds.
	rawUpdated := send(http.MethodPut, "/api/integrations/mcp/docs", `{"type":"http","url":"`+remote+`?[hidden]","headers":{"Authorization":"[hidden]","X-Custom":"Bearer ${vault:DOCS_KEY}"}}`, "", true, http.StatusOK)
	if err := json.Unmarshal([]byte(rawUpdated), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Url == nil || *detail.Url != remote+"?[hidden]" || (*detail.Headers)["Authorization"] != "[hidden]" {
		t.Fatalf("updated shared detail: %+v", detail)
	}

	// When the owner disables the inherited shared server for one Bot, Dex writes a Bot-level
	// disabled override without changing the shared declaration.
	rawBotOff := send(http.MethodPut, "/api/bots/default/integrations/mcp/docs/enabled", `{"enabled":false}`, "", true, http.StatusOK)
	if err := json.Unmarshal([]byte(rawBotOff), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "agent" || !detail.Overrides || !detail.HasShared || !detail.Disabled || detail.State != "disabled" {
		t.Fatalf("bot disabled override: %+v", detail)
	}
	// Shared declaration stays enabled.
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/api/integrations/mcp/docs", "", "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Disabled {
		t.Fatalf("shared server should remain enabled: %+v", detail)
	}

	// Re-enabling a disable-only override removes it and restores inheritance from the shared server.
	rawBotOn := send(http.MethodPut, "/api/bots/default/integrations/mcp/docs/enabled", `{"enabled":true}`, "", true, http.StatusOK)
	if err := json.Unmarshal([]byte(rawBotOn), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "dex" || detail.Overrides || detail.Disabled {
		t.Fatalf("bot restored inheritance: %+v", detail)
	}

	// Editing the server at the Bot level creates an explicit Bot override; deleting it uncovers the shared server.
	rawOverride := send(http.MethodPut, "/api/bots/default/integrations/mcp/docs", `{"type":"http","url":"`+remote+`"}`, "", true, http.StatusOK)
	if err := json.Unmarshal([]byte(rawOverride), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "agent" || !detail.Overrides || !detail.HasShared || detail.Url == nil || *detail.Url != remote {
		t.Fatalf("bot override detail: %+v", detail)
	}
	send(http.MethodDelete, "/api/bots/default/integrations/mcp/docs", "", "", true, http.StatusOK)
	// Second Bot delete returns 404 because only the shared declaration remains.
	send(http.MethodDelete, "/api/bots/default/integrations/mcp/docs", "", "", true, http.StatusNotFound)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/api/bots/default/integrations/mcp/docs", "", "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "dex" || detail.Overrides {
		t.Fatalf("uncovered shared detail: %+v", detail)
	}

	// Toggling the shared server off and deleting it works end to end.
	if err := json.Unmarshal([]byte(send(http.MethodPut, "/api/integrations/mcp/docs/enabled", `{"enabled":false}`, "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.Disabled || detail.State != "disabled" {
		t.Fatalf("shared disabled: %+v", detail)
	}
	send(http.MethodDelete, "/api/integrations/mcp/docs", "", "", true, http.StatusOK)
	send(http.MethodGet, "/api/integrations/mcp/docs", "", "", true, http.StatusNotFound)
}

func TestUserManagesSharedAndBotSkills(t *testing.T) {
	t.Parallel()
	// Given a token-protected Dex with an empty skill store.
	data := t.TempDir()
	const token = "local-dex-owner-skills-token"
	d := startDexWith(t, app.Config{DataDir: data, Token: token})
	send := func(method, path, body, origin string, owner bool, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, d.srv.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if owner {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
			req.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		res, err := d.srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: %d %s, want %d", method, path, res.StatusCode, raw, want)
		}
		return string(raw)
	}

	// Auth and CSRF are enforced.
	send(http.MethodPost, "/api/integrations/skills", `{"name":"release","content":"---\ndescription: Release\n---\n"}`, "", false, http.StatusUnauthorized)
	send(http.MethodPost, "/api/integrations/skills", `{"name":"release","content":"---\ndescription: Release\n---\n"}`, "https://attacker.example", true, http.StatusForbidden)

	// Invalid front matter or directory names return 400.
	send(http.MethodPost, "/api/integrations/skills", `{"name":"../escape","content":"---\ndescription: Bad\n---\n"}`, "", true, http.StatusBadRequest)
	send(http.MethodPost, "/api/integrations/skills", `{"name":"release","content":"# Missing frontmatter\n"}`, "", true, http.StatusBadRequest)

	// When the owner creates a shared skill, it is readable and duplicate creates return 409.
	body := `{"name":"release-check","content":"---\nname: release-check\ndescription: Verify release checklist\n---\n\n# Release Check\n\nRun checks before tagging.\n"}`
	var detail api.SkillDetail
	if err := json.Unmarshal([]byte(send(http.MethodPost, "/api/integrations/skills", body, "", true, http.StatusCreated)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Name != "release-check" || detail.Scope != "dex" || !detail.Editable || !strings.Contains(detail.Content, "Run checks before tagging.") {
		t.Fatalf("created shared skill: %+v", detail)
	}
	send(http.MethodPost, "/api/integrations/skills", body, "", true, http.StatusConflict)

	// Additional UTF-8 files in the skill directory are listed and readable, while traversal is rejected.
	writeFile(t, filepath.Join(data, ".agents", "skills", "release-check", "references", "steps.md"), "Step 1: run tests\n")
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/api/integrations/skills/release-check?file=references/steps.md", "", "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ActiveFile != "references/steps.md" || !strings.Contains(detail.Content, "Step 1: run tests") || !slices.Contains(detail.Files, "references/steps.md") {
		t.Fatalf("skill file read: %+v", detail)
	}
	send(http.MethodGet, "/api/integrations/skills/release-check?file=../secret.txt", "", "", true, http.StatusBadRequest)
	send(http.MethodGet, "/api/integrations/skills/release-check?file=missing.md", "", "", true, http.StatusNotFound)

	// Updating SKILL.md persists and validates front matter.
	send(http.MethodPut, "/api/integrations/skills/release-check", `{"content":"not valid frontmatter"}`, "", true, http.StatusBadRequest)
	if err := json.Unmarshal([]byte(send(http.MethodPut, "/api/integrations/skills/release-check", `{"content":"---\nname: release-check\ndescription: Updated checklist\n---\n\n# Updated\n"}`, "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Description != "Updated checklist" || !strings.Contains(detail.Content, "# Updated") {
		t.Fatalf("updated shared skill: %+v", detail)
	}

	// A Bot inherits the shared skill (read-only on Bot view), can override it with a Bot-level skill,
	// and deleting the Bot override uncovers the shared skill.
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/api/bots/default/integrations/skills/release-check", "", "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "dex" || detail.Editable || !detail.HasShared || detail.Overrides {
		t.Fatalf("inherited bot skill: %+v", detail)
	}
	// Deleting a shared skill via the Bot route returns 404.
	send(http.MethodDelete, "/api/bots/default/integrations/skills/release-check", "", "", true, http.StatusNotFound)

	// Creating a Bot-level override wins over shared.
	botBody := `{"name":"release-check","content":"---\nname: release-check\ndescription: Bot-specific checklist\n---\n\n# Bot Override\n"}`
	if err := json.Unmarshal([]byte(send(http.MethodPost, "/api/bots/default/integrations/skills", botBody, "", true, http.StatusCreated)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "agent" || !detail.Editable || !detail.Overrides || !detail.HasShared {
		t.Fatalf("bot override skill: %+v", detail)
	}
	send(http.MethodDelete, "/api/bots/default/integrations/skills/release-check", "", "", true, http.StatusOK)
	if err := json.Unmarshal([]byte(send(http.MethodGet, "/api/bots/default/integrations/skills/release-check", "", "", true, http.StatusOK)), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Scope != "dex" || detail.Overrides {
		t.Fatalf("uncovered shared skill: %+v", detail)
	}

	// Deleting the shared skill removes it completely.
	send(http.MethodDelete, "/api/integrations/skills/release-check", "", "", true, http.StatusOK)
	send(http.MethodGet, "/api/integrations/skills/release-check", "", "", true, http.StatusNotFound)
}
