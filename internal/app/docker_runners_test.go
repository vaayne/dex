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
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/coder/websocket"
	"github.com/vaayne/dex/harness/env/node"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/db/sqlc"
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
	repository := filepath.Join(work, "git")
	osGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture git %s: %v: %s", args[0], err, out)
		}
	}
	src := filepath.Join(work, "src")
	if err := os.MkdirAll(src, 0700); err != nil {
		t.Fatal(err)
	}
	osGit(src, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(src, "marker.txt"), []byte("base-marker\n"), 0600); err != nil {
		t.Fatal(err)
	}
	osGit(src, "add", "marker.txt")
	osGit(src, "-c", "user.email=synthetic@example.invalid", "-c", "user.name=Fixture", "commit", "-m", "base")
	osGit(work, "clone", "--bare", src, filepath.Join(repository, "fixture.git"))
	osGit(filepath.Join(repository, "fixture.git"), "update-server-info")
	var clones atomic.Int64
	gitFiles := http.FileServer(http.Dir(repository))
	server, cert, current := dockerTestServer(t, gateway, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fixture.git/info/refs" {
			clones.Add(1)
		}
		gitFiles.ServeHTTP(w, r)
	}))
	owner := rand.Text()
	promptLog := filepath.Join(work, "local-cli")
	cliScript := writeTestDexOAR(t, groupOARFixture(t, "null", promptLog))
	start := func() *app.App {
		t.Helper()
		a, err := app.Start(t.Context(), app.Config{
			DataDir: data, Home: home, Token: owner, FakeModel: true, DexOARScript: cliScript, DockerIdleCheckInterval: time.Second,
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
	for _, path := range []string{dockerAPI, dockerAPI + "/hosts"} {
		anonymous, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := unauthenticated.Do(anonymous)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anonymous Docker management at %s: %d", path, res.StatusCode)
		}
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
	customTag := tag + "-custom"
	unmanaged := "dex-unmanaged-" + suffix
	conn, err := sql.Open("sqlite", "file:"+filepath.Join(data, "control.sqlite")+"?_pragma=busy_timeout(5000)")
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
		for _, args := range [][]string{{"rm", "-fv", unmanaged}, {"image", "rm", tag, customTag}, {"buildx", "rm", builder}} {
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
	if err := os.WriteFile(filepath.Join(build, "Dockerfile"), append(base, []byte("\nCOPY --chmod=0644 test-ca.pem /tmp/test-ca.pem\nENV SSL_CERT_FILE=/tmp/test-ca.pem GIT_SSL_CAINFO=/tmp/test-ca.pem\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	docker("buildx", "create", "--name", builder, "--driver", "docker-container")
	docker("buildx", "build", "--builder", builder, "--load", "-t", tag, build)
	image := docker("image", "inspect", "--format", "{{.Id}}", tag)
	docker("buildx", "build", "--builder", builder, "--load", "--label", "com.vaayne.dex.test=custom", "-t", customTag, build)
	customImage := docker("image", "inspect", "--format", "{{.Id}}", customTag)
	if customImage == image {
		t.Fatal("custom image fixture must differ from the host default")
	}
	unmanagedID := docker("create", "--pull=never", "--name", unmanaged, image)
	t.Log("Owner authentication and non-managed sentinel ready")

	host := addMachine(t, d, "Dedicated Docker manager")
	issued := addMachine(t, d, "Unused enrollment")
	issued.issue(d)
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "Tailcat only", "kind": "runner", "config": map[string]string{"transport": "tailcat"},
	}, nil, http.StatusCreated)
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "SSH only", "kind": "ssh", "config": map[string]string{"host": "build.example.invalid"},
	}, nil, http.StatusCreated)
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO runners (id, name, kind, config, created_at, updated_at) VALUES (?, ?, 'runner', '{}', 0, 0)", "docker-"+suffix, "Reserved ID"); err != nil {
		t.Fatal(err)
	}
	var hosts api.DockerRunnerHostList
	d.must(t, http.MethodGet, dockerAPI+"/hosts", nil, &hosts)
	if len(hosts.Hosts) != 0 || len(hosts.Candidates) != 1 || hosts.Candidates[0].RunnerId != host.envID ||
		hosts.Candidates[0].Name != "Dedicated Docker manager" {
		t.Fatalf("Docker host candidates = %+v", hosts)
	}
	hostOrigin := "https://" + net.JoinHostPort(gateway, fmt.Sprint(server.Listener.Addr().(*net.TCPAddr).Port))
	d.must(t, http.MethodPut, dockerAPI+"/hosts/"+issued.envID, map[string]string{"imageId": image, "origin": hostOrigin}, nil, http.StatusConflict)
	d.must(t, http.MethodPut, dockerAPI+"/hosts/"+host.envID, map[string]string{"imageId": image, "origin": hostOrigin}, nil)
	d.must(t, http.MethodGet, dockerAPI+"/hosts", nil, &hosts)
	if len(hosts.Hosts) != 1 || hosts.Hosts[0].Online || len(hosts.Candidates) != 0 {
		t.Fatalf("reserved Docker host = %+v", hosts)
	}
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
	// Fail one stop receipt after the real daemon has stopped the container.
	failStop := filepath.Join(work, "lose-stop-receipt")
	dockerBin, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := `#!/bin/sh
if [ "$1" = stop ] && [ -f "$DEX_TEST_FAIL_STOP" ] && [ "$2" = "$(cat "$DEX_TEST_FAIL_STOP")" ]; then
	rm "$DEX_TEST_FAIL_STOP"
	"$DEX_TEST_DOCKER_BIN" "$@" || exit $?
	exit 1
fi
exec "$DEX_TEST_DOCKER_BIN" "$@"
`
	if err := os.WriteFile(filepath.Join(work, "docker"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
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
			local := node.NewNodeExecutionEnv(node.ExecutionEnvOptions{Cwd: host.state, ShellEnv: map[string]string{
				"PATH":               work + string(os.PathListSeparator) + os.Getenv("PATH"),
				"DEX_TEST_FAIL_STOP": failStop, "DEX_TEST_DOCKER_BIN": dockerBin,
			}})
			_ = outbound.Serve(t.Context(), socket, local)
		}(host.done)
		host.waitOnline(d, true)
	}
	connectHost()
	for _, in := range []map[string]any{
		{"imageId": ""},
		{"cpus": 0},
		{"memoryMb": 0},
		{"name": "Local"},
	} {
		in["hostId"] = host.envID
		d.must(t, http.MethodPost, dockerAPI, in, nil, http.StatusBadRequest)
	}

	create := func(in api.DockerRunnerInput) api.DockerRunnerInstance {
		t.Helper()
		var result api.DockerRunnerInstance
		in.HostId = host.envID
		d.must(t, http.MethodPost, dockerAPI, in, &result, http.StatusCreated)
		awaitDockerCondition(t, "development Runner online", func() bool {
			d.must(t, http.MethodGet, dockerAPI+"/"+result.RunnerId, nil, &result)
			return result.Online && result.State == "running"
		})
		return result
	}
	a := create(api.DockerRunnerInput{Name: new("  Dex build workspace  "), ImageId: new(customImage), Cpus: new(0.5), MemoryMb: new(int64(256))})
	c := create(api.DockerRunnerInput{})
	if a.Name != "Dex build workspace" || a.ImageId != customImage || a.CreatedAt <= 0 ||
		a.Cpus == nil || *a.Cpus != 0.5 || a.MemoryMb == nil || *a.MemoryMb != 256 {
		t.Fatalf("custom Docker Runner = %+v", a)
	}
	if c.Name != c.RunnerId || c.ImageId != image || c.Cpus != nil || c.MemoryMb != nil {
		t.Fatalf("default Docker Runner = %+v", c)
	}
	if got := docker("container", "inspect", "--format", "{{.Image}} {{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}", a.ContainerId); got != customImage+" 500000000 268435456" {
		t.Fatalf("container image or limits = %s", got)
	}
	var resources api.RunnerResources
	d.must(t, http.MethodGet, "/api/settings/runners/"+a.RunnerId+"/resources", nil, &resources)
	if resources.MemoryTotal == nil || *resources.MemoryTotal != 268435456 || resources.BusyTicks == nil || resources.TotalTicks == nil {
		t.Fatalf("limited container resources = %+v", resources)
	}
	d.must(t, http.MethodGet, dockerAPI+"/hosts", nil, &hosts)
	if len(hosts.Hosts) != 1 || !hosts.Hosts[0].Online || hosts.Hosts[0].RunnerId != host.envID ||
		hosts.Hosts[0].ImageId != image || hosts.Hosts[0].Origin != hostOrigin || hosts.Hosts[0].InstanceCount != 2 {
		t.Fatalf("online Docker host = %+v", hosts.Hosts)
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
	d.must(t, http.MethodPost, dockerAPI+"/"+a.RunnerId+"/start", nil, nil)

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
	coder, reviewer := newBot("Task coder"), newBot("Task reviewer")
	taskCreate := func(title string, minutes int, repo string) api.TaskSummary {
		t.Helper()
		var result api.TaskSummary
		d.must(t, http.MethodPost, "/api/tasks", map[string]any{
			"title": title, "assigneeBotId": coder, "status": "ready",
			"runnerConfig": map[string]any{"mode": "create_docker", "hostId": host.envID, "name": title,
				"repoUrl": repo, "collaboratorBotIds": []string{reviewer}, "idleStopMinutes": minutes},
		}, &result, http.StatusCreated)
		return result
	}
	taskPath := func(task api.TaskSummary) string { return "/api/tasks/" + task.Key }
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
	// An Owner can save the new Runner and directory together.
	bind(botC, a.RunnerId, project, http.StatusOK)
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
	status, conflict := d.call(t, http.MethodDelete, dockerAPI+"/"+a.RunnerId, nil)
	if status != http.StatusConflict || !strings.Contains(conflict, "active work") {
		t.Fatalf("destroy active Docker Runner = %d (%s)", status, conflict)
	}
	d.must(t, http.MethodGet, dockerAPI+"/"+a.RunnerId, nil, &a)
	if a.Phase != api.DockerRunnerInstancePhaseReady || !a.Online || a.State != "running" {
		t.Fatalf("active Runner changed after conflict: %+v", a)
	}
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

	var interruptedTask api.TaskSummary
	// Fail the durable container-ID write after Docker create. The same fault also interrupts
	// immediate cleanup when it tries to record the recovered ID, leaving the full recovery case.
	if _, err := conn.ExecContext(t.Context(), `CREATE TRIGGER test_interrupt_docker_id
		BEFORE UPDATE OF container_id ON docker_runners
		BEGIN SELECT RAISE(ABORT, 'synthetic interruption'); END`); err != nil {
		t.Fatal(err)
	}
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"title": "Interrupted Task", "assigneeBotId": coder, "status": "in_progress",
		"runnerConfig": map[string]any{"mode": "create_docker", "hostId": host.envID},
	}, &interruptedTask, http.StatusCreated)
	if interruptedTask.Status != "ready" || interruptedTask.Key == "" || interruptedTask.StartError == nil || *interruptedTask.StartError == "" {
		t.Fatalf("interrupted start did not return the saved Ready Task: %+v", interruptedTask)
	}
	var pending, marker string
	if err := conn.QueryRowContext(t.Context(), "SELECT runner_id, marker FROM docker_runners WHERE container_id = '' AND phase = 'deleting'").Scan(&pending, &marker); err != nil {
		t.Fatal(err)
	}
	var reserved string
	if err := conn.QueryRowContext(t.Context(), "SELECT runner_id FROM task_docker_provisions WHERE task_id = ? AND provisioned_at = 0", interruptedTask.Id).Scan(&reserved); err != nil || reserved != pending {
		t.Fatalf("interrupted Task reservation = %q, err = %v", reserved, err)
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
	var cleared bool
	if err := conn.QueryRowContext(t.Context(), "SELECT runner_id IS NULL FROM task_docker_provisions WHERE task_id = ?", interruptedTask.Id).Scan(&cleared); err != nil || !cleared {
		t.Fatalf("reconciled Task reservation cleared = %v, err = %v", cleared, err)
	}
	d.must(t, http.MethodPatch, taskPath(interruptedTask), map[string]string{"status": "in_progress"}, nil)
	var recovered string
	if err := conn.QueryRowContext(t.Context(), "SELECT runner_id FROM task_docker_provisions WHERE task_id = ? AND provisioned_at > 0", interruptedTask.Id).Scan(&recovered); err != nil || recovered == pending {
		t.Fatalf("recovered Task reservation = %q, err = %v", recovered, err)
	}
	d.must(t, http.MethodPatch, taskPath(interruptedTask), map[string]string{"status": "cancelled"}, nil)
	d.must(t, http.MethodDelete, dockerAPI+"/"+recovered+"?force=true", nil, nil, http.StatusNoContent)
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
	// Force bypasses the guard while work is still in the container.
	send(cs, "bash", map[string]any{"command": "touch /tmp/dex-force-started; while :; do sleep 0.1; done"})
	awaitDockerCondition(t, "force test shell started", func() bool {
		return docker("exec", c.ContainerId, "sh", "-c", "if test -f /tmp/dex-force-started; then echo ready; fi") == "ready"
	})
	d.must(t, http.MethodDelete, dockerAPI+"/"+c.RunnerId, nil, nil, http.StatusConflict)
	d.must(t, http.MethodDelete, dockerAPI+"/"+c.RunnerId+"?force=true", nil, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, cs+"/messages", map[string]string{
		"id": uuid.NewV7().String(), "text": "No new work after destruction",
	}, nil, http.StatusForbidden)
	d.must(t, http.MethodDelete, dockerAPI+"/"+a.RunnerId, nil, nil, http.StatusNoContent)
	for _, item := range []api.DockerRunnerInstance{a, c} {
		d.must(t, http.MethodGet, dockerAPI+"/"+item.RunnerId, nil, nil, http.StatusNotFound)
		if docker("ps", "-aq", "--no-trunc", "--filter", "id="+item.ContainerId) != "" {
			t.Fatal("destroy left container data")
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, server.URL+"/machine/"+a.RunnerId+"/connect", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tokenA)
	res, err := unauthenticated.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("destroyed identity status = %d", res.StatusCode)
	}
	for _, invalid := range []struct{ field, value string }{
		{"repoUrl", "https://synthetic:fixture@example.invalid/fixture.git"},
		{"repoUrl", "file:///tmp/fixture.git"},
		{"repoUrl", "http://example.invalid/fixture.git"},
		{"branch", "--literal"},
		{"branch", "topic..base"},
	} {
		d.must(t, http.MethodPost, "/api/tasks", map[string]any{
			"title": "Reject invalid configuration", "assigneeBotId": coder, "status": "ready",
			"runnerConfig": map[string]any{"mode": "create_docker", "hostId": host.envID, invalid.field: invalid.value},
		}, nil, http.StatusBadRequest)
	}
	// The same Bot can deliver two Tasks without changing its default Runner.
	taskA := taskCreate("Temporary A", 1, hostOrigin+"/fixture/fixture.git")
	taskB := taskCreate("Temporary B", 0, "")
	d.must(t, http.MethodGet, dockerAPI, nil, &instances)
	if len(instances.Runners) != 0 {
		t.Fatalf("creating Ready Tasks allocated %d containers", len(instances.Runners))
	}
	startTask := func(task api.TaskSummary) {
		t.Helper()
		d.must(t, http.MethodPatch, taskPath(task), map[string]string{"status": "in_progress"}, nil)
	}
	// Release both starts together. One may receive a revision error.
	startTogether := make(chan struct{})
	type startResult struct {
		status int
		body   string
	}
	results := make(chan startResult, 2)
	for range 2 {
		go func() {
			<-startTogether
			status, body := d.call(t, http.MethodPatch, taskPath(taskA), map[string]string{"status": "in_progress"})
			results <- startResult{status, body}
		}()
	}
	close(startTogether)
	call(session(coder), "task_update", map[string]any{"id": taskB.Key, "status": "in_progress"}, `"status":"in_progress"`)
	success := 0
	for range 2 {
		result := <-results
		if result.status == http.StatusOK {
			success++
		} else if result.status != http.StatusPreconditionFailed {
			t.Fatalf("concurrent Task start: %d %s", result.status, result.body)
		}
	}
	if success == 0 {
		t.Fatal("neither Task start succeeded")
	}
	detail := func(task api.TaskSummary) api.TaskDetail {
		t.Helper()
		var result api.TaskDetail
		d.must(t, http.MethodGet, taskPath(task), nil, &result)
		if result.Runner == nil || result.Runner.RunnerId == nil || result.Task.ResponsibleSessionId == nil {
			t.Fatalf("missing Task workspace or delivery: %+v", result)
		}
		return result
	}
	da, db := detail(taskA), detail(taskB)
	idA, idB := *da.Runner.RunnerId, *db.Runner.RunnerId
	sessionPath := func(bot string, id int64) string { return fmt.Sprintf("/api/bots/%s/sessions/%d", bot, id) }
	pathA, pathB := sessionPath(coder, *da.Task.ResponsibleSessionId), sessionPath(coder, *db.Task.ResponsibleSessionId)
	d.must(t, http.MethodGet, dockerAPI, nil, &instances)
	if len(instances.Runners) != 2 || idA == idB || len(da.Runner.Sessions) != 1 {
		t.Fatalf("Task Runners = %+v, Task A grants = %+v", instances.Runners, da.Runner.Sessions)
	}
	if count := clones.Load(); count != 1 {
		t.Fatalf("concurrent Task start made %d clone requests, want one", count)
	}
	var wakes int
	if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE session_id = ? AND source = 'task'", *da.Task.ResponsibleSessionId).Scan(&wakes); err != nil || wakes != 1 {
		t.Fatalf("concurrent Task start scheduled %d delivery wakes, err = %v", wakes, err)
	}
	var bot apiBot
	d.must(t, http.MethodGet, "/api/bots/"+coder, nil, &bot)
	if bot.Workdir.RunnerID != "" {
		t.Fatalf("Task changed the Bot default: %+v", bot.Workdir)
	}
	bind(coder, idA, "", http.StatusForbidden)
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"title": "Invalid reuse", "assigneeBotId": coder, "status": "ready",
		"runnerConfig": map[string]any{"mode": "existing", "runnerId": idA, "cwd": da.Runner.Workdir},
	}, nil, http.StatusForbidden)
	d.must(t, http.MethodPut, "/api/settings/providers/task-docker-cli",
		map[string]string{"api": "oar", "args": "demo", "runnerId": idA}, nil, http.StatusForbidden)
	call(pathA, "read", map[string]any{"path": "marker.txt"}, "base-marker")
	subdir := da.Runner.Workdir + "/subdir"
	call(pathA, "bash", map[string]any{"command": "mkdir subdir && echo created"}, "created")
	call(pathA, "session_update", map[string]any{"session": fmt.Sprint(*da.Task.ResponsibleSessionId), "cwd": subdir}, "Changes apply to inputs")
	call(pathA, "bash", map[string]any{"command": "pwd"}, subdir)
	d.must(t, http.MethodPut, pathA+"/project", map[string]string{"cwd": da.Runner.Workdir}, nil)
	call(pathA, "bash", map[string]any{"command": "printf dirty >> marker.txt; printf shared > untracked.txt; git -c user.email=synthetic@example.invalid -c user.name=Fixture commit --allow-empty -qm unpushed; echo prepared"}, "prepared")
	call(pathB, "bash", map[string]any{"command": "test ! -e marker.txt && echo isolated"}, "isolated")
	ordinary := session(coder)
	for _, caller := range []string{ordinary, pathA} {
		listed := callResult(caller, "runner_list", map[string]any{})
		if strings.Contains(listed, idB) || strings.Contains(listed, "Temporary B") {
			t.Fatalf("runner_list disclosed the sibling workspace: %s", listed)
		}
	}
	call(ordinary, "task_new", map[string]any{"title": "Denied provisioning", "runnerConfig": map[string]any{"mode": "create_docker"}}, "tool error:")
	for _, ref := range []string{idB, "Temporary B"} {
		for _, caller := range []string{ordinary, pathA} {
			file := db.Runner.Workdir + "/marker.txt"
			call(caller, "runner_read", map[string]any{"runnerId": ref, "path": file}, "runner access denied")
			call(caller, "runner_write", map[string]any{"runnerId": ref, "path": file, "content": "denied"}, "runner access denied")
			call(caller, "runner_edit", map[string]any{"runnerId": ref, "path": file,
				"edits": []map[string]string{{"oldText": "marker", "newText": "denied"}}}, "runner access denied")
			call(caller, "runner_bash", map[string]any{"runnerId": ref, "command": "echo denied"}, "runner access denied")
		}
	}
	var sandboxRunner api.DockerRunnerInstance
	d.must(t, http.MethodPost, dockerAPI, map[string]string{"hostId": host.envID}, &sandboxRunner, http.StatusCreated)
	sandbox := newBot("Sandbox fixture")
	bind(sandbox, sandboxRunner.RunnerId, "", http.StatusOK)
	sandboxPath := session(sandbox)
	_, sandboxSession, _ := strings.Cut(sandboxPath, "/sessions/")
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO task_runner_collaborators (task_id, bot_id, created_at) VALUES (?, ?, ?)", taskB.Id, sandbox, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO task_runner_sessions (task_id, generation, session_id, bot_id) SELECT id, generation, ?, ? FROM tasks WHERE id = ?", sandboxSession, sandbox, taskB.Id); err != nil {
		t.Fatal(err)
	}
	call(sandboxPath, "runner_bash", map[string]any{"runnerId": idB, "command": "echo denied"}, "runner access denied")
	d.must(t, http.MethodDelete, dockerAPI+"/"+sandboxRunner.RunnerId+"?force=true", nil, nil, http.StatusNoContent)
	call(pathA, "session_new", map[string]any{"bot": reviewer, "title": "Task sharing", "runnerId": idA,
		"cwd": da.Runner.Workdir, "provider": "faux", "modelId": "tool", "message": `bash {"command":"cat marker.txt untracked.txt"}`}, "Task sharing")
	var reviewID int64
	awaitDockerCondition(t, "collaborator grant", func() bool {
		err := conn.QueryRowContext(t.Context(), "SELECT session_id FROM task_runner_sessions WHERE task_id = ? AND bot_id = ? AND revoked_at IS NULL", taskA.Id, reviewer).Scan(&reviewID)
		return err == nil
	})
	reviewPath := sessionPath(reviewer, reviewID)
	reviewWatch := d.watchPath(t, reviewPath+"/events")
	reviewWatch.until(t, "reviewer can read tracked and untracked changes", answeredWith("dirtyshared"))
	reviewWatch.cancel()
	waitQuiet(t, conn)
	call(pathA, "task_update", map[string]any{"id": taskA.Key, "status": "in_review", "result": "Verified the shared files."}, `"status":"in_review"`)
	if status := detail(taskA).Task.Status; status != "in_review" {
		t.Fatalf("Task review status = %s", status)
	}
	call(reviewPath, "read", map[string]any{"path": "untracked.txt"}, "shared")
	call(reviewPath, "monitor_create", map[string]any{
		"command": "while :; do sleep 0.1; done", "label": "Review process", "wake": "none",
	}, "Review process")
	call(reviewPath, "monitor_create", map[string]any{
		"command": "touch .monitor-started; while :; do sleep 0.1; done", "prompt": "Review check", "delaySeconds": 60,
	}, "Review check")
	if _, err := conn.ExecContext(t.Context(), "UPDATE monitors SET due_at = ? WHERE session_id = ? AND prompt = 'Review check'", time.Now().UnixMilli(), reviewID); err != nil {
		t.Fatal(err)
	}
	var instanceA api.DockerRunnerInstance
	d.must(t, http.MethodGet, dockerAPI+"/"+idA, nil, &instanceA)
	awaitDockerCondition(t, "deferred check started inside the authorized workspace", func() bool {
		return docker("exec", instanceA.ContainerId, "sh", "-c", "if test -f \"$1\"; then echo ready; fi", "check", da.Runner.Workdir+"/.monitor-started") == "ready"
	})
	docker("exec", instanceA.ContainerId, "rm", da.Runner.Workdir+"/.monitor-started")
	var preflight api.DockerRunnerPreflight
	d.must(t, http.MethodGet, dockerAPI+"/"+idA+"/preflight", nil, &preflight)
	if preflight.Status != "checked" || len(preflight.Workspaces) != 1 {
		t.Fatalf("Git preflight = %+v", preflight)
	}
	check := preflight.Workspaces[0]
	if check.Modified == nil || *check.Modified != 1 || check.Untracked == nil || *check.Untracked != 1 || check.Unpushed == nil || *check.Unpushed != 1 {
		t.Fatalf("Git preflight counts = %+v", check)
	}
	d.must(t, http.MethodDelete, taskPath(taskA)+"/runner/collaborators/"+reviewer, nil, nil, http.StatusNoContent)
	eventually(t, "revocation stops the reviewer process", func() (bool, any) {
		var state string
		err := conn.QueryRowContext(t.Context(), "SELECT state FROM monitors WHERE session_id = ? AND label = 'Review process'", reviewID).Scan(&state)
		return err == nil && state == "stopped", state
	})
	eventually(t, "revocation cancels the running check", func() (bool, any) {
		var state string
		err := conn.QueryRowContext(t.Context(), "SELECT state FROM monitors WHERE session_id = ? AND prompt = 'Review check'", reviewID).Scan(&state)
		return err == nil && state == "cancelled", state
	})
	if _, err := conn.ExecContext(t.Context(), "INSERT INTO task_runner_collaborators (task_id, bot_id, created_at) VALUES (?, ?, ?)", taskA.Id, reviewer, time.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	stale := uuid.NewV7().String()
	status, _ = d.call(t, http.MethodPost, reviewPath+"/messages", map[string]string{"id": stale, "text": `read {"path":"untracked.txt"}`})
	if status != http.StatusForbidden {
		if row := waitResultSubmission(t, conn, stale, "unanswered"); !strings.Contains(row.reason, "runner access denied") {
			t.Fatalf("revoked reviewer received workspace access: %+v", row)
		}
	}
	d.must(t, http.MethodDelete, taskPath(taskA)+"/runner/sessions/"+fmt.Sprint(*da.Task.ResponsibleSessionId), nil, nil, http.StatusNoContent)
	d.must(t, http.MethodPatch, taskPath(taskA), map[string]string{"deliveryAction": "stop"}, nil)
	startTask(taskA)
	restarted := detail(taskA)
	if *restarted.Task.ResponsibleSessionId == *da.Task.ResponsibleSessionId || *restarted.Runner.RunnerId != idA {
		t.Fatal("restart did not rotate the delivery Session and keep the workspace")
	}
	pathA = sessionPath(coder, *restarted.Task.ResponsibleSessionId)
	call(pathA, "read", map[string]any{"path": "marker.txt"}, "dirty")
	call(pathB, "bash", map[string]any{"command": "echo sibling-active"}, "sibling-active")

	waitForIdle := func() api.DockerRunnerInstance {
		t.Helper()
		timeout, cancel := context.WithTimeout(t.Context(), 85*time.Second)
		defer cancel()
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			var instance api.DockerRunnerInstance
			d.must(t, http.MethodGet, dockerAPI+"/"+idA, nil, &instance)
			if instance.State == "exited" && instance.StopReason != nil && *instance.StopReason == "idle" {
				return instance
			}
			select {
			case <-timeout.Done():
				t.Fatalf("idle stop timeout: %+v", instance)
			case <-tick.C:
			}
		}
	}
	var firstIdle api.DockerRunnerInstance
	d.must(t, http.MethodGet, dockerAPI+"/"+idA, nil, &firstIdle)
	if err := os.WriteFile(failStop, []byte(firstIdle.ContainerId), 0600); err != nil {
		t.Fatal(err)
	}
	idle := waitForIdle()
	if _, err := os.Stat(failStop); !os.IsNotExist(err) {
		t.Fatalf("idle stop did not exercise the lost receipt: %v", err)
	}
	d.must(t, http.MethodGet, dockerAPI+"/"+idA+"/preflight", nil, &preflight)
	if preflight.Status != "unverified" {
		t.Fatalf("offline Git preflight = %+v", preflight)
	}
	call(pathA, "read", map[string]any{"path": "untracked.txt"}, "shared")
	if next := waitForIdle(); next.ContainerId != idle.ContainerId {
		t.Fatal("idle wake recreated the container")
	}
	var manual api.DockerRunnerInstance
	d.must(t, http.MethodPost, dockerAPI+"/"+idA+"/stop", nil, &manual)
	if manual.StopReason == nil || *manual.StopReason != "manual" {
		t.Fatalf("manual stop did not override idle stop: %+v", manual)
	}
	if err := control.Close(); err != nil {
		t.Fatal(err)
	}
	host.disconnect()
	control = start()
	connectHost()
	manualRequest := uuid.NewV7().String()
	d.call(t, http.MethodPost, pathA+"/messages", map[string]string{"id": manualRequest, "text": `read {"path":"untracked.txt"}`})
	if row := waitResultSubmission(t, conn, manualRequest, "unanswered"); !strings.Contains(row.reason, "Settings → Runners → Start") {
		t.Fatalf("manual stop Turn reason = %+v", row)
	}
	d.must(t, http.MethodPatch, taskPath(taskA), map[string]string{"deliveryAction": "stop"}, nil)
	d.must(t, http.MethodPatch, taskPath(taskA), map[string]string{"status": "in_progress"}, nil, http.StatusConflict)
	d.must(t, http.MethodPost, dockerAPI+"/"+idA+"/start", nil, nil)
	startTask(taskA)
	restarted = detail(taskA)
	call(sessionPath(coder, *restarted.Task.ResponsibleSessionId), "read", map[string]any{"path": "untracked.txt"}, "shared")

	d.must(t, http.MethodPut, "/api/settings/providers/task-cli-guard", localCLI, nil)
	cliSession := session(coder)
	eventually(t, "synthetic CLI provider is discovered", func() (bool, any) {
		status, body := d.call(t, http.MethodPut, cliSession+"/settings", map[string]string{"provider": "task-cli-guard", "modelId": "default"})
		return status == http.StatusOK, body
	})
	// Simulate saved CLI Sessions with an unauthorized project Runner. Admission
	// must use the source Session grant regardless of any ordinary Task link.
	for _, caller := range []string{cliSession, sessionPath(coder, *restarted.Task.ResponsibleSessionId)} {
		_, cliID, _ := strings.Cut(caller, "/sessions/")
		if _, err := conn.ExecContext(t.Context(), "UPDATE sessions SET runner_id = ?, model_provider = 'task-cli-guard', model_id = 'default' WHERE id = ?", idB, cliID); err != nil {
			t.Fatal(err)
		}
		cliRequest := uuid.NewV7().String()
		cliStatus, cliBody := d.call(t, http.MethodPost, caller+"/messages", map[string]string{"id": cliRequest, "text": "unauthorized CLI turn"})
		if cliStatus != http.StatusForbidden {
			if row := waitResultSubmission(t, conn, cliRequest, "unanswered"); !strings.Contains(row.reason, "runner access denied") {
				t.Fatalf("Task CLI route did not report access denial: %+v", row)
			}
		} else if !strings.Contains(cliBody, "runner access denied") {
			t.Fatalf("Task CLI route returned an unrelated denial: %s", cliBody)
		}
	}
	if count := clones.Load(); count != 1 {
		t.Fatalf("restarted Task made %d clone requests, want one", count)
	}

	// An out-of-band container removal must never cause a blank replacement.
	d.must(t, http.MethodPatch, taskPath(taskA), map[string]string{"deliveryAction": "stop"}, nil)
	docker("rm", "-f", manual.ContainerId)
	d.must(t, http.MethodPatch, taskPath(taskA), map[string]string{"status": "in_progress"}, nil, http.StatusConflict)
	d.must(t, http.MethodGet, dockerAPI+"/"+idA, nil, &manual)
	if manual.State != "missing" {
		t.Fatalf("removed delivered workspace = %+v", manual)
	}
	for _, id := range []string{idA, idB} {
		d.must(t, http.MethodDelete, dockerAPI+"/"+id+"?force=true", nil, nil, http.StatusNoContent)
	}
	t.Log("Task workspace grants, lazy allocation, clone, preflight, idle wake, and manual stop verified")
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
	docker("image", "rm", tag, customTag)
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

func dockerTestServer(t *testing.T, gateway string, repository http.Handler) (*httptest.Server, []byte, *atomic.Pointer[http.Handler]) {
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
		if strings.HasPrefix(r.URL.Path, "/fixture/") {
			http.StripPrefix("/fixture", repository).ServeHTTP(w, r)
			return
		}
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

func TestUserOpenConsoleCannotCreateTaskDockerRunner(t *testing.T) {
	t.Parallel()
	d := startDex(t, t.TempDir(), "")
	d.must(t, http.MethodPost, "/api/tasks", map[string]any{
		"assigneeBotId": "default", "title": "Open console Docker request",
		"runnerConfig": map[string]string{"mode": "create_docker", "hostId": "unavailable"},
	}, nil, http.StatusForbidden)
	var tasks api.TaskList
	d.must(t, http.MethodGet, "/api/tasks", nil, &tasks)
	if len(tasks.Tasks) != 0 {
		t.Fatal("declined request created a Task")
	}
}
