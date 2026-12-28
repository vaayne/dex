package main_test

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vaayne/dex/apps/web"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
)

// TestUserNavigatesAccountWorkspaceInChromium uses an embedded Web build, a fresh
// SQLite database, real browser credentials and a local Provider fixture.
func TestUserNavigatesAccountWorkspaceInChromium(t *testing.T) {
	screenshots := os.Getenv("DEX_ACCOUNT_BROWSER_SCREENSHOTS")
	if screenshots == "" {
		t.Skip("set DEX_ACCOUNT_BROWSER_SCREENSHOTS to run Chromium on a local Web build")
	}
	dex, agent := os.Getenv("DEX_ACCOUNT_BROWSER_DEX"), os.Getenv("DEX_ACCOUNT_BROWSER_AGENT")
	if dex == "" || agent == "" {
		t.Fatal("set DEX_ACCOUNT_BROWSER_DEX and DEX_ACCOUNT_BROWSER_AGENT to the locally built binaries")
	}
	ctx, dir := t.Context(), t.TempDir()
	dataPath := filepath.Join(dir, "control.sqlite")
	legacy, err := db.Open(ctx, dataPath)
	if err != nil {
		t.Fatal(err)
	}
	var legacyToken string
	err = legacy.QueryRowContext(ctx, "INSERT INTO access_token VALUES (1,lower(hex(randomblob(24)))) RETURNING token").Scan(&legacyToken)
	if closeErr := legacy.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	// The driver keeps the terminal transcript in memory. Its stdout goes
	// only to this test, so credentials do not enter the test log.
	enroll := func(confirmation string) []byte {
		t.Helper()
		cmd := exec.CommandContext(ctx, "python3", "testdata/account_enroll.py", dex, dir, confirmation)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("private enrollment terminal failed: %v", err)
		}
		return out
	}
	if len(enroll("cancel")) != 0 {
		t.Fatal("cancelled enrollment returned a credential")
	}
	token := string(enroll("saved"))
	if token == "" {
		t.Fatal("enrollment did not return a credential")
	}
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer browser-model-fixture" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"browser-reply\",\"object\":\"chat.completion.chunk\",\"model\":\"browser-model\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"Local fixture reply.\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	catalog := httptest.NewServer(http.NotFoundHandler())
	defer catalog.Close()
	conn, err := db.Open(ctx, dataPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = conn.ExecContext(ctx, `
		INSERT INTO bots (id,name,model_provider,model_id,owner_id,created_at)
		    VALUES ('studio','Studio','browser-provider','browser-model','owner',1);
		INSERT INTO providers (id,name,api,models,base_url,api_key,created_at,shareable)
		    VALUES ('browser-provider','Browser model','openai-completions','browser-model',?,'browser-model-fixture',1,1);
	`, model.URL+"/v1")
	if closeErr := conn.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	instance, err := app.Start(ctx, app.Config{
		DataDir: dir, Home: t.TempDir(), WebHandler: web.Handler(),
		AccountProviderTransport: model.Client().Transport, SkillCatalogURL: catalog.URL, McpRegistryURL: catalog.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(instance.Handler())
	scriptDir := filepath.Join("..", "..", "apps", "web")
	input, err := json.Marshal(map[string]string{"admin": token, "origin": server.URL, "screenshots": screenshots})
	if err != nil {
		t.Fatal(err)
	}
	runBrowser := exec.CommandContext(ctx, "node", "scripts/accounts-e2e.mjs")
	runBrowser.Dir = scriptDir
	runBrowser.Stdin = bytes.NewReader(input)
	runBrowser.Stdout, runBrowser.Stderr = os.Stdout, os.Stderr
	browserErr := runBrowser.Run()
	server.Close()
	if err := instance.Close(); err != nil {
		t.Fatal(err)
	}
	if browserErr != nil {
		t.Fatal(browserErr)
	}

	// Release the fixture port before the production binary acquires it.
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strings.Split(listener.Addr().String(), ":")[1]
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	binary := exec.CommandContext(ctx, dex, "serve", "--host", "127.0.0.1", "--port", port, "--data-dir", dir, "--stored-token")
	binary.Env = append(os.Environ(), "HOME="+t.TempDir())
	if err := binary.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = binary.Process.Signal(os.Interrupt)
		_ = binary.Wait()
	}()
	input, err = json.Marshal(map[string]string{
		"admin": token, "legacy": legacyToken, "origin": "http://127.0.0.1:" + port, "dex": dex, "agent": agent, "data": dir, "runnerState": t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	runCLI := exec.CommandContext(ctx, "node", "scripts/accounts-e2e.mjs", "--cli")
	runCLI.Dir = scriptDir
	runCLI.Stdin = bytes.NewReader(input)
	runCLI.Stdout, runCLI.Stderr = os.Stdout, os.Stderr
	if err := runCLI.Run(); err != nil {
		t.Fatal(err)
	}
}
