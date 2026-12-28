package app_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json/v2"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/dbtest"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const dockerAPI = "/api/settings/docker-runners"

func TestUserDockerRunners(t *testing.T) {
	t.Parallel()
	agent := os.Getenv("DEX_DOCKER_TEST_AGENT")
	if agent == "" {
		t.Skip("run mise run test:docker-runners")
	}
	work := t.TempDir()
	data, home := filepath.Join(work, "control"), filepath.Join(work, "home")
	gateway := os.Getenv("DEX_DOCKER_TEST_GATEWAY")
	server, cert, current := dockerTestServer(t, gateway)
	owner := rand.Text()
	var reviewClock atomic.Int64
	reviewClock.Store(time.Now().UnixMilli())
	start := func() *app.App {
		t.Helper()
		a, err := app.Start(t.Context(), app.Config{
			DataDir: data, Home: home, Token: owner, FakeModel: true,
			TaskRunnerCheck: 100 * time.Millisecond, TaskRunnerNow: func() time.Time { return time.UnixMilli(reviewClock.Load()) },
			ToolEnv: map[string]string{"HOME": home, "PATH": os.Getenv("PATH")},
		})
		if err != nil {
			t.Fatal(err)
		}
		h := a.Handler()
		current.Store(&h)
		return a
	}
	control := start()
	t.Cleanup(func() { _ = control.Close() })
	d := &dex{srv: server}
	unauthenticated := *server.Client()
	server.Client().Transport = dockerOwnerTransport{base: unauthenticated.Transport, token: owner}
	anonymous, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+dockerAPI+"/hosts", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := unauthenticated.Do(anonymous)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous Docker management: %d", res.StatusCode)
	}

	suffix := strings.ReplaceAll(uuid.NewV7().String(), "-", "")
	docker := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
		defer cancel()
		out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	// The builder, image and sentinel are unique to this test. Never prune the daemon.
	tag, builder := "dex-runner-test:"+suffix, "dex-runner-test-"+suffix
	unmanaged := "dex-unmanaged-" + suffix
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(data, "control.sqlite")+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		rows, err := conn.QueryContext(ctx, "SELECT marker FROM docker_runners")
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var marker string
				if rows.Scan(&marker) == nil {
					out, err := exec.CommandContext(ctx, "docker", "ps", "-aq", "--no-trunc", "--filter", "label=com.vaayne.dex.runner="+marker).Output()
					if err != nil {
						t.Errorf("find test Runner for cleanup: %v", err)
					}
					for id := range strings.FieldsSeq(string(out)) {
						if err := exec.CommandContext(ctx, "docker", "rm", "-fv", id).Run(); err != nil {
							t.Errorf("remove test Runner: %v", err)
						}
					}
				}
			}
			if err := rows.Err(); err != nil {
				t.Errorf("list test Runner markers: %v", err)
			}
		} else {
			t.Errorf("look up test Runner markers: %v", err)
		}
		for _, args := range [][]string{{"rm", "-fv", unmanaged}, {"image", "rm", tag}, {"buildx", "rm", builder}} {
			_ = exec.CommandContext(ctx, "docker", args...).Run()
		}
	})
	build := filepath.Join(work, "build")
	if err := os.MkdirAll(filepath.Join(build, "packaging", "docker-runner"), 0700); err != nil {
		t.Fatal(err)
	}
	root := os.Getenv("DEX_DOCKER_TEST_ROOT")
	copyDockerFixture(t, agent, filepath.Join(build, "dex-agent"))
	copyDockerFixture(t, filepath.Join(root, "packaging/docker-runner/start.sh"), filepath.Join(build, "packaging/docker-runner/start.sh"))
	base, err := os.ReadFile(filepath.Join(root, "packaging/docker-runner/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(build, "test-ca.pem"), cert, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(build, "Dockerfile"), append(base, []byte("\nCOPY --chmod=0644 test-ca.pem /tmp/test-ca.pem\nENV SSL_CERT_FILE=/tmp/test-ca.pem\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	docker("buildx", "create", "--name", builder, "--driver", "docker-container")
	docker("buildx", "build", "--builder", builder, "--load", "-t", tag, build)
	image := docker("image", "inspect", "--format", "{{.Id}}", tag)
	unmanagedID := docker("create", "--pull=never", "--name", unmanaged, image)
	t.Log("Owner authentication and non-managed sentinel ready")

	host := addMachine(t, d, "Dedicated Docker manager")
	paired := addMachine(t, d, "Previously paired Machine")
	_ = paired.issue(d)
	var tailcat api.Runner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Tailcat Machine", "kind": "runner", "config": map[string]string{"transport": "tailcat"},
	}, &tailcat, http.StatusCreated)
	var hosts api.DockerRunnerHostList
	d.must(t, http.MethodGet, dockerAPI+"/hosts", nil, &hosts)
	if len(hosts.Hosts) != 0 || len(hosts.Candidates) != 1 || hosts.Candidates[0].RunnerId != host.envID {
		t.Fatalf("Docker host candidates = %+v", hosts)
	}
	hostOrigin := "https://" + net.JoinHostPort(gateway, fmt.Sprint(server.Listener.Addr().(*net.TCPAddr).Port))
	d.must(t, http.MethodPut, dockerAPI+"/hosts/"+host.envID, map[string]string{"imageId": image, "origin": hostOrigin}, nil)
	certPath := filepath.Join(work, "agent-ca.pem")
	if err := os.WriteFile(certPath, cert, 0600); err != nil {
		t.Fatal(err)
	}
	agentEnv := []string{"HOME=" + work, "PATH=" + os.Getenv("PATH"), "SSL_CERT_FILE=" + certPath,
		"DOCKER_HOST=" + os.Getenv("DOCKER_HOST"), "DOCKER_CONFIG=" + os.Getenv("DOCKER_CONFIG")}
	enroll := exec.CommandContext(t.Context(), agent, "enroll", "-state", host.state, "-id", host.envID, "-url", server.URL)
	enroll.Env, enroll.Stdin = agentEnv, strings.NewReader(host.issue(d)+"\n")
	if out, err := enroll.CombinedOutput(); err != nil {
		t.Fatalf("management agent enrollment failed: %v\n%s", err, out)
	}
	// Run the same outbound worker as dex-agent. The fixture shares the Docker UID
	// namespace so it can bind the bridge-only TLS listener, where its UID maps to 0.
	device, err := os.ReadFile(filepath.Join(host.state, "device.json"))
	if err != nil {
		t.Fatal(err)
	}
	var managerIdentity struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(device, &managerIdentity); err != nil || managerIdentity.Token == "" {
		t.Fatal("management agent identity missing")
	}
	connectHost := func() {
		t.Helper()
		address := "wss" + strings.TrimPrefix(server.URL, "https") + "/machine/" + host.envID + "/connect"
		socket, res, err := websocket.Dial(t.Context(), address, &websocket.DialOptions{
			HTTPClient: &unauthenticated, Subprotocols: []string{outbound.Version},
			HTTPHeader: http.Header{"Authorization": {"Bearer " + managerIdentity.Token}},
		})
		if res != nil && res.Body != nil {
			_ = res.Body.Close()
		}
		if err != nil {
			t.Fatalf("connect management Runner: %v", err)
		}
		host.ws, host.done = socket, make(chan struct{})
		go func(done chan struct{}) {
			defer close(done)
			local := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: host.state})
			_ = outbound.Serve(t.Context(), socket, local)
		}(host.done)
		host.waitOnline(d, true)
	}
	connectHost()

	create := func() api.DockerRunnerInstance {
		t.Helper()
		var result api.DockerRunnerInstance
		d.must(t, http.MethodPost, dockerAPI, map[string]string{"hostId": host.envID}, &result, http.StatusCreated)
		awaitDockerCondition(t, "development Runner online", func() bool {
			d.must(t, http.MethodGet, dockerAPI+"/"+result.RunnerId, nil, &result)
			return result.Online && result.State == "running"
		})
		return result
	}
	a, c := create(), create()
	d.must(t, http.MethodGet, dockerAPI+"/hosts", nil, &hosts)
	if len(hosts.Candidates) != 0 || len(hosts.Hosts) != 1 || hosts.Hosts[0] != (api.DockerRunnerHost{
		RunnerId: host.envID, Name: "Dedicated Docker manager", Online: true,
		ImageId: image, Origin: hostOrigin, InstanceCount: 2,
	}) {
		t.Fatalf("configured Docker hosts = %+v", hosts)
	}
	var instances api.DockerRunnerList
	d.must(t, http.MethodGet, dockerAPI, nil, &instances)
	if len(instances.Runners) != 2 || a.ContainerId == c.ContainerId || len(a.ContainerId) != 64 || len(c.ContainerId) != 64 {
		t.Fatal("management API did not list two distinct full IDs")
	}
	d.must(t, http.MethodDelete, dockerAPI+"/"+unmanagedID, nil, nil, http.StatusNotFound)
	if _, err := conn.ExecContext(t.Context(), "UPDATE docker_runners SET container_id = ? WHERE runner_id = ?", unmanagedID, a.RunnerId); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPost, dockerAPI+"/"+a.RunnerId+"/stop", nil, nil, http.StatusConflict)
	if _, err := conn.ExecContext(t.Context(), "UPDATE docker_runners SET container_id = ? WHERE runner_id = ?", a.ContainerId, a.RunnerId); err != nil {
		t.Fatal(err)
	}

	for _, item := range []api.DockerRunnerInstance{a, c} {
		hardened := docker("inspect", "--format", "{{.Config.User}} {{.HostConfig.Privileged}} {{json .HostConfig.Binds}} {{json .Mounts}} {{json .HostConfig.CapDrop}} {{json .HostConfig.SecurityOpt}}", item.ContainerId)
		if hardened != `10001:10001 false null [] ["ALL"] ["no-new-privileges"]` {
			t.Fatalf("container restrictions: %s", hardened)
		}
	}
	const project = "/home/dex/project"
	docker("exec", a.ContainerId, "mkdir", project)
	docker("exec", c.ContainerId, "mkdir", project)
	newBot := func(name string) string {
		t.Helper()
		var b apiBot
		d.must(t, http.MethodPost, "/api/bots", map[string]string{"name": name, "provider": "faux", "modelId": "tool"}, &b, http.StatusCreated)
		return b.ID
	}
	botB, botC := newBot("B"), newBot("C")
	bind := func(bot, id, path string, status int) {
		t.Helper()
		var b apiBot
		d.must(t, http.MethodGet, "/api/bots/"+bot, nil, &b)
		b.Provider, b.ModelID = "faux", "tool"
		b.Workdir = botWorkdir{RunnerID: id, Path: path}
		d.must(t, http.MethodPut, "/api/bots/"+bot, b, nil, status)
	}
	bind("default", host.envID, "", http.StatusForbidden)
	bind("default", a.RunnerId, project, http.StatusOK)
	bind(botB, a.RunnerId, project, http.StatusOK)
	bind(botC, c.RunnerId, project, http.StatusOK)

	session := func(bot string) string {
		t.Helper()
		base := "/api/bots/" + bot + "/sessions"
		var s sessionInfo
		d.must(t, http.MethodPost, base, nil, &s, http.StatusCreated)
		return fmt.Sprintf("%s/%d", base, s.ID)
	}
	send := func(path, tool string, args map[string]any) string {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		id := uuid.NewV7().String()
		d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": id, "text": tool + " " + string(raw)}, nil, http.StatusAccepted)
		return id
	}
	callResult := func(path, tool string, args map[string]any) string {
		t.Helper()
		w := d.watchPath(t, path+"/events")
		defer w.cancel()
		id := send(path, tool, args)
		var result string
		w.until(t, tool+" result", func(tr *transcript) bool {
			found := false
			for _, entry := range tr.items {
				if entry.ID == id {
					found = true
				}
				if found && !tr.running && entry.Kind == "assistant" {
					result = entry.Text
					return true
				}
			}
			return false
		})
		return result
	}
	call := func(path, tool string, args map[string]any, want string) {
		t.Helper()
		if got := callResult(path, tool, args); !strings.Contains(got, want) {
			t.Fatalf("%s result = %q, want %q", tool, got, want)
		}
	}
	if !t.Run("Task leases share only authorized Sessions and reap on review or deletion", func(t *testing.T) {
		coder, reviewer := newBot("Task Coder"), newBot("Task Reviewer")
		const workspace = "/home/dex/task-space"
		createTask := func(title, status string) api.TaskSummary {
			t.Helper()
			var task api.TaskSummary
			d.must(t, http.MethodPost, "/api/tasks", map[string]any{
				"title": title, "status": status, "assigneeBotId": coder,
				"ephemeralRunner": map[string]any{"enabled": true, "workdir": workspace, "collaboratorBotIds": []string{reviewer}},
			}, &task, http.StatusCreated)
			return task
		}
		task := createTask("Shared Task", "ready")
		path := "/api/tasks/" + task.Key
		var wg sync.WaitGroup
		for range 2 {
			wg.Go(func() {
				status, body := d.call(t, http.MethodPatch, path, map[string]any{"status": "in_progress"})
				if status != http.StatusOK {
					t.Errorf("concurrent Task start: %d %s", status, body)
				}
			})
		}
		wg.Wait()
		if t.Failed() {
			t.FailNow()
		}
		var detail api.TaskDetail
		d.must(t, http.MethodGet, path, nil, &detail)
		if detail.Task.ResponsibleSessionId == nil {
			t.Fatal("Task has no delivery Session after concurrent start")
		}
		delivery := fmt.Sprintf("/api/bots/%s/sessions/%d", coder, *detail.Task.ResponsibleSessionId)
		getLease := func() *api.TaskRunnerLease {
			t.Helper()
			var config api.TaskEphemeralRunner
			d.must(t, http.MethodGet, path+"/ephemeral-runner", nil, &config)
			return config.Lease
		}
		lease := getLease()
		if lease == nil || !lease.Online || lease.Phase != "ready" || lease.State != "running" {
			t.Fatalf("Task Runner not ready and online: %+v", lease)
		}
		var count int
		if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM docker_runners").Scan(&count); err != nil || count != 3 {
			t.Fatalf("concurrent starts left %d Docker Runners (want two existing and one Task Runner): %v", count, err)
		}
		var instance api.DockerRunnerInstance
		d.must(t, http.MethodGet, dockerAPI+"/"+lease.RunnerId, nil, &instance)
		for _, action := range []string{"start", "stop"} {
			d.must(t, http.MethodPost, dockerAPI+"/"+lease.RunnerId+"/"+action, nil, nil, http.StatusConflict)
		}
		bind(coder, lease.RunnerId, workspace, http.StatusForbidden)
		d.must(t, http.MethodPut, "/api/settings/providers/no-task-host", map[string]string{
			"api": "oar", "args": "demo", "runnerId": lease.RunnerId,
		}, nil, http.StatusForbidden)
		call(delivery, "bash", map[string]any{"command": `set -eu
git init -q
printf base > tracked
git add tracked
git -c user.email=synthetic@example.invalid -c user.name=Fixture commit -qm base
printf change >> tracked
printf untracked > scratch
printf coder-ready`}, "coder-ready")
		standalone := session(coder)
		call(standalone, "runner_read", map[string]any{"runnerId": lease.RunnerId, "path": workspace + "/scratch"}, "runner access denied")
		d.must(t, http.MethodPut, standalone+"/runner", map[string]string{"runnerId": lease.RunnerId}, nil, http.StatusForbidden)
		other := createTask("Independent Task", "in_progress")
		if other.ResponsibleSessionId == nil {
			t.Fatal("independent Task has no delivery Session")
		}
		otherSession := fmt.Sprintf("/api/bots/%s/sessions/%d", coder, *other.ResponsibleSessionId)
		call(otherSession, "runner_read", map[string]any{"runnerId": lease.RunnerId, "path": workspace + "/scratch"}, "runner access denied")

		send(delivery, "session_new", map[string]any{"bot": reviewer, "title": "Shared Reviewer",
			"provider": "faux", "modelId": "bash", "message": `set -eu
test "$(id -u)" = 10001
test "$(cat scratch)" = untracked
test "$(git diff --name-only)" = tracked
printf reviewer > review
touch review-started
while [ ! -e release-review ]; do sleep 0.1; done
touch review-finished`})
		awaitDockerCondition(t, "Reviewer reads and writes Coder files", func() bool {
			return docker("exec", instance.ContainerId, "sh", "-c", "if test -f "+workspace+"/review-started; then echo ready; fi") == "ready"
		})
		var reviewerID int64
		if err := conn.QueryRowContext(t.Context(), "SELECT id FROM sessions WHERE title = 'Shared Reviewer'").Scan(&reviewerID); err != nil {
			t.Fatal(err)
		}
		reviewerSession := fmt.Sprintf("/api/bots/%s/sessions/%d", reviewer, reviewerID)
		call(delivery, "session_fork", map[string]any{"id": fmt.Sprint(reviewerID), "message": "read shared files"}, "runner access denied")
		d.must(t, http.MethodDelete, path+"/ephemeral-runner/collaborators/"+reviewer, nil, nil, http.StatusNoContent)
		awaitDockerCondition(t, "Reviewer stopped", func() bool {
			var pending int
			err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE session_id = ? AND status = 'pending'", reviewerID).Scan(&pending)
			return err == nil && pending == 0
		})
		docker("exec", instance.ContainerId, "touch", workspace+"/release-review")
		if docker("exec", instance.ContainerId, "sh", "-c", "test ! -f "+workspace+"/review-finished && cat "+workspace+"/review") != "reviewer" {
			t.Fatal("Reviewer did not stop after revocation")
		}
		d.must(t, http.MethodPost, reviewerSession+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "read scratch"}, nil, http.StatusForbidden)

		updateStatus := func(status string) {
			t.Helper()
			if _, err := conn.ExecContext(t.Context(), "UPDATE tasks SET status = ? WHERE id = ?", status, task.Id); err != nil {
				t.Fatal(err)
			}
		}
		send(delivery, "bash", map[string]any{"command": "touch busy; while [ ! -e release ]; do sleep 0.1; done"})
		awaitDockerCondition(t, "Task work running", func() bool {
			return docker("exec", instance.ContainerId, "sh", "-c", "if test -f "+workspace+"/busy; then echo ready; fi") == "ready"
		})
		reviewClock.Store(time.Now().UnixMilli())
		updateStatus("in_review")
		awaitDockerCondition(t, "review grace armed", func() bool { return getLease().ReviewDeadline != nil })
		deadline := *getLease().ReviewDeadline
		if deadline-reviewClock.Load() != (10 * time.Minute).Milliseconds() {
			t.Fatalf("review deadline %d, start %d", deadline, reviewClock.Load())
		}
		reviewClock.Store(deadline)
		if _, err := conn.ExecContext(t.Context(), "UPDATE tasks SET status = 'in_review' WHERE id = ?", other.Id); err != nil {
			t.Fatal(err)
		}
		awaitDockerCondition(t, "reaper reaches the second Task and skips the busy first Task", func() bool {
			var config api.TaskEphemeralRunner
			d.must(t, http.MethodGet, "/api/tasks/"+other.Key+"/ephemeral-runner", nil, &config)
			return config.Lease != nil && config.Lease.ReviewDeadline != nil
		})
		if current := getLease(); current == nil || current.RunnerId != lease.RunnerId || current.Phase != "ready" {
			t.Fatalf("reaper did not skip the busy Task: %+v", current)
		}
		if _, err := conn.ExecContext(t.Context(), "UPDATE tasks SET status = 'in_progress' WHERE id = ?", other.Id); err != nil {
			t.Fatal(err)
		}
		updateStatus("in_progress")
		docker("exec", instance.ContainerId, "touch", workspace+"/release")
		awaitDockerCondition(t, "rework clears deadline without removing container", func() bool {
			current := getLease()
			return current != nil && current.ReviewDeadline == nil && current.RunnerId == lease.RunnerId
		})
		updateStatus("in_review")
		awaitDockerCondition(t, "re-entered review starts another grace", func() bool { return getLease().ReviewDeadline != nil })
		reviewClock.Store(*getLease().ReviewDeadline)
		awaitDockerCondition(t, "idle Task container destroyed", func() bool {
			return docker("ps", "-aq", "--filter", "id="+instance.ContainerId) == ""
		})
		d.must(t, http.MethodPost, delivery+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "read scratch"}, nil, http.StatusForbidden)
		d.must(t, http.MethodPost, path+"/entries", map[string]string{"content": "Rework from the timeline"}, nil, http.StatusCreated)
		d.must(t, http.MethodGet, path, nil, &detail)
		if detail.Task.ResponsibleSessionId == nil || *detail.Task.ResponsibleSessionId == 0 || getLease() == nil || getLease().RunnerId == lease.RunnerId {
			t.Fatalf("rework did not provision a replacement: %+v", detail.Task)
		}
		replacement := fmt.Sprintf("/api/bots/%s/sessions/%d", coder, *detail.Task.ResponsibleSessionId)
		if replacement == delivery {
			t.Fatal("rework reused the expired delivery Session")
		}
		call(replacement, "bash", map[string]any{"command": "test ! -e scratch && printf clean-workspace"}, "clean-workspace")
		d.must(t, http.MethodDelete, path+"/ephemeral-runner", nil, nil, http.StatusNoContent)
		if getLease() != nil {
			t.Fatal("Owner destroy left an active lease")
		}

		var otherLease api.TaskEphemeralRunner
		d.must(t, http.MethodGet, "/api/tasks/"+other.Key+"/ephemeral-runner", nil, &otherLease)
		d.must(t, http.MethodGet, dockerAPI+"/"+otherLease.Lease.RunnerId, nil, &instance)
		if err := dbtest.DeleteBot(t.Context(), conn, coder); err != nil {
			t.Fatal(err)
		}
		d.must(t, http.MethodGet, "/api/tasks/"+other.Key, nil, nil, http.StatusNotFound)
		awaitDockerCondition(t, "deleting Task also destroys its container and registration", func() bool {
			status, _ := d.call(t, http.MethodGet, dockerAPI+"/"+otherLease.Lease.RunnerId, nil)
			return status == http.StatusNotFound && docker("ps", "-aq", "--filter", "id="+instance.ContainerId) == ""
		})
	}) {
		t.FailNow()
	}

	as, bs, cs := session("default"), session(botB), session(botC)
	call(as, "bash", map[string]any{"command": `set -eu
git init -q
printf 'int main(void) { return 0; }\n' > main.c
git add main.c
git -c user.email=synthetic@example.invalid -c user.name=Fixture commit -qm base
printf '\n/* uncommitted */\n' >> main.c
printf 'A-untracked' > marker.txt
printf 'synthetic-A-only' > /home/dex/git-credential-fixture
chmod 600 /home/dex/git-credential-fixture
cc main.c -o demo
./demo
test "$(id -u)" = 10001
test ! -S /var/run/docker.sock
printf build-ok`}, "build-ok")
	call(bs, "read", map[string]any{"path": "marker.txt"}, "A-untracked")
	call(bs, "bash", map[string]any{"command": "git diff -- main.c; git ls-files --others --exclude-standard"}, "uncommitted")
	call(cs, "bash", map[string]any{"command": "test ! -e marker.txt && test ! -e main.c && test ! -e /home/dex/git-credential-fixture && printf C-empty"}, "C-empty")

	// Reject both canonical IDs and names at admission and in ordinary file tools.
	d.must(t, http.MethodPut, "/api/settings/runners/"+a.RunnerId, map[string]any{"name": "Shared Docker workspace", "kind": "runner"}, nil)
	for _, ref := range []string{a.RunnerId, "Shared Docker workspace", host.envID, "Dedicated Docker manager", "local"} {
		call(cs, "runner_read", map[string]any{"runnerId": ref, "path": project + "/marker.txt"}, "runner access denied")
		d.must(t, http.MethodPut, session(botC)+"/runner", map[string]string{"runnerId": ref}, nil, http.StatusForbidden)
	}
	call(cs, "bot_update", map[string]any{"bot": botC, "workdir": map[string]string{"runnerId": a.RunnerId, "path": ""}}, "runner access denied")
	call(cs, "session_new", map[string]any{"bot": botB, "title": "Denied", "message": "read the marker"}, "runner access denied")
	send(session("default"), "session_new", map[string]any{"bot": botB, "title": "Child", "provider": "faux", "modelId": "bash", "message": "cat marker.txt"})
	var childID int64
	awaitDockerCondition(t, "cross-Bot child created", func() bool {
		err := conn.QueryRowContext(t.Context(), "SELECT id FROM sessions WHERE title = 'Child'").Scan(&childID)
		if err != nil && err != sql.ErrNoRows {
			t.Fatal(err)
		}
		return childID != 0
	})
	child := d.watchPath(t, fmt.Sprintf("/api/bots/%s/sessions/%d/events", botB, childID))
	child.until(t, "child reads the shared workdir", answered("bash: A-untracked"))
	child.cancel()
	call(bs, "runner_read", map[string]any{"runnerId": "Shared Docker workspace", "path": project + "/marker.txt"}, "A-untracked")

	// Both Sessions run at the same time. Stop only A, then release B.
	cancelA, cancelB := session("default"), session(botB)
	aw, bw := d.watchPath(t, cancelA+"/events"), d.watchPath(t, cancelB+"/events")
	send(cancelA, "bash", map[string]any{"command": "touch a-started; while [ ! -f release ]; do sleep 0.1; done; touch a-finished"})
	send(cancelB, "bash", map[string]any{"command": "touch b-started; while [ ! -f release ]; do sleep 0.1; done; printf B-finished"})
	awaitDockerCondition(t, "both shell calls started", func() bool {
		return docker("exec", a.ContainerId, "sh", "-c", "if test -f "+project+"/a-started && test -f "+project+"/b-started; then echo ready; fi") == "ready"
	})
	_ = aw.activeRunTarget(t)
	d.must(t, http.MethodPost, cancelA+"/abort", nil, nil)
	aw.until(t, "A stopped", func(tr *transcript) bool { return !tr.running })
	docker("exec", a.ContainerId, "touch", project+"/release")
	bw.until(t, "B finished", answeredWith("tool: B-finished"))
	if docker("exec", a.ContainerId, "sh", "-c", "test ! -f "+project+"/a-finished && echo stopped") != "stopped" {
		t.Fatal("A kept running after cancellation")
	}
	aw.cancel()
	bw.cancel()
	t.Log("A/B shared working tree and build, independent cancel, C denied by ID/name and isolated")

	// A Docker Bot can read declarations, but only Owner settings can change them.
	for _, scope := range []struct{ level, base string }{
		{"agent", "/api/bots/" + botC + "/integrations/mcp"},
		{"dex", "/api/integrations/mcp"},
	} {
		cfg := map[string]string{"name": "fixture", "url": "http://127.0.0.1:1/mcp"}
		d.must(t, http.MethodPost, scope.base, cfg, nil, http.StatusCreated)
		args := map[string]any{"name": "fixture", "level": scope.level}
		call(cs, "mcp_server_get", args, cfg["url"])
		if got := callResult(cs, "mcp_server_remove", args); !strings.Contains(got, "runner access denied") {
			t.Errorf("managed mcp_server_remove %s = %q, want runner access denied", scope.level, got)
		}
		args["config"] = map[string]any{"disabled": true}
		if got := callResult(cs, "mcp_server_set", args); !strings.Contains(got, "runner access denied") {
			t.Errorf("managed mcp_server_set %s = %q, want runner access denied", scope.level, got)
		}
		d.must(t, http.MethodDelete, scope.base+"/fixture", nil, nil)
	}
	legacy := newBot("Legacy")
	bind(legacy, "", "", http.StatusOK)
	for _, attempt := range []struct{ source, target string }{
		{cs, botB}, {cs, legacy}, {session(legacy), botB},
	} {
		if got := callResult(attempt.source, "bot_update", map[string]any{"bot": attempt.target, "instructions": "synthetic cross-boundary edit"}); !strings.Contains(got, "runner access denied") {
			t.Errorf("cross-boundary bot_update = %q, want runner access denied", got)
		}
	}
	call(as, "bot_update", map[string]any{"bot": botB, "instructions": "shared Runner edit"}, "shared Runner edit")
	var edited apiBot
	d.must(t, http.MethodGet, "/api/bots/"+botB, nil, &edited)
	edited.Instructions = "Owner edit"
	d.must(t, http.MethodPut, "/api/bots/"+botB, edited, nil)
	d.must(t, http.MethodGet, "/api/bots/"+botB, nil, &edited)
	if edited.Instructions != "Owner edit" {
		t.Fatal("Owner Bot settings did not save the instructions")
	}
	if status, _ := d.call(t, http.MethodPut, "/api/settings/providers/docker-host-cli",
		map[string]string{"api": "oar", "args": "demo", "runnerId": "Dedicated Docker manager"}); status != http.StatusForbidden {
		t.Errorf("management host CLI settings status = %d, want 403", status)
	}
	promptLog := filepath.Join(work, "local-cli")
	control.SetDexOARScript(writeTestDexOAR(t, groupOARFixture(t, "null", promptLog)))
	localCLI := map[string]string{"api": "oar", "args": "demo"}
	d.must(t, http.MethodPut, "/api/settings/providers/docker-cli-a", localCLI, nil)

	// Denying a single Local CLI provider must release the Session queue.
	single := session(botC)
	d.must(t, http.MethodPut, single+"/settings", map[string]string{"provider": "docker-cli-a", "modelId": "default"}, nil)
	denied := uuid.NewV7().String()
	deniedStatus, deniedBody := d.call(t, http.MethodPost, single+"/messages", map[string]string{"id": denied, "text": "synthetic denied CLI turn"})
	if row := waitResultSubmission(t, conn, denied, "unanswered"); !strings.Contains(row.reason, "runner access denied") {
		t.Fatalf("single CLI denial reason = %q", row.reason)
	}
	if deniedStatus != http.StatusBadRequest || !strings.Contains(deniedBody, "runner access denied") {
		t.Fatalf("single CLI denial response = %d %s", deniedStatus, deniedBody)
	}
	d.must(t, http.MethodPut, single+"/settings", map[string]string{"provider": "faux", "modelId": "echo"}, nil)
	next := uuid.NewV7().String()
	d.must(t, http.MethodPost, single+"/messages", map[string]string{"id": next, "text": "next legal turn"}, nil, http.StatusAccepted)
	if row := waitResultSubmission(t, conn, next, "done"); row.answer != "echo: next legal turn" {
		t.Fatalf("answer after single CLI denial = %q", row.answer)
	}
	t.Log("Single Local CLI denial settled as unanswered; the same Session completed its next legal input")

	// A group may choose a different execution provider, but cannot move a
	// Docker Bot's CLI to the control host.
	d.must(t, http.MethodPut, "/api/settings/providers/docker-cli-b", localCLI, nil)
	setTestGroup(t, d, 95, "docker-cli-a", "docker-cli-b")
	cli := session(botC)
	d.must(t, http.MethodPut, cli+"/settings", map[string]string{"provider": "docker-cli-a", "modelId": "default"}, nil)
	input := uuid.NewV7().String()
	d.must(t, http.MethodPost, cli+"/messages", map[string]string{"id": input, "text": "synthetic CLI turn"}, nil, http.StatusAccepted)
	eventually(t, "Docker CLI group denied", func() (bool, any) {
		receipt, err := sqlc.New(conn).GetCliAttempt(t.Context(), input)
		return err == nil && strings.Contains(receipt.Failure.String, "docker-cli-a: execution environment is unavailable: runner access denied") &&
			strings.Contains(receipt.Failure.String, "docker-cli-b: execution environment is unavailable: runner access denied"), receipt
	})
	if _, err := os.Stat(promptLog); !os.IsNotExist(err) {
		t.Fatalf("restricted CLI received a prompt: %v", err)
	}
	t.Log("Owner settings retained; Docker MCP writes, cross-boundary Bot edits, and restricted CLI group members denied")

	// Agent identity is private per container; restart keeps it and the same working tree.
	stateFile := "/home/dex/.local/state/dex-agent/device.json"
	readToken := func(id string) string {
		t.Helper()
		var state struct {
			Token string `json:"token"`
		}
		if err := json.Unmarshal([]byte(docker("exec", id, "cat", stateFile)), &state); err != nil || state.Token == "" {
			t.Fatal("read synthetic device identity")
		}
		return state.Token
	}
	tokenA, tokenC := readToken(a.ContainerId), readToken(c.ContainerId)
	if tokenA == tokenC {
		t.Fatal("containers share an identity")
	}
	for _, item := range []api.DockerRunnerInstance{a, c} {
		for _, args := range [][]string{{"inspect", item.ContainerId}, {"logs", item.ContainerId}} {
			out := docker(args...)
			if strings.Contains(out, tokenA) || strings.Contains(out, tokenC) {
				t.Fatal("synthetic credential exposed")
			}
		}
	}
	originalA := a.ContainerId
	d.must(t, http.MethodPost, dockerAPI+"/"+a.RunnerId+"/stop", nil, &a)
	if a.State != "exited" {
		t.Fatalf("stop state = %s", a.State)
	}
	d.must(t, http.MethodPost, dockerAPI+"/"+a.RunnerId+"/start", nil, &a)
	awaitDockerCondition(t, "Runner reconnected", func() bool {
		d.must(t, http.MethodGet, dockerAPI+"/"+a.RunnerId, nil, &a)
		return a.Online && a.State == "running"
	})
	if a.ContainerId != originalA || readToken(a.ContainerId) != tokenA || docker("exec", a.ContainerId, "cat", project+"/marker.txt") != "A-untracked" {
		t.Fatal("stop/start lost identity or files")
	}

	// Fail the durable container-ID write after Docker create. The same fault also interrupts
	// immediate cleanup when it tries to record the recovered ID, leaving the full recovery case.
	if _, err := conn.ExecContext(t.Context(), `CREATE TRIGGER test_interrupt_docker_id
		BEFORE UPDATE OF container_id ON docker_runners
		BEGIN SELECT RAISE(ABORT, 'synthetic interruption'); END`); err != nil {
		t.Fatal(err)
	}
	status, _ := d.call(t, http.MethodPost, dockerAPI, map[string]string{"hostId": host.envID})
	if status != http.StatusInternalServerError {
		t.Fatalf("interrupted create: %d", status)
	}
	var pending, marker string
	if err := conn.QueryRowContext(t.Context(), "SELECT runner_id, marker FROM docker_runners WHERE container_id = '' AND phase = 'deleting'").Scan(&pending, &marker); err != nil {
		t.Fatal(err)
	}
	stranded := docker("ps", "-aq", "--no-trunc", "--filter", "label=com.vaayne.dex.runner="+marker)
	if len(stranded) != 64 || stranded == unmanagedID {
		t.Fatal("expected an unsaved full container ID")
	}
	if _, err := conn.ExecContext(t.Context(), "DROP TRIGGER test_interrupt_docker_id"); err != nil {
		t.Fatal(err)
	}
	if err := control.Close(); err != nil {
		t.Fatal(err)
	}
	host.disconnect()
	control = start()
	connectHost()
	awaitDockerCondition(t, "recovery removes pending registration", func() bool {
		status, _ := d.call(t, http.MethodGet, dockerAPI+"/"+pending, nil)
		return status == http.StatusNotFound
	})
	if got := docker("ps", "-aq", "--no-trunc", "--filter", "id="+stranded); got != "" {
		t.Fatal("stranded container still exists")
	}
	if got := docker("ps", "-aq", "--no-trunc", "--filter", "id="+unmanagedID); got != unmanagedID {
		t.Fatal("unmanaged container changed")
	}
	awaitDockerCondition(t, "ready Runner reconnects after restart", func() bool {
		d.must(t, http.MethodGet, dockerAPI+"/"+a.RunnerId, nil, &a)
		return a.Online && a.ContainerId == originalA
	})
	call(bs, "read", map[string]any{"path": "marker.txt"}, "A-untracked")
	for _, item := range []api.DockerRunnerInstance{a, c} {
		id := item.ContainerId
		d.must(t, http.MethodDelete, dockerAPI+"/"+item.RunnerId, nil, nil, http.StatusNoContent)
		d.must(t, http.MethodGet, dockerAPI+"/"+item.RunnerId, nil, nil, http.StatusNotFound)
		if docker("ps", "-aq", "--no-trunc", "--filter", "id="+id) != "" {
			t.Fatal("destroy left container data")
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/machine/"+a.RunnerId+"/connect", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tokenA)
	res, err = unauthenticated.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("destroyed identity status = %d", res.StatusCode)
	}
	missingImage := "sha256:" + strings.Repeat("0", 64)
	d.must(t, http.MethodPut, dockerAPI+"/hosts/"+host.envID, map[string]string{"imageId": missingImage, "origin": hostOrigin}, nil)
	status, _ = d.call(t, http.MethodPost, dockerAPI, map[string]string{"hostId": host.envID})
	if status != http.StatusServiceUnavailable {
		t.Errorf("missing image create status = %d, want 503", status)
	}
	d.must(t, http.MethodGet, dockerAPI, nil, &instances)
	if len(instances.Runners) != 0 {
		t.Errorf("missing image create left %d Runner records", len(instances.Runners))
	}
	t.Log("Missing local image rejected before reserving a Runner")
	docker("rm", unmanagedID)
	docker("image", "rm", tag)
	docker("buildx", "rm", builder)
	if docker("ps", "-aq", "--filter", "name=buildx_buildkit_"+builder) != "" ||
		docker("volume", "ls", "-q", "--filter", "name=buildx_buildkit_"+builder) != "" ||
		docker("image", "ls", "-q", tag) != "" {
		t.Fatal("test build resources remain")
	}
	t.Log("Stop/start preserved files and identity. Restart cleared the exact interrupted container. Destroy removed both containers and revoked the old token. Sentinel, test image tag and builder removed.")
}

type dockerOwnerTransport struct {
	base  http.RoundTripper
	token string
}

func (tr dockerOwnerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.Header.Set("Authorization", "Bearer "+tr.token)
	return tr.base.RoundTrip(out)
}

func dockerTestServer(t *testing.T, gateway string) (*httptest.Server, []byte, *atomic.Pointer[http.Handler]) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign, IsCA: true, BasicConstraintsValid: true,
		IPAddresses: []net.IP{net.ParseIP(gateway), net.IPv4(127, 0, 0, 1)},
	}
	raw, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	current := new(atomic.Pointer[http.Handler])
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := current.Load(); h != nil {
			(*h).ServeHTTP(w, r)
		} else {
			http.Error(w, "starting", http.StatusServiceUnavailable)
		}
	}))
	_ = server.Listener.Close()
	var listen net.ListenConfig
	server.Listener, err = listen.Listen(t.Context(), "tcp4", net.JoinHostPort(gateway, "0"))
	if err != nil {
		t.Fatal(err)
	}
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{raw}, PrivateKey: key}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), current
}

func copyDockerFixture(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func awaitDockerCondition(t *testing.T, label string, ready func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out: %s", label)
		case <-tick.C:
		}
	}
}
