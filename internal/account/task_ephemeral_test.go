package account

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/task"
)

func TestAccountTaskEphemeralRunnerDeliveryTools(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	dir := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err := conn.ExecContext(ctx, `INSERT INTO access_token (id, token) VALUES (1, 'owner-test-token')`); err != nil {
		t.Fatal(err)
	}
	if err := InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)

	const (
		hostID      = "docker-host"
		ephemeralID = "docker-0123456789abcdef0123456789abcdef"
		providerID  = "openai"
		modelID     = "gpt-5.4"
	)
	workDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(workDir, "hello.txt"), []byte("ephemeral-ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{
			`INSERT INTO providers (id, name, api, base_url, api_key, models, owner_id, created_at) VALUES (?, 'OpenAI', 'openai-responses', 'https://api.openai.com/v1', 'sk-test', ?, 'owner', 1)`,
			[]any{providerID, modelID},
		},
		{
			`INSERT INTO bots (id, name, model_provider, model_id, owner_id, created_at) VALUES ('coder', 'Coder', ?, ?, 'owner', 1), ('collab', 'Collaborator', ?, ?, 'owner', 2), ('outsider', 'Outsider', ?, ?, 'owner', 3)`,
			[]any{providerID, modelID, providerID, modelID, providerID, modelID},
		},
		{
			`INSERT INTO runners (id, name, kind, owner_id, created_at, updated_at) VALUES (?, 'Docker Host', 'runner', 'owner', 1, 1), (?, 'Task Container', 'runner', 'owner', 2, 2)`,
			[]any{hostID, ephemeralID},
		},
		{
			`INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES (?, 'sha256:fixture', 'https://dex.example')`,
			[]any{hostID},
		},
		{
			`INSERT INTO docker_runners (runner_id, host_id, marker, container_id, phase) VALUES (?, ?, 'marker-eph', 'container-eph', 'ready')`,
			[]any{ephemeralID, hostID},
		},
	} {
		if _, err := conn.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("%s: %v", stmt.query, err)
		}
	}

	// Start a real runner.Manager and connect an in-process outbound runner serving workDir.
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dir, Queries: q, DB: conn})
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	code, err := mgr.Runners().IssuePersonalCode(ctx, "owner", ephemeralID)
	if err != nil {
		t.Fatal(err)
	}
	runnerToken, err := mgr.Runners().Enroll(ctx, ephemeralID, code)
	if err != nil {
		t.Fatal(err)
	}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sock, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
		if err != nil {
			return
		}
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		_ = mgr.Runners().Accept(r.Context(), ephemeralID, tok, sock)
	}))
	t.Cleanup(wsSrv.Close)
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	socket, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer " + runnerToken}},
		Subprotocols: []string{outbound.Version},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = outbound.Serve(context.WithoutCancel(ctx), socket, node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: workDir}))
	}()
	t.Cleanup(func() {
		_ = socket.CloseNow()
		<-served
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := mgr.Runners().PersonalConnection(ctx, "owner", ephemeralID); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for outbound ephemeral runner to connect")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Create an ephemeral Task with collab as collaborator and run real delivery start via task.Service.
	tasks := task.New(conn, nil).ForUser("owner")
	tasks.ConfigureDocker(mgr.Docker())
	tasks.SetDeliveryAuthorization(PinTaskDelivery)
	created, err := tasks.CreateTask(ctx, task.Owner, db.SourceUser, task.CreateTaskParams{
		Title:         "Ephemeral Delivery",
		AssigneeBotID: "coder",
		EphemeralRunner: &task.EphemeralRunnerConfig{
			Workdir:            workDir,
			CollaboratorBotIDs: []string{"collab"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateTaskRunnerLease(ctx, sqlc.CreateTaskRunnerLeaseParams{
		RunnerID: ephemeralID, TaskID: created.ID, Generation: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Transition to in_progress; real CompleteDelivery calls EnsureTaskRunner -> startDelivery -> PinTaskDelivery.
	status := task.StatusInProgress
	if _, err := tasks.UpdateTask(ctx, created.ID, task.UpdateParams{Status: &status}); err != nil {
		t.Fatal(err)
	}
	started, err := q.GetTask(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !started.ResponsibleSessionID.Valid {
		t.Fatal("delivery did not create a responsible session")
	}
	deliverySession, err := q.GetSession(ctx, started.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	if deliverySession.RunnerID != ephemeralID || deliverySession.Cwd != workDir {
		t.Fatalf("delivery session = (%q, %q), want (%q, %q)", deliverySession.RunnerID, deliverySession.Cwd, ephemeralID, workDir)
	}

	// Verify PinTaskDelivery pinned the ephemeral Task Runner (not Bot default host, no personal enrollment).
	var deliveryGrant string
	if err := conn.QueryRowContext(ctx, `SELECT grant FROM task_delivery_grants WHERE task_id = ? AND user_id = 'owner' AND generation = ?`, started.ID, started.Generation).Scan(&deliveryGrant); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(deliveryGrant, ephemeralID) || !strings.Contains(deliveryGrant, started.ID) {
		t.Fatalf("delivery grant did not pin ephemeral task runner: %s", deliveryGrant)
	}
	if enrollment, err := q.AccountSessionRunnerEnrollment(ctx, deliverySession.ID); err != nil || enrollment != "" {
		t.Fatalf("ephemeral runner must not expand into personal enrollment: %q, %v", enrollment, err)
	}

	// Wire Chat with real hostEnvs = mgr and assign execution IDs to sessions.
	chats := NewChats(ctx, conn, dir, nil, nil)
	chats.SetIntegrationVault(nil, nil)
	chats.SetHostRunners(mgr)
	chats.SetCLI(mgr.Runners(), nil)
	t.Cleanup(func() { _ = chats.Close(context.Background()) })
	chat, err := chats.For("owner")
	if err != nil {
		t.Fatal(err)
	}

	model := engine.ModelRef{Provider: providerID, ModelID: modelID}
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 101 WHERE id = ?`, deliverySession.ID); err != nil {
		t.Fatal(err)
	}
	deliveryCall := engine.TaskContext{
		BotID:          "coder",
		ConversationID: 101,
		AccountGrant:   deliveryGrant,
		AccountModel:   model,
	}

	// 1. Authorized assignee opens controlled workspace and reads via openHostTool.
	handle, cwd, err := chat.openHostTool(ctx, deliveryCall)
	if err != nil {
		t.Fatalf("assignee openHostTool failed: %v", err)
	}
	if cwd != workDir {
		_ = handle.Close(ctx)
		t.Fatalf("assignee cwd = %q, want %q", cwd, workDir)
	}
	execEnv, err := handle.Env(ctx, cwd, nil)
	if err != nil {
		_ = handle.Close(ctx)
		t.Fatal(err)
	}
	exists, err := execEnv.Exists(ctx, filepath.Join(workDir, "hello.txt"))
	_ = handle.Close(ctx)
	if err != nil || !exists {
		t.Fatalf("assignee Exists(hello.txt) = (%v, %v), want true", exists, err)
	}

	// 2. Authorized collaborator Session opens the SAME controlled workspace and writes.
	collabSession, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		UserID: "owner", BotID: "collab", ChannelKey: "chat:collab-eph", Title: "Collab", CreatedAt: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: collabSession.ID, BotID: "collab", RunnerID: ephemeralID}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: collabSession.ID, BotID: "collab", Cwd: workDir}); err != nil {
		t.Fatal(err)
	}
	if err := q.GrantTaskRunnerSession(ctx, sqlc.GrantTaskRunnerSessionParams{
		TaskID: started.ID, Generation: started.Generation, SessionID: collabSession.ID, BotID: "collab",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 102 WHERE id = ?`, collabSession.ID); err != nil {
		t.Fatal(err)
	}
	collabSession, err = q.GetSession(ctx, collabSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	collabBinding, err := sessionRunnerGrant(ctx, q, collabSession)
	if err != nil {
		t.Fatalf("collaborator sessionRunnerGrant failed: %v", err)
	}
	collabGrant, err := pinChatAuthorization(ctx, q, "owner", "collab", "collab", model, collabBinding)
	if err != nil {
		t.Fatal(err)
	}
	collabCall := engine.TaskContext{
		BotID:          "collab",
		ConversationID: 102,
		AccountGrant:   collabGrant,
		AccountModel:   model,
	}
	cHandle, cCwd, err := chat.openHostTool(ctx, collabCall)
	if err != nil {
		t.Fatalf("collaborator openHostTool failed: %v", err)
	}
	cEnv, err := cHandle.Env(ctx, cCwd, nil)
	if err != nil {
		_ = cHandle.Close(ctx)
		t.Fatal(err)
	}
	if err := cEnv.WriteFile(ctx, filepath.Join(workDir, "collab.txt"), []byte("collab-ok")); err != nil {
		_ = cHandle.Close(ctx)
		t.Fatalf("collaborator WriteFile failed: %v", err)
	}
	_ = cHandle.Close(ctx)

	// 3. External Session (ungranted bot) is denied without falling back to host.
	outsiderSession, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		UserID: "owner", BotID: "outsider", ChannelKey: "chat:outsider", Title: "Outsider", CreatedAt: 11,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: outsiderSession.ID, BotID: "outsider", RunnerID: ephemeralID}); err != nil {
		t.Fatal(err)
	}
	outsiderSession, err = q.GetSession(ctx, outsiderSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessionRunnerGrant(ctx, q, outsiderSession); !errors.Is(err, ErrDenied) {
		t.Fatalf("external sessionRunnerGrant = %v, want ErrDenied", err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 103 WHERE id = ?`, outsiderSession.ID); err != nil {
		t.Fatal(err)
	}
	outsiderCall := engine.TaskContext{
		BotID:          "outsider",
		ConversationID: 103,
		AccountGrant:   deliveryGrant,
		AccountModel:   model,
	}
	if _, _, err := chat.openHostTool(ctx, outsiderCall); !errors.Is(err, ErrDenied) {
		t.Fatalf("external openHostTool with replayed grant = %v, want ErrDenied", err)
	}
	if _, _, _, err := chat.openHostExecutionForRunner(ctx, outsiderCall, ephemeralID, nil, false); !errors.Is(err, ErrDenied) {
		t.Fatalf("external openHostExecutionForRunner = %v, want ErrDenied", err)
	}

	// 4. Removing collaborator immediately revokes collaborator workspace access.
	if err := tasks.RemoveRunnerCollaborator(ctx, started.ID, "collab"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := chat.openHostTool(ctx, collabCall); !errors.Is(err, ErrDenied) {
		t.Fatalf("revoked collaborator openHostTool = %v, want ErrDenied", err)
	}

	// 5. Demoting admin immediately revokes delivery workspace access (admin epoch changed).
	admin2Code, err := Create(ctx, conn, "owner", "Admin2", "admin")
	if err != nil {
		t.Fatal(err)
	}
	admin2Token, err := Claim(ctx, conn, admin2Code)
	if err != nil {
		t.Fatal(err)
	}
	admin2, err := Authenticate(ctx, q, admin2Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ChangeUserAccess(ctx, sqlc.ChangeUserAccessParams{
		ActorID: admin2.ID, UserID: "owner", NewRole: sql.NullString{String: "user", Valid: true}, Suspend: -1, Now: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := chat.openHostTool(ctx, deliveryCall); !errors.Is(err, ErrDenied) {
		t.Fatalf("demoted admin openHostTool = %v, want ErrDenied", err)
	}
}

func TestAccountOAREphemeralTaskDeliveryAndTools(t *testing.T) {
	t.Parallel()
	ctx, dir := t.Context(), t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)

	const (
		hostID      = "docker-host-oar"
		ephemeralID = "docker-fedcba9876543210fedcba9876543210"
		providerID  = "oar-test"
		modelID     = "oar-model"
	)
	workDir := filepath.Join(dir, "oar-workspace")
	if err := os.MkdirAll(workDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "init.txt"), []byte("oar-workspace-data"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := conn.ExecContext(ctx, `INSERT INTO access_token (id, token) VALUES (1, 'owner-oar-token')`); err != nil {
		t.Fatal(err)
	}
	if err := InitializeInstallation(ctx, conn, ""); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{
			`INSERT INTO providers (id, name, api, args, runner_id, models, created_at, owner_id) VALUES (?, 'OAR Test', 'oar', 'claude', 'local', ?, 1, 'owner')`,
			[]any{providerID, modelID},
		},
		{
			`INSERT INTO bots (id, name, model_provider, model_id, created_at, owner_id) VALUES ('coder', 'Coder', ?, ?, 1, 'owner'), ('collab', 'Collab', ?, ?, 1, 'owner')`,
			[]any{providerID, modelID, providerID, modelID},
		},
		{
			`INSERT INTO runners (id, name, kind, created_at, updated_at, owner_id) VALUES (?, 'Docker Host', 'runner', 1, 1, 'owner'), (?, 'Ephemeral OAR', 'runner', 1, 1, 'owner')`,
			[]any{hostID, ephemeralID},
		},
		{
			`INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES (?, 'sha256:fixture', 'https://dex.example')`,
			[]any{hostID},
		},
		{
			`INSERT INTO docker_runners (runner_id, host_id, marker, container_id, phase) VALUES (?, ?, 'marker-oar', 'container-oar', 'ready')`,
			[]any{ephemeralID, hostID},
		},
	} {
		if _, err := conn.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("%s: %v", stmt.query, err)
		}
	}

	// Start a real runner.Manager and connect an in-process outbound runner whose default Cwd is NOT workDir,
	// so relative Exists("init.txt") only succeeds when the configured Task workDir is passed to handle.Env.
	otherDir := t.TempDir()
	mgr := runner.NewManager(runner.ManagerConfig{DataDir: dir, Queries: q, DB: conn})
	t.Cleanup(func() { _ = mgr.Close(context.Background()) })

	code, err := mgr.Runners().IssuePersonalCode(ctx, "owner", ephemeralID)
	if err != nil {
		t.Fatal(err)
	}
	runnerToken, err := mgr.Runners().Enroll(ctx, ephemeralID, code)
	if err != nil {
		t.Fatal(err)
	}
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sock, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{outbound.Version}})
		if err != nil {
			return
		}
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		_ = mgr.Runners().Accept(r.Context(), ephemeralID, tok, sock)
	}))
	t.Cleanup(wsSrv.Close)
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	socket, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer " + runnerToken}},
		Subprotocols: []string{outbound.Version},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = outbound.Serve(context.WithoutCancel(ctx), socket, node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: otherDir}))
	}()
	t.Cleanup(func() {
		_ = socket.CloseNow()
		<-served
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := mgr.Runners().PersonalConnection(ctx, "owner", ephemeralID); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for outbound ephemeral runner to connect")
		}
		time.Sleep(10 * time.Millisecond)
	}

	tasks := task.New(conn, nil).ForUser("owner")
	tasks.ConfigureDocker(mgr.Docker())
	tasks.SetDeliveryAuthorization(PinTaskDelivery)
	created, err := tasks.CreateTask(ctx, task.Owner, db.SourceUser, task.CreateTaskParams{
		Title:         "OAR Ephemeral Delivery",
		AssigneeBotID: "coder",
		EphemeralRunner: &task.EphemeralRunnerConfig{
			Workdir:            workDir,
			CollaboratorBotIDs: []string{"collab"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.CreateTaskRunnerLease(ctx, sqlc.CreateTaskRunnerLeaseParams{
		RunnerID: ephemeralID, TaskID: created.ID, Generation: 1,
	}); err != nil {
		t.Fatal(err)
	}
	status := task.StatusInProgress
	if _, err := tasks.UpdateTask(ctx, created.ID, task.UpdateParams{Status: &status}); err != nil {
		t.Fatal(err)
	}
	started, err := q.GetTask(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	deliverySession, err := q.GetSession(ctx, started.ResponsibleSessionID.Int64)
	if err != nil {
		t.Fatal(err)
	}
	var deliveryGrant string
	if err := conn.QueryRowContext(ctx, `SELECT grant FROM task_delivery_grants WHERE task_id = ? AND user_id = 'owner' AND generation = ?`, started.ID, started.Generation).Scan(&deliveryGrant); err != nil {
		t.Fatal(err)
	}
	var auth chatAuthorization
	if err := json.Unmarshal([]byte(deliveryGrant), &auth); err != nil || auth.CLI == nil {
		t.Fatalf("expected CLI authorization in delivery grant, got %q, err=%v", deliveryGrant, err)
	}

	// Find the real first-turn wake submission_id queued for this task delivery.
	var wakeSourceID string
	if err := conn.QueryRowContext(ctx, `SELECT submission_id FROM task_inputs WHERE task_id = ? AND user_id = 'owner' AND generation = ?`, started.ID, started.Generation).Scan(&wakeSourceID); err != nil {
		t.Fatal(err)
	}

	chats := NewChats(ctx, conn, dir, nil, nil)
	chats.SetIntegrationVault(nil, nil)
	chats.SetHostRunners(mgr)
	chats.SetCLI(mgr.Runners(), nil)
	t.Cleanup(func() { _ = chats.Close(context.Background()) })
	chat, err := chats.For("owner")
	if err != nil {
		t.Fatal(err)
	}

	model := engine.ModelRef{Provider: providerID, ModelID: modelID}
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 201 WHERE id = ?`, deliverySession.ID); err != nil {
		t.Fatal(err)
	}

	// 1. First-turn task_wake with empty Origin and EntryKind="dex.task_wake" passes cliDispatchScope.
	wakeReq := engine.CLIRequest{
		RequestID:    wakeSourceID,
		Ref:          engine.Ref{BotID: "coder", ID: 201},
		Target:       &engine.CLITarget{Model: model, RunnerID: ephemeralID, Cwd: workDir},
		EntryKind:    "dex.task_wake",
		Origin:       "",
		AccountGrant: deliveryGrant,
	}
	if _, _, err := chat.cliDispatchScope(ctx, q, wakeReq, *auth.CLI, true); err != nil {
		t.Fatalf("first-turn OAR task_wake cliDispatchScope failed: %v", err)
	}
	// Empty Origin with non-task_wake EntryKind must be rejected (no generic allow).
	badKindReq := wakeReq
	badKindReq.EntryKind = "dex.user"
	if _, _, err := chat.cliDispatchScope(ctx, q, badKindReq, *auth.CLI, true); !errors.Is(err, ErrDenied) {
		t.Fatalf("empty origin with dex.user should be denied, got: %v", err)
	}

	deliveryCall := engine.TaskContext{
		BotID:          "coder",
		ConversationID: 201,
		AccountGrant:   deliveryGrant,
		AccountModel:   model,
	}

	// 2. Both default (empty runnerID) and explicit (ephemeralID) tool entry points succeed and use configured workDir.
	for _, rid := range []string{"", ephemeralID} {
		execEnv, _, release, err := chat.openHostExecutionForRunner(ctx, deliveryCall, rid, nil, false)
		if err != nil {
			t.Fatalf("openHostExecutionForRunner(runnerID=%q) failed: %v", rid, err)
		}
		exists, err := execEnv.Exists(ctx, "init.txt")
		release()
		if err != nil || !exists {
			t.Fatalf("openHostExecutionForRunner(runnerID=%q) relative Exists(init.txt) = (%v, %v), want true (configured workDir)", rid, exists, err)
		}
	}

	// 3. Authorized collaborator OAR Session opens the same workspace via both default and explicit entry points.
	collabSession, err := q.EnsureSession(ctx, sqlc.EnsureSessionParams{
		UserID: "owner", BotID: "collab", ChannelKey: "chat:oar-collab", Title: "OAR Collab", CreatedAt: 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.SetSessionRunner(ctx, sqlc.SetSessionRunnerParams{ID: collabSession.ID, BotID: "collab", RunnerID: ephemeralID}); err != nil {
		t.Fatal(err)
	}
	if err := q.SetSessionCwd(ctx, sqlc.SetSessionCwdParams{ID: collabSession.ID, BotID: "collab", Cwd: workDir}); err != nil {
		t.Fatal(err)
	}
	if err := q.GrantTaskRunnerSession(ctx, sqlc.GrantTaskRunnerSessionParams{
		TaskID: started.ID, Generation: started.Generation, SessionID: collabSession.ID, BotID: "collab",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `UPDATE sessions SET execution_id = 202 WHERE id = ?`, collabSession.ID); err != nil {
		t.Fatal(err)
	}
	collabSession, err = q.GetSession(ctx, collabSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	collabGrant, err := PinTaskDelivery(ctx, q, collabSession)
	if err != nil {
		t.Fatalf("collaborator PinTaskDelivery failed: %v", err)
	}
	collabCall := engine.TaskContext{
		BotID:          "collab",
		ConversationID: 202,
		AccountGrant:   collabGrant,
		AccountModel:   model,
	}
	for _, rid := range []string{"", ephemeralID} {
		execEnv, _, release, err := chat.openHostExecutionForRunner(ctx, collabCall, rid, nil, false)
		if err != nil {
			t.Fatalf("collaborator openHostExecutionForRunner(runnerID=%q) failed: %v", rid, err)
		}
		if err := execEnv.WriteFile(ctx, "collab-oar.txt", []byte("ok")); err != nil {
			release()
			t.Fatalf("collaborator WriteFile(runnerID=%q) failed: %v", rid, err)
		}
		release()
	}

	// 4. Revoking collaborator blocks both default and explicit tool entry points.
	if err := tasks.RemoveRunnerCollaborator(ctx, started.ID, "collab"); err != nil {
		t.Fatal(err)
	}
	for _, rid := range []string{"", ephemeralID} {
		if _, _, _, err := chat.openHostExecutionForRunner(ctx, collabCall, rid, nil, false); !errors.Is(err, ErrDenied) {
			t.Fatalf("revoked collaborator openHostExecutionForRunner(runnerID=%q) = %v, want ErrDenied", rid, err)
		}
	}

	// 5. Demoting admin blocks first-turn cliDispatchScope and both default/explicit tool entry points (no host fallback).
	admin2Code, err := Create(ctx, conn, "owner", "Admin2OAR", "admin")
	if err != nil {
		t.Fatal(err)
	}
	admin2Token, err := Claim(ctx, conn, admin2Code)
	if err != nil {
		t.Fatal(err)
	}
	admin2, err := Authenticate(ctx, q, admin2Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.ChangeUserAccess(ctx, sqlc.ChangeUserAccessParams{
		ActorID: admin2.ID, UserID: "owner", NewRole: sql.NullString{String: "user", Valid: true}, Suspend: -1, Now: sql.NullInt64{Int64: time.Now().UnixMilli(), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := chat.cliDispatchScope(ctx, q, wakeReq, *auth.CLI, true); !errors.Is(err, ErrDenied) {
		t.Fatalf("demoted admin cliDispatchScope = %v, want ErrDenied", err)
	}
	for _, rid := range []string{"", ephemeralID} {
		if _, _, _, err := chat.openHostExecutionForRunner(ctx, deliveryCall, rid, nil, false); !errors.Is(err, ErrDenied) {
			t.Fatalf("demoted admin openHostExecutionForRunner(runnerID=%q) = %v, want ErrDenied", rid, err)
		}
	}
}
