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
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/coder/websocket"
	"github.com/sourcegraph/jsonrpc2"
	runnerenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner/outbound"
)

func TestUserManagesPersonalRunner(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	owner, err := installationTokenForTest(ctx, dir)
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
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".ssh", "config"), "Host operations-fixture\n    HostName runner.example.test\n")
	dex, err := app.Start(ctx, app.Config{
		DataDir: dir, Home: home, Version: version, Executable: filepath.Join(dir, "missing-dex"),
		AccountProviderTransport: model.Client().Transport, CLIMCPURL: "http://localhost/api/cli/mcp",
	})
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
	const sshConfig = "/api/settings/runners/ssh-config"
	var discovery api.DiscoverSshConfig200JSONResponse
	if err := json.Unmarshal(call(owner, "GET", sshConfig, nil, 200), &discovery); err != nil {
		t.Fatal(err)
	}
	if len(discovery.Hosts) != 1 || discovery.Hosts[0].Alias != "operations-fixture" {
		t.Fatalf("SSH config discovery returned %#v", discovery.Hosts)
	}
	call("", "GET", sshConfig, nil, 401)
	for _, member := range tokens[1:] {
		call(member, "GET", sshConfig, nil, 403)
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
	private := filepath.Join(dir, "users", users[1])
	if err := os.MkdirAll(private, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(home, "private-alias")
	if err := os.Symlink(private, alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, "visible-project"), 0700); err != nil {
		t.Fatal(err)
	}
	hostList := call(owner, "GET", directories+"?runnerId=local", nil, 200)
	if !bytes.Contains(hostList, []byte("visible-project")) || bytes.Contains(hostList, []byte("private-alias")) {
		t.Fatal("administrator directory listing did not filter the private path alias")
	}
	call(owner, "GET", directories+"?runnerId=local&path="+private, nil, 403)
	call(owner, "GET", directories+"?runnerId=local&path="+alias, nil, 403)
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
	}
	for _, path := range []string{"/local/resources", "/local/desktop"} {
		call(owner, "GET", runners+path, nil, 200)
		for _, member := range tokens[1:] {
			call(member, "GET", runners+path, nil, 403)
		}
	}
	call(member, "POST", runners+"/LOCAL/test", nil, 403)
	call(member, "DELETE", runners+"/local", nil, 403)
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
	cli := accountCLIFixture{
		opened:  make(chan dexoar.OpenParams, 1),
		input:   make(chan dexoar.InputParams, 1),
		stopped: make(chan dexoar.StopTaskParams, 1),
	}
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
		rpc := jsonrpc2.NewConn(ctx, outbound.NewStream(ctx, ws), jsonrpc2.HandlerWithError(func(callCtx context.Context, _ *jsonrpc2.Conn, req *jsonrpc2.Request) (any, error) {
			switch req.Method {
			case outbound.MethodDexOARCall:
				return cli.call(callCtx, req)
			case outbound.MethodCanonical:
				var p outbound.PathParams
				if err := json.Unmarshal(*req.Params, &p); err != nil {
					return nil, err
				}
				return outbound.PathResult{Path: p.Path}, nil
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
			CLIHostKey: "personal-fixture", CLIMCPURL: srv.URL + machine + "/mcp", CLIMCPCommand: "dex-agent",
			Capabilities: []string{outbound.CapResources, outbound.CapDesktopStatus, outbound.CapDexOAR}}); err != nil {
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
	localRunner := map[string]string{"runnerId": "local"}
	call(owner, "PUT", sessionPath+"/runner", localRunner, 404)
	for _, credential := range tokens[1:] {
		call(credential, "PUT", sessionPath+"/runner", localRunner, 403)
	}
	var adminMain api.Session
	if err := json.Unmarshal(call(owner, "GET", "/api/bots/default/sessions/main", nil, 200), &adminMain); err != nil {
		t.Fatal(err)
	}
	adminRunnerPath := fmt.Sprintf("/api/bots/default/sessions/%d/runner", adminMain.Id)
	call(owner, "PUT", adminRunnerPath, localRunner, 200)
	call("", "POST", "/api/cli/mcp", nil, 401)
	for _, credential := range tokens {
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
	grantShared(true)
	const cliProvider = "/api/settings/providers/personal-cli"
	configureCLI := func() {
		call(member, "PUT", cliProvider, map[string]any{
			"api": "oar", "args": "test-cli", "runnerId": "personal", "models": []string{"test"},
		}, 200)
	}
	configureCLI()
	for _, foreign := range []string{owner, other} {
		if models := call(foreign, "GET", "/api/models", nil, 200); bytes.Contains(models, []byte(`"provider":"personal-cli"`)) {
			t.Fatal("foreign account received a personal CLI Provider")
		}
	}
	call(member, "PUT", sharedSession+"/settings", map[string]string{"provider": "personal-cli", "modelId": "test"}, 200)

	type activeCLI struct {
		handle  string
		bearer  string
		request string
	}
	startCLI := func() activeCLI {
		t.Helper()
		requestID := uuid.NewV7().String()
		call(member, "POST", sharedSession+"/messages", api.MessageInput{Id: requestID, Text: "Private CLI input"}, 202)
		var open dexoar.OpenParams
		select {
		case open = <-cli.opened:
		case <-ctx.Done():
			t.Fatal("account CLI did not open a Runner session")
		}
		if open.Cwd != project || open.RuntimeID != "test-cli" {
			t.Fatal("account CLI did not open on the selected project")
		}
		var servers []struct {
			Headers map[string]string `json:"headers"`
		}
		if err := json.Unmarshal(open.MCPServers, &servers); err != nil || len(servers) != 1 || servers[0].Headers["Authorization"] == "" {
			t.Fatal("account CLI did not receive a turn grant")
		}
		select {
		case input := <-cli.input:
			if input.HandleID != open.HandleID || !strings.Contains(input.Text, "Private CLI input") {
				t.Fatal("unexpected input in account CLI Runner session")
			}
		case <-ctx.Done():
			t.Fatal("account CLI did not dispatch to the Runner")
		}
		return activeCLI{handle: open.HandleID, bearer: servers[0].Headers["Authorization"], request: requestID}
	}
	emit := func(turn activeCLI, raw string) {
		t.Helper()
		if err := rpc.Notify(ctx, outbound.MethodDexOAREvent, outbound.DexOAREventParams{
			HandleID: turn.handle, SessionID: turn.handle, Event: []byte(raw),
		}); err != nil {
			t.Fatal("failed to publish test OAR event")
		}
	}
	invokeCLI := func(turn activeCLI, path, cookie, promptName string, want ...int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{
				"name": "call_tool",
				"arguments": map[string]any{
					"name": "prompt_create", "arguments": map[string]string{"name": promptName, "body": "CLI private Prompt"},
				},
				"_meta": map[string]any{
					"io.modelcontextprotocol/protocolVersion":    "2026-07-28",
					"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "fixture", "version": "1"},
					"io.modelcontextprotocol/clientCapabilities": map[string]any{},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", turn.bearer)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("MCP-Protocol-Version", "2026-07-28")
		req.Header.Set("Mcp-Method", "tools/call")
		req.Header.Set("Mcp-Name", "call_tool")
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "dex_session", Value: cookie})
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		reply, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(want, res.StatusCode) || (res.StatusCode == http.StatusOK && !bytes.Contains(reply, []byte(promptName))) {
			t.Fatalf("CLI MCP status %d, want %v", res.StatusCode, want)
		}
	}

	verifyDenied := func(turn activeCLI) {
		t.Helper()
		eventually(t, "denied CLI receipt", func() (bool, any) {
			var raw string
			err := conn.QueryRowContext(ctx, `SELECT result FROM operations WHERE user_id = ? AND action = 'account-cli' AND source_request_id = ?`,
				users[1], turn.request).Scan(&raw)
			var receipt struct {
				Answer, Failure string
			}
			return err == nil && json.Unmarshal([]byte(raw), &receipt) == nil &&
				receipt.Answer == "" && receipt.Failure == account.ErrDenied.Error(), err
		})
	}

	turn := startCLI()
	emit(turn, `{"kind":"task_started","taskId":"fixture-task","description":"Personal CLI task","taskType":"other","background":true}`)
	eventually(t, "account CLI runtime", func() (bool, any) {
		raw, status := request(member, "GET", sharedSession+"/cli-runtime", nil)
		var state api.CLIRuntime
		err := json.Unmarshal(raw, &state)
		return status == 200 && err == nil && state.Active && state.Running &&
			state.Tasks != nil && len(*state.Tasks) == 1 && (*state.Tasks)[0].Id == "fixture-task", status
	})
	stopRoute := sharedSession + "/cli-tasks/fixture-task/stop"
	for _, foreign := range []string{owner, other} {
		call(foreign, "GET", sharedSession+"/cli-runtime", nil, 404)
		call(foreign, "POST", stopRoute, nil, 404)
		invokeCLI(turn, "/api/cli/mcp", foreign, "foreign-cli", 403)
	}
	invokeCLI(turn, "/machine/other-runner/mcp", "", "foreign-runner", 403)
	invokeCLI(turn, "/api/cli/mcp", member, "personal-cli-prompt", 200)
	invokeCLI(turn, machine+"/mcp", "", "runner-cli-prompt", 200)
	call(member, "POST", stopRoute, nil, 200)
	select {
	case stop := <-cli.stopped:
		if stop.HandleID != turn.handle || stop.TaskID != "fixture-task" {
			t.Fatal("stop did not target the member's CLI task")
		}
	case <-ctx.Done():
		t.Fatal("Runner did not receive a stop")
	}
	emit(turn, `{"kind":"text_delta","text":"Private CLI result"}`)
	emit(turn, `{"kind":"turn_ended","outcome":{"kind":"completed"}}`)
	eventually(t, "private CLI result", func() (bool, any) {
		body, status := request(member, "GET", sharedSession+historyRoute, nil)
		return status == 200 && bytes.Contains(body, []byte("Private CLI result")), status
	})
	invokeCLI(turn, "/api/cli/mcp", "", "closed-turn-cli", 401)
	for i, credential := range tokens {
		body := call(credential, "GET", "/api/settings/prompts", nil, 200)
		if bytes.Contains(body, []byte("personal-cli-prompt")) != (i == 1) ||
			bytes.Contains(body, []byte("runner-cli-prompt")) != (i == 1) ||
			bytes.Contains(body, []byte("foreign-cli")) {
			t.Fatal("CLI Prompt was visible outside the initiating account")
		}
	}

	turn = startCLI()
	grantShared(false)
	call(member, "POST", stopRoute, nil, 403)
	call(member, "POST", sharedSession+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Bot revoked"}, 403)
	call(member, "PUT", sharedSession+"/project", changeProject, 403)
	call(member, "POST", sharedPath+"/runner/reset", nil, 404)
	invokeCLI(turn, "/api/cli/mcp", "", "revoked-bot-cli", 403, 401)
	grantShared(true)
	invokeCLI(turn, "/api/cli/mcp", "", "regranted-bot-cli", 403, 401)
	emit(turn, `{"kind":"turn_ended","outcome":{"kind":"completed"}}`)
	verifyDenied(turn)

	turn = startCLI()
	call(member, "DELETE", cliProvider, nil, 200)
	call(member, "POST", stopRoute, nil, 403)
	call(member, "POST", sharedSession+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Provider removed"}, 403)
	call(member, "PUT", sharedSession+"/project", changeProject, 403)
	call(member, "POST", sharedPath+"/runner/reset", nil, 403)
	invokeCLI(turn, "/api/cli/mcp", "", "revoked-provider-cli", 403, 401)
	configureCLI()
	invokeCLI(turn, "/api/cli/mcp", "", "regranted-provider-cli", 403, 401)
	emit(turn, `{"kind":"turn_ended","outcome":{"kind":"completed"}}`)
	verifyDenied(turn)

	turn = startCLI()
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
	call(member, "POST", stopRoute, nil, 403)
	call(member, "POST", sharedSession+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Runner revoked"}, 403)
	call(member, "PUT", sharedSession+"/project", changeProject, 403)
	call(member, "POST", sharedPath+"/runner/reset", nil, 403)
	// Closing the Runner may also finish the native turn and remove the grant.
	_, mcpStatus := request(strings.TrimPrefix(turn.bearer, "Bearer "), "POST", "/api/cli/mcp", nil)
	if mcpStatus != 403 && mcpStatus != 401 {
		t.Fatal("revoked Runner left its CLI grant active")
	}
	verifyDenied(turn)
	if body := call(member, "GET", sharedSession+historyRoute, nil, 200); !bytes.Contains(body, []byte("Private CLI result")) {
		t.Fatal("revocation removed the previous private CLI result")
	}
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
	call(member, "POST", sharedSession+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Old CLI enrollment"}, 403)
	var nextBot api.Bot
	if err := json.Unmarshal(call(member, "POST", "/api/bots", map[string]string{"name": "Fresh CLI Bot"}, 201), &nextBot); err != nil {
		t.Fatal(err)
	}
	var nextSession api.Session
	if err := json.Unmarshal(call(member, "GET", "/api/bots/"+nextBot.ID+"/sessions/main", nil, 200), &nextSession); err != nil {
		t.Fatal(err)
	}
	sharedSession = fmt.Sprintf("/api/bots/%s/sessions/%d", nextBot.ID, nextSession.Id)
	call(member, "PUT", sharedSession+"/runner", update, 200)
	_ = nextWorkspace()
	call(member, "PUT", sharedSession+"/settings", map[string]string{"provider": "personal-cli", "modelId": "test"}, 200)
	call(member, "PUT", sharedSession+"/project", map[string]string{"cwd": project, "expectedRunnerId": "personal", "expectedEffectiveRunnerId": "personal"}, 200)
	rpc = freshRPC
	turn = startCLI()
	emit(turn, `{"kind":"text_delta","text":"Fresh CLI enrollment result"}`)
	emit(turn, `{"kind":"turn_ended","outcome":{"kind":"completed"}}`)
	eventually(t, "fresh CLI enrollment result", func() (bool, any) {
		body, status := request(member, "GET", sharedSession+historyRoute, nil)
		return status == 200 && bytes.Contains(body, []byte("Fresh CLI enrollment result")), status
	})
	call(member, "POST", sessionPath+"/messages", api.MessageInput{Id: uuid.NewV7().String(), Text: "Old lease after reenrollment"}, 403)
	for _, credential := range tokens {
		body := call(credential, "GET", "/api/settings/prompts", nil, 200)
		for _, name := range []string{"foreign-cli", "foreign-runner", "closed-turn-cli", "revoked-bot-cli", "regranted-bot-cli", "revoked-provider-cli", "regranted-provider-cli"} {
			if bytes.Contains(body, []byte(name)) {
				t.Fatalf("denied CLI call stored a Prompt named %s", name)
			}
		}
	}
	call(member, "DELETE", ownRunner, nil, 409)
	call(member, "DELETE", cliProvider, nil, 200)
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
	const backupPath = "/api/system/backup"
	var backup api.BackupSystemDatabase200JSONResponse
	call(tokens[1], "POST", backupPath, nil, 403)
	if err := json.Unmarshal(call(owner, "POST", backupPath, nil, 200), &backup); err != nil {
		t.Fatal(err)
	}
	if !filepath.IsLocal(backup.Name) || filepath.Base(backup.Name) != backup.Name {
		t.Fatalf("invalid backup name in metadata: %q", backup.Name)
	}
	info, err := os.Stat(filepath.Join(dir, "backups", backup.Name))
	if err != nil {
		t.Fatal(err)
	}
	if backup.CreatedAt <= 0 || info.Size() != backup.SizeBytes || info.Mode().Perm() != 0o600 {
		t.Fatalf("unexpected backup metadata or permissions: %+v, %v", backup, info.Mode())
	}
	for _, path := range []string{
		"POST /api/maintenance", "DELETE /api/maintenance", "PUT /api/system/settings",
		"POST /api/system/check-update", "POST /api/system/upgrade", "POST /api/system/restart",
		"POST /api/system/cancel", "GET /api/system/logs",
		"POST /api/settings/runners/probe",
	} {
		method, endpoint, _ := strings.Cut(path, " ")
		for _, token := range tokens[1:] {
			call(token, method, endpoint, nil, 403)
		}
	}
	for _, path := range []string{"GET /api/settings/preview", "PUT /api/settings/preview"} {
		method, endpoint, _ := strings.Cut(path, " ")
		for _, token := range tokens[1:] {
			call(token, method, endpoint, nil, 403)
		}
	}
	call(owner, "GET", "/api/settings/preview", nil, 200)
	call(member, "POST", "/api/settings/oar-runtimes", map[string]string{"runnerId": "local"}, 403)
	call(member, "POST", "/api/settings/oar-setup", map[string]string{"runnerId": "local", "runtimeId": "codex", "action": "login"}, 403)
	const docker = "/api/settings/docker-runners"
	call(owner, "GET", docker, nil, 200)
	call(owner, "PUT", docker+"/hosts/"+ids[0], map[string]string{
		"imageId": "sha256:" + strings.Repeat("a", 64),
		"origin":  "https://dex.example.test",
	}, 200)
	for _, path := range []string{"PUT " + docker + "/hosts/" + ids[0],
		"GET " + docker, "POST " + docker, "GET " + docker + "/missing",
		"DELETE " + docker + "/missing", "POST " + docker + "/missing/start", "POST " + docker + "/missing/stop"} {
		method, endpoint, _ := strings.Cut(path, " ")
		call(member, method, endpoint, nil, 403)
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
