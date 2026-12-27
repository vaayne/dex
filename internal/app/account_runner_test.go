package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func TestUserManagesPersonalRunner(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	owner, err := account.Initialize(ctx, dir, confirmTestRecovery)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	q := sqlc.New(conn)
	users := []string{"owner"}
	tokens := []string{owner}
	for _, name := range []string{"Member One", "Member Two"} {
		code, err := account.Create(ctx, conn, "owner", name, "user")
		if err != nil {
			t.Fatal(err)
		}
		token, err := account.Claim(ctx, conn, code)
		if err != nil {
			t.Fatal(err)
		}
		user, err := account.Authenticate(ctx, q, token)
		if err != nil {
			t.Fatal(err)
		}
		users, tokens = append(users, user.ID), append(tokens, token)
	}
	const version = "v0.0.0-dev"
	const releaseFile = "checksums.txt"
	const releaseBody = "local release manifest fixture"
	cache := filepath.Join(dir, "cache", "machine-release", version)
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(cache, releaseFile), releaseBody)
	dex, err := app.Start(ctx, app.Config{AccountMode: true, DataDir: dir, Home: t.TempDir(), Version: version})
	if err != nil {
		t.Fatal(err)
	}
	defer dex.Close()
	srv := httptest.NewServer(dex.Handler())
	defer srv.Close()
	request := func(token, method, path string, input any) ([]byte, int) {
		t.Helper()
		var raw []byte
		if input != nil {
			var err error
			raw, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return body, res.StatusCode
	}
	call := func(token, method, path string, input any, want int) []byte {
		t.Helper()
		body, status := request(token, method, path, input)
		if status != want {
			t.Fatalf("%s %s: got %d, want %d", method, path, status, want)
		}
		return body
	}
	const runners = "/api/settings/runners"
	ids := []string{"owner-runner", "personal", "other-runner"}
	for i, token := range tokens {
		call(token, "POST", runners, map[string]string{"id": ids[i], "name": ids[i], "kind": "runner"}, 201)
	}
	member, other := tokens[1], tokens[2]
	const machine = "/machine/personal"
	const ownRunner = runners + "/personal"
	foreignActions := []string{
		"DELETE ", "POST /test", "GET /resources", "GET /desktop", "POST /forget-host-key", "POST /pairing", "DELETE /pairing",
	}
	for i, token := range tokens {
		for j, id := range ids {
			if i == j {
				continue
			}
			for _, action := range foreignActions {
				method, suffix, _ := strings.Cut(action, " ")
				call(token, method, runners+"/"+id+suffix, nil, 404)
			}
		}
		call(token, "GET", runners+"/local/resources", nil, 404)
		call(token, "GET", runners+"/local/desktop", nil, 404)
	}
	call(member, "POST", ownRunner+"/forget-host-key", nil, 400)
	call(member, "GET", ownRunner+"/resources", nil, 503)

	// A code issued before AccountMode has no account lease binding.
	const staleCode = "synthetic-legacy-credential-123"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(staleCode)))
	if _, err := q.IssueRunnerCode(ctx, sqlc.IssueRunnerCodeParams{RunnerID: ids[1], CodeDigest: digest, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	call(staleCode, "POST", machine+"/pair", nil, 401)

	n, err := q.RedeemRunnerCode(ctx, sqlc.RedeemRunnerCodeParams{
		RunnerID: ids[1], CodeDigest: digest, CredentialDigest: digest, Now: time.Now().UnixMilli(),
	})
	if err != nil || n != 1 {
		t.Fatal("could not prepare a legacy enrollment")
	}
	call(staleCode, "GET", machine+"/connect", nil, 401)
	call(staleCode, "GET", machine+"/release/"+releaseFile, nil, 401)
	call(staleCode, "POST", machine+"/mcp", nil, 401)

	issue := func() string {
		t.Helper()
		var result api.IssueRunnerCode200JSONResponse
		if err := json.Unmarshal(call(member, "POST", ownRunner+"/pairing", nil, 200), &result); err != nil || result.Code == "" {
			t.Fatal("account pairing did not issue a code")
		}
		return result.Code
	}
	pair := func(code string) string {
		t.Helper()
		var result struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal(call(code, "POST", machine+"/pair", nil, 200), &result); err != nil || result.Token == "" {
			t.Fatal("account pairing did not issue a machine token")
		}
		return result.Token
	}
	code := issue()
	call(code, "POST", "/machine/other-runner/pair", nil, 401)
	token := pair(code)
	call(code, "POST", machine+"/pair", nil, 401)
	call(member, "POST", ownRunner+"/pairing", nil, 409)
	connect := func(token string) *jsonrpc2.Conn {
		t.Helper()
		ws, response, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+machine+"/connect",
			&websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + token}}, Subprotocols: []string{outbound.Version}})
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		if err != nil {
			t.Fatal("personal Runner connection failed")
		}
		rpc := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, ws), jsonrpc2.HandlerWithError(func(_ context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
			switch req.Method {
			case outbound.CapResources:
				return api.RunnerResources{SampledAt: 1, OS: "linux", Arch: "amd64", Cores: 2}, nil
			case outbound.MethodDesktopStatus:
				return outbound.Desktop{Supported: true, Hostname: "personal-fixture"}, nil
			default:
				return nil, nil
			}
		}))
		t.Cleanup(func() { _ = rpc.Close() })
		if err := rpc.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Home: "/fixture/private/runner",
			Capabilities: []string{outbound.CapResources, outbound.CapDesktopStatus}}); err != nil {
			t.Fatal("personal Runner fixture did not report readiness")
		}
		eventually(t, "personal Runner online", func() (bool, any) {
			body, status := request(member, "POST", ownRunner+"/test", nil)
			var result api.RunnerTestResult
			err := json.Unmarshal(body, &result)
			return status == 200 && err == nil && result.Ok, status
		})
		return rpc
	}
	rpc := connect(token)
	if body := call(member, "GET", ownRunner+"/resources", nil, 200); !bytes.Contains(body, []byte(`"cores":2`)) {
		t.Fatal("member did not receive current Runner sample")
	}
	if body := call(member, "GET", ownRunner+"/desktop", nil, 200); !bytes.Contains(body, []byte("personal-fixture")) {
		t.Fatal("member did not receive current Runner desktop")
	}
	if body := call(token, "GET", machine+"/release/"+releaseFile, nil, 200); string(body) != releaseBody {
		t.Fatal("machine did not receive the cached release manifest")
	}
	call(token, "POST", machine+"/mcp", nil, 403)
	for _, action := range []string{"GET /connect", "GET /release/" + releaseFile, "POST /mcp"} {
		method, suffix, _ := strings.Cut(action, " ")
		call(token, method, "/machine/other-runner"+suffix, nil, 401)
		call(other, method, machine+suffix, nil, 401)
	}
	waitClosed := func(rpc *jsonrpc2.Conn) {
		t.Helper()
		select {
		case <-rpc.DisconnectNotify():
		case <-time.After(5 * time.Second):
			t.Fatal("old Runner connection stayed open")
		}
	}
	assertStale := func(token string) {
		t.Helper()
		call(token, "POST", machine+"/pair", nil, 401)
		call(token, "GET", machine+"/connect", nil, 401)
		call(token, "GET", machine+"/release/"+releaseFile, nil, 401)
		call(token, "POST", machine+"/mcp", nil, 401)
	}
	call(member, "DELETE", ownRunner+"/pairing", nil, 200)
	waitClosed(rpc)
	assertStale(token)
	fresh := pair(issue())
	assertStale(token)
	freshRPC := connect(fresh)
	call(member, "DELETE", ownRunner, nil, 200)
	waitClosed(freshRPC)
	assertStale(fresh)
	call(member, "GET", ownRunner+"/resources", nil, 404)

	// The existing quarantine guard prevents self-use and assignment without cleanup.
	if _, err := conn.ExecContext(ctx, `INSERT INTO runners(id,name,kind,owner_id,shareable,cleanup_required,created_at,updated_at)
		VALUES ('quarantine','Quarantine','runner','owner',1,1,1,1)`); err != nil {
		t.Fatal(err)
	}
	call(owner, "POST", runners+"/quarantine/pairing", nil, 409)
	call(owner, "DELETE", runners+"/quarantine", nil, 409)
	call(owner, "PUT", "/api/settings/users/grants", map[string]any{"kind": "runner", "userId": users[1], "resourceId": "quarantine", "allow": true}, 409)
	call(token, "GET", "/machine/quarantine/connect", nil, 401)

	status := call(owner, "GET", "/api/system/status", nil, 200)
	var view api.SystemStatus
	if err := json.Unmarshal(status, &view); err != nil || view.Version != version || view.StartedAt == 0 ||
		view.Capability.Supported || view.Capability.CanRestart || len(view.Backups) != 0 || view.LastError != nil ||
		view.Latest != nil || bytes.Contains(status, []byte(dir)) || bytes.Contains(status, []byte("private")) {
		t.Fatal("status disclosed host data or omitted process state")
	}
	for _, token := range tokens[1:] {
		call(token, "GET", "/api/system/status", nil, 403)
	}
	for _, path := range []string{
		"POST /api/maintenance", "DELETE /api/maintenance", "PUT /api/system/settings",
		"POST /api/system/check-update", "POST /api/system/upgrade", "POST /api/system/restart",
		"POST /api/system/cancel", "POST /api/system/backup", "GET /api/system/logs",
		"POST /api/settings/oar-runtimes", "POST /api/settings/oar-setup", "GET /api/settings/preview", "PUT /api/settings/preview",
		"GET /api/settings/runners/ssh-config", "POST /api/settings/runners/probe",
	} {
		method, endpoint, _ := strings.Cut(path, " ")
		for _, token := range tokens {
			call(token, method, endpoint, nil, 403)
		}
	}
	// Re-creating a personal ID starts a fresh enrollment. Suspending its
	// owner closes that socket, and restoring the owner cannot restore the lease.
	call(member, "POST", runners, map[string]string{"id": ids[1], "name": ids[1], "kind": "runner"}, 201)
	current := pair(issue())
	currentRPC := connect(current)
	assertStale(fresh)
	accountPath := "/api/settings/users/" + users[1]
	call(owner, "PATCH", accountPath, map[string]bool{"disabled": true}, 204)
	waitClosed(currentRPC)
	assertStale(current)
	call(owner, "PATCH", accountPath, map[string]bool{"disabled": false}, 204)
	assertStale(current)

}
