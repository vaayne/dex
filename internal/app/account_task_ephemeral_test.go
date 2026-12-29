package app_test

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/account"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
	tasktools "github.com/vaayne/dex/internal/task/tools"
)

func TestUserAndAdminIsolateEphemeralTaskRunners(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	dir := t.TempDir()
	ownerToken, err := installationTokenForTest(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	memberCode, err := account.Create(ctx, conn, "owner", "Member", "user")
	if err != nil {
		t.Fatal(err)
	}
	memberToken, err := account.Claim(ctx, conn, memberCode)
	if err != nil {
		t.Fatal(err)
	}
	member, err := account.Authenticate(ctx, sqlc.New(conn), memberToken)
	if err != nil {
		t.Fatal(err)
	}

	admin2Code, err := account.Create(ctx, conn, "owner", "Second Admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	admin2Token, err := account.Claim(ctx, conn, admin2Code)
	if err != nil {
		t.Fatal(err)
	}
	admin2, err := account.Authenticate(ctx, sqlc.New(conn), admin2Token)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := conn.ExecContext(ctx, `
		INSERT INTO bots (id, name, model_provider, model_id, owner_id, created_at, shareable)
		VALUES ('coder', 'Coder', '', '', 'owner', 1, 1),
		       ('collab', 'Collaborator', '', '', 'owner', 2, 1),
		       ('admin2-bot', 'Admin2 Bot', '', '', ?, 3, 0);
	`, admin2.ID); err != nil {
		t.Fatal(err)
	}
	for _, userID := range []string{member.ID, admin2.ID} {
		for _, botID := range []string{"coder", "collab"} {
			if err := (account.Grant{Actor: "owner", User: userID, Kind: "bot", ID: botID}).Set(ctx, conn, true); err != nil {
				t.Fatal(err)
			}
		}
	}

	instance, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(instance.Handler())
	t.Cleanup(srv.Close)

	request := func(token, method, path string, input any, want int, output any) {
		t.Helper()
		var encoded []byte
		if input != nil {
			var err error
			encoded, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(encoded))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, want, body)
		}
		if output != nil {
			if err := json.Unmarshal(body, output); err != nil {
				t.Fatal(err)
			}
		}
	}

	// 1. Docker host list is admin-only.
	request(memberToken, http.MethodGet, "/api/settings/docker-runners/hosts", nil, http.StatusForbidden, nil)
	request(ownerToken, http.MethodGet, "/api/settings/docker-runners/hosts", nil, http.StatusOK, nil)
	request(admin2Token, http.MethodGet, "/api/settings/docker-runners/hosts", nil, http.StatusOK, nil)

	// 2. Regular user cannot configure ephemeral Docker Runner on POST/PATCH /api/tasks*,
	//    nor call any of the three dedicated ephemeral-runner routes, while ordinary tasks work.
	request(memberToken, http.MethodPost, "/api/tasks", api.TaskCreate{
		AssigneeBotId:   "coder",
		Title:           "Member ephemeral enabled",
		EphemeralRunner: &api.TaskEphemeralRunnerInput{Enabled: true},
	}, http.StatusForbidden, nil)
	request(memberToken, http.MethodPost, "/api/tasks", api.TaskCreate{
		AssigneeBotId:   "coder",
		Title:           "Member ephemeral disabled",
		EphemeralRunner: &api.TaskEphemeralRunnerInput{Enabled: false},
	}, http.StatusForbidden, nil)

	var memberTask api.TaskSummary
	request(memberToken, http.MethodPost, "/api/tasks", api.TaskCreate{
		AssigneeBotId: "coder",
		Title:         "Member ordinary task",
	}, http.StatusCreated, &memberTask)

	request(memberToken, http.MethodPatch, "/api/tasks/"+memberTask.Key, map[string]any{
		"title":           "Member patch ephemeral",
		"ephemeralRunner": map[string]any{"enabled": true},
	}, http.StatusForbidden, nil)
	request(memberToken, http.MethodPatch, "/api/tasks/"+memberTask.Key, map[string]any{
		"title": "Member ordinary updated",
	}, http.StatusOK, &memberTask)
	if memberTask.Title != "Member ordinary updated" {
		t.Fatalf("ordinary task update: got %q", memberTask.Title)
	}

	request(memberToken, http.MethodGet, "/api/tasks/"+memberTask.Key+"/ephemeral-runner", nil, http.StatusForbidden, nil)
	request(memberToken, http.MethodDelete, "/api/tasks/"+memberTask.Key+"/ephemeral-runner", nil, http.StatusForbidden, nil)
	request(memberToken, http.MethodDelete, "/api/tasks/"+memberTask.Key+"/ephemeral-runner/collaborators/collab", nil, http.StatusForbidden, nil)

	// 3. Admin positive path: create, inspect, remove collaborator, destroy ephemeral runner.
	//    Collaborator bot must be accessible to the creating admin.
	request(ownerToken, http.MethodPost, "/api/tasks", api.TaskCreate{
		AssigneeBotId: "coder",
		Title:         "Owner foreign collaborator",
		EphemeralRunner: &api.TaskEphemeralRunnerInput{
			Enabled:            true,
			CollaboratorBotIds: new([]string{"admin2-bot"}),
		},
	}, http.StatusBadRequest, nil)

	var ownerTask api.TaskSummary
	request(ownerToken, http.MethodPost, "/api/tasks", api.TaskCreate{
		AssigneeBotId: "coder",
		Title:         "Owner ephemeral task",
		EphemeralRunner: &api.TaskEphemeralRunnerInput{
			Enabled:            true,
			Workdir:            new("/home/dex/workspace"),
			CollaboratorBotIds: new([]string{"collab"}),
		},
	}, http.StatusCreated, &ownerTask)

	var eph api.TaskEphemeralRunner
	request(ownerToken, http.MethodGet, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner", nil, http.StatusOK, &eph)
	if !eph.Enabled || eph.Workdir == nil || *eph.Workdir != "/home/dex/workspace" || !slices.Equal(eph.CollaboratorBotIds, []string{"collab"}) {
		t.Fatalf("owner ephemeral runner: %+v", eph)
	}

	// Member cannot access owner's ephemeral runner routes.
	request(memberToken, http.MethodGet, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner", nil, http.StatusForbidden, nil)
	request(memberToken, http.MethodDelete, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner", nil, http.StatusForbidden, nil)
	request(memberToken, http.MethodDelete, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner/collaborators/collab", nil, http.StatusForbidden, nil)

	// 4. Cross-admin strict Task user_id isolation: second admin cannot read, patch,
	//    inspect, destroy, or remove collaborators on owner's or member's Tasks.
	for _, foreignKey := range []string{ownerTask.Key, memberTask.Key} {
		request(admin2Token, http.MethodGet, "/api/tasks/"+foreignKey, nil, http.StatusNotFound, nil)
		request(admin2Token, http.MethodPatch, "/api/tasks/"+foreignKey, map[string]any{"title": "Hijacked"}, http.StatusNotFound, nil)
		request(admin2Token, http.MethodGet, "/api/tasks/"+foreignKey+"/ephemeral-runner", nil, http.StatusNotFound, nil)
		request(admin2Token, http.MethodDelete, "/api/tasks/"+foreignKey+"/ephemeral-runner", nil, http.StatusNotFound, nil)
		request(admin2Token, http.MethodDelete, "/api/tasks/"+foreignKey+"/ephemeral-runner/collaborators/collab", nil, http.StatusNotFound, nil)
	}

	// Owner's collaborator and ephemeral runner remain intact and operable by owner.
	request(ownerToken, http.MethodDelete, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner/collaborators/collab", nil, http.StatusNoContent, nil)
	request(ownerToken, http.MethodGet, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner", nil, http.StatusOK, &eph)
	if len(eph.CollaboratorBotIds) != 0 {
		t.Fatalf("collaborator not removed: %+v", eph.CollaboratorBotIds)
	}
	request(ownerToken, http.MethodDelete, "/api/tasks/"+ownerTask.Key+"/ephemeral-runner", nil, http.StatusNoContent, nil)

	// Second admin can create and manage their own ephemeral-runner Task.
	var admin2Task api.TaskSummary
	request(admin2Token, http.MethodPost, "/api/tasks", api.TaskCreate{
		AssigneeBotId: "admin2-bot",
		Title:         "Admin2 ephemeral task",
		EphemeralRunner: &api.TaskEphemeralRunnerInput{
			Enabled: true,
			Workdir: new("/home/dex/workspace"),
		},
	}, http.StatusCreated, &admin2Task)
	request(admin2Token, http.MethodGet, "/api/tasks/"+admin2Task.Key+"/ephemeral-runner", nil, http.StatusOK, &eph)
	if !eph.Enabled {
		t.Fatalf("admin2 ephemeral runner not enabled: %+v", eph)
	}
	request(ownerToken, http.MethodGet, "/api/tasks/"+admin2Task.Key+"/ephemeral-runner", nil, http.StatusNotFound, nil)
	request(ownerToken, http.MethodDelete, "/api/tasks/"+admin2Task.Key+"/ephemeral-runner", nil, http.StatusNotFound, nil)

	// 5. task_new and task_update tools explicitly reject ephemeralRunner.
	toolsSvc := tasktools.New(conn)
	tc := engine.TaskContext{BotID: "coder", Key: "coder/ephemeral-check"}
	if _, err := toolsSvc.New(ctx, tc, tasktools.TaskNewArgs{
		Title:           "Tool ephemeral",
		EphemeralRunner: jsontext.Value(`{"enabled":true}`),
	}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("task_new with ephemeralRunner: got %v, want ErrForbidden", err)
	}
	if _, err := toolsSvc.Update(ctx, tc, tasktools.TaskUpdateArgs{
		ID:              memberTask.Key,
		Title:           "Tool update ephemeral",
		EphemeralRunner: jsontext.Value(`{"enabled":true}`),
	}); !errors.Is(err, tasksvc.ErrForbidden) {
		t.Fatalf("task_update with ephemeralRunner: got %v, want ErrForbidden", err)
	}
}

func TestDemotedAdminCannotAccessManagedDockerRunnersViaGenericAPIs(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()

	dir := t.TempDir()
	ownerToken, err := installationTokenForTest(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(dir, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	admin2Code, err := account.Create(ctx, conn, "owner", "Second Admin", "admin")
	if err != nil {
		t.Fatal(err)
	}
	admin2Token, err := account.Claim(ctx, conn, admin2Code)
	if err != nil {
		t.Fatal(err)
	}
	recoveryCode, err := account.CreateRecoveryCode(ctx, conn, ownerToken)
	if err != nil {
		t.Fatal(err)
	}

	const (
		normalID  = "normal-box"
		hostID    = "docker-host-a"
		managedID = "docker-0123456789abcdef0123456789abcdef"
	)
	for _, stmt := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO bots (id, name, model_provider, model_id, owner_id, created_at) VALUES ('coder', 'Coder', '', '', 'owner', 1)`, nil},
		{`INSERT INTO runners (id, name, kind, owner_id, description, created_at, updated_at) VALUES (?, 'Normal Box', 'runner', 'owner', '', 1, 1), (?, 'Docker Host A', 'runner', 'owner', '', 2, 2), (?, 'Docker Child A', 'runner', 'owner', '', 3, 3)`, []any{normalID, hostID, managedID}},
		{`INSERT INTO docker_runner_hosts (runner_id, image_id, origin) VALUES (?, 'sha256:fixture', 'https://dex.example')`, []any{hostID}},
		{`INSERT INTO docker_runners (runner_id, host_id, marker, container_id, phase) VALUES (?, ?, 'marker-a', 'container-a', 'ready')`, []any{managedID, hostID}},
	} {
		if _, err := conn.ExecContext(ctx, stmt.query, stmt.args...); err != nil {
			t.Fatalf("%s: %v", stmt.query, err)
		}
	}

	instance, err := app.Start(ctx, app.Config{DataDir: dir, Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := instance.Close(); err != nil {
			t.Error(err)
		}
	})
	srv := httptest.NewServer(instance.Handler())
	t.Cleanup(srv.Close)

	request := func(token, method, path string, input any, want int, output any) {
		t.Helper()
		var encoded []byte
		if input != nil {
			var err error
			encoded, err = json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
		}
		r, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(encoded))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.StatusCode, want, body)
		}
		if output != nil {
			if err := json.Unmarshal(body, output); err != nil {
				t.Fatal(err)
			}
		}
	}

	// While still an admin: owner sees normal-box and docker-host-a in /api/settings/runners,
	// never the managed child; Bot runner choices exclude both host and managed child;
	// owner can still pair/revoke their own Docker Host, but cannot pair/edit/delete the managed child.
	var list api.RunnerList
	request(ownerToken, http.MethodGet, "/api/settings/runners", nil, http.StatusOK, &list)
	var ids []string
	for _, r := range list.Runners {
		ids = append(ids, r.Id)
	}
	if !slices.Contains(ids, normalID) || !slices.Contains(ids, hostID) || slices.Contains(ids, managedID) {
		t.Fatalf("admin runner list = %v, want %q and %q without %q", ids, normalID, hostID, managedID)
	}
	var botRunners api.ListBotRunners200JSONResponse
	request(ownerToken, http.MethodGet, "/api/bots/coder/runners", nil, http.StatusOK, &botRunners)
	for _, r := range botRunners.Runners {
		if r.ID == hostID || r.ID == managedID {
			t.Fatalf("admin bot runner choices leaked managed runner %q", r.ID)
		}
	}
	request(ownerToken, http.MethodPost, "/api/settings/runners/"+hostID+"/pairing", nil, http.StatusOK, nil)
	request(ownerToken, http.MethodDelete, "/api/settings/runners/"+hostID+"/pairing", nil, http.StatusOK, nil)
	request(ownerToken, http.MethodPost, "/api/settings/runners/"+managedID+"/pairing", nil, http.StatusForbidden, nil)
	request(ownerToken, http.MethodDelete, "/api/settings/runners/"+managedID+"/pairing", nil, http.StatusForbidden, nil)
	request(ownerToken, http.MethodPut, "/api/settings/runners/"+managedID, api.RunnerInput{Name: "Renamed", Kind: api.RunnerKindRunner}, http.StatusForbidden, nil)
	request(ownerToken, http.MethodDelete, "/api/settings/runners/"+managedID, nil, http.StatusForbidden, nil)

	// Admin B demotes owner (Admin A) to member, which revokes prior admin tokens.
	// Redeem owner's recovery code to obtain a fresh member credential.
	request(admin2Token, http.MethodPatch, "/api/settings/users/owner", map[string]any{"role": "user"}, http.StatusNoContent, nil)
	demotedToken, _, err := account.Recover(ctx, conn, recoveryCode)
	if err != nil {
		t.Fatal(err)
	}

	// After demotion: owner's generic runner list and Bot runner choices exclude both
	// Docker Host and managed child, while keeping normal-box.
	list = api.RunnerList{}
	request(demotedToken, http.MethodGet, "/api/settings/runners", nil, http.StatusOK, &list)
	ids = ids[:0]
	for _, r := range list.Runners {
		ids = append(ids, r.Id)
	}
	if !slices.Equal(ids, []string{normalID}) {
		t.Fatalf("demoted runner list = %v, want [%s]", ids, normalID)
	}
	botRunners = api.ListBotRunners200JSONResponse{}
	request(demotedToken, http.MethodGet, "/api/bots/coder/runners", nil, http.StatusOK, &botRunners)
	for _, r := range botRunners.Runners {
		if r.ID == hostID || r.ID == managedID {
			t.Fatalf("demoted bot runner choices leaked managed runner %q", r.ID)
		}
	}

	// All generic write, pairing, diagnostic, and directory routes reject both Docker registrations with 403.
	for _, target := range []string{hostID, managedID} {
		request(demotedToken, http.MethodPut, "/api/settings/runners/"+target, api.RunnerInput{Name: "Hijack", Kind: api.RunnerKindRunner}, http.StatusForbidden, nil)
		request(demotedToken, http.MethodDelete, "/api/settings/runners/"+target, nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodPost, "/api/settings/runners/"+target+"/pairing", nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodDelete, "/api/settings/runners/"+target+"/pairing", nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodPost, "/api/settings/runners/"+target+"/test", nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodGet, "/api/settings/runners/"+target+"/resources", nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodGet, "/api/settings/runners/"+target+"/desktop", nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodPost, "/api/settings/runners/"+target+"/forget-host-key", nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodGet, "/api/directories?botId=coder&runnerId="+target, nil, http.StatusForbidden, nil)
		request(demotedToken, http.MethodGet, "/api/bots/coder/projects?runnerId="+target, nil, http.StatusForbidden, nil)
	}

	// Demoted user's ordinary personal runner still works normally.
	request(demotedToken, http.MethodPut, "/api/settings/runners/"+normalID, api.RunnerInput{Name: "Normal Box Updated", Kind: api.RunnerKindRunner}, http.StatusOK, nil)
	request(demotedToken, http.MethodPost, "/api/settings/runners/"+normalID+"/pairing", nil, http.StatusOK, nil)
	request(demotedToken, http.MethodDelete, "/api/settings/runners/"+normalID+"/pairing", nil, http.StatusOK, nil)

	// Admin B still cannot see Admin A's Docker Host or managed child.
	list = api.RunnerList{}
	request(admin2Token, http.MethodGet, "/api/settings/runners", nil, http.StatusOK, &list)
	for _, r := range list.Runners {
		if r.Id == hostID || r.Id == managedID || r.Id == normalID {
			t.Fatalf("second admin saw owner runner %q", r.Id)
		}
	}
}
