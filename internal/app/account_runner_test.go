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
	"uuid"

	runnerenv "github.com/Pi-in-Go/PiG/durable/env"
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
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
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
	model := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"id":"runner-chat","object":"chat.completion.chunk","model":"test","choices":[{"index":0,"delta":{"role":"assistant","content":"Runner chat complete"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer model.Close()
	dex, err := app.Start(ctx, app.Config{AccountMode: true, DataDir: dir, Home: t.TempDir(), Version: version, AccountProviderTransport: model.Client().Transport})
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
	memberRow, err := account.Authenticate(ctx, q, member)
	if err != nil {
		t.Fatal(err)
	}
	botPath := "/api/bots/" + memberRow.DefaultBotID
	botRunners := call(member, "GET", botPath+"/runners", nil, 200)
	var options api.BotRunners
	if err := json.Unmarshal(botRunners, &options); err != nil || len(options.Runners) != 1 {
		t.Fatal("expected one personal Runner")
	}
	if got := options.Runners[0]; got.ID != "personal" || got.Kind != "runner" || got.Status != "offline" {
		t.Fatal("Runner choice does not describe the caller's offline machine")
	}
	for _, token := range []string{owner, other} {
		call(token, "GET", botPath+"/runners", nil, 404)
	}
	call(member, "PUT", "/api/settings/sharing", map[string]any{"kind": "bot", "id": memberRow.DefaultBotID, "shareable": true}, 204)
	shareBot := func(user string, allow bool) {
		t.Helper()
		call(owner, "PUT", "/api/settings/users/grants", map[string]any{"kind": "bot", "resourceId": memberRow.DefaultBotID, "userId": user, "allow": allow}, 204)
	}
	for _, i := range []int{0, 2} {
		shareBot(users[i], true)
		body := call(tokens[i], "GET", botPath+"/runners", nil, 200)
		var got api.BotRunners
		if err := json.Unmarshal(body, &got); err != nil || len(got.Runners) != 1 || got.Runners[0].ID != ids[i] {
			t.Fatal("shared Bot exposed another user's Runner")
		}
	}
	const directories = "/api/directories"
	browse := directories + "?botId=" + memberRow.DefaultBotID + "&runnerId="
	call(member, "GET", directories, nil, 403)
	call(member, "GET", browse+"local&path=/", nil, 403)
	call(member, "GET", browse+"other-runner", nil, 404)
	call(member, "GET", browse+"personal", nil, 503)
	const project = "/fixture/private/runner/project"
	if _, err := conn.ExecContext(ctx, `INSERT INTO providers (id,name,api,models,base_url,owner_id,created_at,shareable)
		VALUES ('runner-model','Runner model','openai-completions','test',?,'owner',1,1)`, model.URL); err != nil {
		t.Fatal(err)
	}
	grantModel := func(allow bool) {
		t.Helper()
		call(owner, "PUT", "/api/settings/users/grants", map[string]any{"kind": "provider", "resourceId": "runner-model", "userId": users[1], "allow": allow}, 204)
	}
	grantModel(true)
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
	createdWorkspaces := make(chan string, 8)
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
			case outbound.MethodStat:
				var p outbound.PathParams
				if err := json.Unmarshal(*req.Params, &p); err != nil {
					return nil, err
				}
				return runnerenv.FileInfo{Path: p.Path, Kind: runnerenv.FileKindDirectory}, nil
			case outbound.MethodList:
				return []runnerenv.FileInfo{{Name: "project", Path: project, Kind: runnerenv.FileKindDirectory}}, nil
			case outbound.MethodMakeDir:
				var p outbound.MakeDirParams
				if err := json.Unmarshal(*req.Params, &p); err != nil {
					return nil, err
				}
				createdWorkspaces <- p.Path
				return nil, nil
			default:
				return nil, nil
			}
		}))
		t.Cleanup(func() { _ = rpc.Close() })
		if err := rpc.Notify(ctx, outbound.MethodReady, outbound.Ready{OS: "linux", Arch: "amd64", Home: "/fixture/private/runner", Workspace: "/fixture/private/runner",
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
	browsed := call(member, "GET", browse+"personal", nil, 200)
	var listing api.ListDirectories200JSONResponse
	if err := json.Unmarshal(browsed, &listing); err != nil || len(listing.Entries) != 1 || listing.Entries[0].Path != project {
		t.Fatal("directory browse did not return the outbound fixture path")
	}
	projectsPath := botPath + "/projects?runnerId="
	call(member, "GET", projectsPath+"local", nil, 403)
	for _, foreign := range []string{owner, other} {
		call(foreign, "GET", browse+"personal", nil, 404)
		call(foreign, "GET", projectsPath+"personal", nil, 404)
	}
	// Historical locations are scoped by account, Bot and Runner.
	var sessionPath string
	for i, user := range users {
		location := project
		if i != 1 {
			location += "/foreign"
		}
		row, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
			UserID: user, BotID: memberRow.DefaultBotID, ChannelKey: "chat:runner-history", CreatedAt: time.Now().UnixMilli(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if i == 1 {
			sessionPath = fmt.Sprintf("%s/sessions/%d", botPath, row.ID)
		}
		if _, err := conn.ExecContext(ctx, "UPDATE sessions SET runner_id = 'personal', cwd = ? WHERE id = ?", location, row.ID); err != nil {
			t.Fatal(err)
		}
	}
	body := call(member, "GET", projectsPath+"personal", nil, 200)
	var projects api.ListRecentProjects200JSONResponse
	if err := json.Unmarshal(body, &projects); err != nil || len(projects.Projects) != 1 || projects.Projects[0] != project {
		t.Fatal("recent projects did not return only the caller's outbound project")
	}
	var runtime api.CLIRuntime
	state := call(member, "GET", sessionPath+"/cli-runtime", nil, 200)
	if err := json.Unmarshal(state, &runtime); err != nil || runtime.Active || runtime.Running {
		t.Fatal("an idle AccountMode Session must report no active CLI runtime")
	}
	for _, foreign := range []string{owner, other} {
		call(foreign, "GET", sessionPath+"/cli-runtime", nil, 404)
	}
	main := call(member, "GET", botPath+"/sessions/main", nil, 200)
	var mainSession api.Session
	if err := json.Unmarshal(main, &mainSession); err != nil {
		t.Fatal(err)
	}
	call(member, "PUT", fmt.Sprintf("%s/sessions/%d/settings", botPath, mainSession.Id), map[string]string{"provider": "runner-model", "modelId": "test"}, 200)
	update := map[string]string{"runnerId": "personal", "cwd": project}
	call(member, "PUT", sessionPath+"/runner", update, 200)
	nextWorkspace := func() string {
		t.Helper()
		select {
		case path := <-createdWorkspaces:
			if !strings.HasPrefix(path, "/fixture/private/account-workspaces/") {
				t.Fatal("account workspace is outside the personal Runner namespace")
			}
			return path
		case <-ctx.Done():
			t.Fatal("no account workspace was created")
			return ""
		}
	}
	originalWorkspace := nextWorkspace()
	mainRunner := fmt.Sprintf("%s/sessions/%d/runner", botPath, mainSession.Id)
	call(member, "PUT", mainRunner, map[string]string{"runnerId": "personal"}, 200)
	call(member, "POST", botPath+"/runner/reset", nil, 200)
	if originalWorkspace == nextWorkspace() {
		t.Fatal("reset reused the previous account workspace")
	}
	location := project + "/workspace"
	changeProject := map[string]string{"cwd": location, "expectedRunnerId": "personal", "expectedEffectiveRunnerId": "personal"}
	call(member, "PUT", sessionPath+"/project", changeProject, 200)
	var saved api.Session
	if err := json.Unmarshal(call(member, "GET", sessionPath, nil, 200), &saved); err != nil || saved.RunnerId == nil || *saved.RunnerId != "personal" || saved.Cwd != location {
		t.Fatal("account Session did not keep its personal Runner and project")
	}
	for _, credential := range tokens {
		call(credential, "PUT", sessionPath+"/runner", map[string]string{"runnerId": "local", "cwd": "/"}, 403)
		call(credential, "POST", sessionPath+"/cli-tasks/unknown/stop", nil, 403)
		call(credential, "POST", "/api/cli/mcp", nil, 403)
	}
	for _, foreign := range []string{owner, other} {
		call(foreign, "PUT", sessionPath+"/runner", update, 404)
		call(foreign, "PUT", sessionPath+"/project", changeProject, 404)
		main := call(foreign, "GET", botPath+"/sessions/main", nil, 200)
		if len(main) == 0 {
			t.Fatal("expected the caller's Main Session")
		}
		call(foreign, "POST", botPath+"/runner/reset", nil, 403)
	}
	grantModel(false)
	call(member, "PUT", sessionPath+"/runner", update, 403)
	call(member, "PUT", sessionPath+"/project", changeProject, 403)
	call(member, "POST", botPath+"/runner/reset", nil, 403)
	call(member, "POST", sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Revoked Provider"}, 403)
	grantModel(true)
	call(member, "POST", sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Use my Runner selection"}, 202)
	const historyRoute = "/history?before=9000000000000"
	eventually(t, "bound Session reply", func() (bool, any) {
		body, status := request(member, "GET", sessionPath+historyRoute, nil)
		return status == 200 && bytes.Contains(body, []byte("Runner chat complete")), status
	})
	var shared api.Bot
	if err := json.Unmarshal(call(owner, "POST", "/api/bots", map[string]string{"name": "Runner grant fixture"}, 201), &shared); err != nil {
		t.Fatal(err)
	}
	call(owner, "PUT", "/api/settings/sharing", map[string]any{"kind": "bot", "id": shared.ID, "shareable": true}, 204)
	grantShared := func(allow bool) {
		t.Helper()
		call(owner, "PUT", "/api/settings/users/grants", map[string]any{"kind": "bot", "resourceId": shared.ID, "userId": users[1], "allow": allow}, 204)
	}
	grantShared(true)
	sharedPath := "/api/bots/" + shared.ID
	var sharedMain api.Session
	if err := json.Unmarshal(call(member, "GET", sharedPath+"/sessions/main", nil, 200), &sharedMain); err != nil {
		t.Fatal(err)
	}
	sharedSession := fmt.Sprintf("%s/sessions/%d", sharedPath, sharedMain.Id)
	call(member, "PUT", sharedSession+"/settings", map[string]string{"provider": "runner-model", "modelId": "test"}, 200)
	call(member, "PUT", sharedSession+"/runner", update, 200)
	_ = nextWorkspace()
	grantShared(false)
	call(member, "PUT", sharedSession+"/runner", update, 403)
	call(member, "PUT", sharedSession+"/project", changeProject, 403)
	call(member, "POST", sharedPath+"/runner/reset", nil, 404)
	call(member, "POST", sharedSession+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Revoked Bot"}, 403)
	call(member, "GET", sharedSession+historyRoute, nil, 200)
	shareBot(users[2], false)
	call(other, "GET", botPath+"/runners", nil, 404)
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
	call(member, "PUT", sessionPath+"/runner", update, 403)
	call(member, "PUT", sessionPath+"/project", changeProject, 403)
	call(member, "POST", botPath+"/runner/reset", nil, 403)
	call(member, "POST", sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Revoked Runner"}, 403)
	var readOnly api.Session
	if err := json.Unmarshal(call(member, "GET", sessionPath, nil, 200), &readOnly); err != nil || readOnly.ReadOnly == nil || !*readOnly.ReadOnly {
		t.Fatal("Session with a revoked Runner must be read only")
	}
	if body := call(member, "GET", sessionPath+historyRoute, nil, 200); !bytes.Contains(body, []byte("Runner chat complete")) {
		t.Fatal("revoking a Runner removed the member's history")
	}
	call(member, "GET", browse+"personal", nil, 503)
	call(member, "GET", projectsPath+"personal", nil, 503)
	assertStale(token)
	fresh := pair(issue())
	assertStale(token)
	freshRPC := connect(fresh)
	call(member, "POST", sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Old lease after reenrollment"}, 403)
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
