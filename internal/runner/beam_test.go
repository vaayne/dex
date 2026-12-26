package runner

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	durableenv "github.com/Pi-in-Go/PiG/durable/env"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

type beamTestTransport struct{ to *url.URL }

func (t beamTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" || req.URL.Host != "app.beam.cloud" {
		return nil, fmt.Errorf("unexpected Beam origin: %s", req.URL.Host)
	}
	req = req.Clone(req.Context())
	req.URL.Scheme = t.to.Scheme
	req.URL.Host = t.to.Host
	return http.DefaultTransport.RoundTrip(req)
}

type beamFixture struct {
	root         string
	mu           sync.Mutex
	next         int
	pods         map[string]string
	exits        map[int]int
	cancelCount  int
	ttls         int
	lastLaunch   string
	launches     map[string]int
	failStop     bool
	failConfirm  bool
	corruptFrame atomic.Bool
	envInCommand atomic.Bool
	boundWrites  atomic.Bool
	rejectChunk  atomic.Bool
	asyncTool    atomic.Bool
	noExitTool   atomic.Bool
	dropLaunch   atomic.Bool
	unknownStop  atomic.Bool
	terminalOnce atomic.Bool
	onStop       func(string)
	expired      map[string]bool
	loseExit     atomic.Bool
	outputs      map[int]string
}

func (f *beamFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer beam-synthetic" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, beamGateway+"/"), "/")
	reply := map[string]any{"ok": true}
	fail := func() { w.WriteHeader(http.StatusBadRequest) }
	switch {
	case len(parts) == 1 && parts[0] == "pods":
		var body map[string]string
		if err := json.UnmarshalRead(r.Body, &body); err != nil || body["stubId"] != "stub-synthetic" {
			fail()
			return
		}
		f.mu.Lock()
		f.next++
		id := fmt.Sprintf("container-%d", f.next)
		root := filepath.Join(f.root, id)
		err := os.MkdirAll(filepath.Join(root, "tmp"), 0o700)
		f.pods[id] = root
		f.mu.Unlock()
		if err != nil {
			fail()
			return
		}
		reply["containerId"] = id
	case len(parts) >= 3:
		id, op := parts[1], parts[2]
		f.mu.Lock()
		root := f.pods[id]
		expired := f.expired[id]
		if op == "status" && r.URL.RawQuery == "" && f.terminalOnce.Load() {
			delete(f.expired, id)
		}
		f.mu.Unlock()
		if op == "status" && r.URL.RawQuery == "" && expired {
			_ = json.MarshalWrite(w, map[string]any{"ok": true, "status": "timeout"})
			return
		}
		if root == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		podPath := func(p string) string { return filepath.Join(root, strings.TrimPrefix(p, "/")) }
		switch op {
		case "connect":
			reply["stubId"] = "stub-synthetic"
		case "ttl":
			f.mu.Lock()
			f.ttls++
			f.mu.Unlock()
		case "stop":
			f.mu.Lock()
			if f.unknownStop.Load() {
				f.mu.Unlock()
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if f.failStop {
				reply["ok"] = false
			} else if !f.failConfirm {
				delete(f.pods, id)
				f.expired[id] = true
			}
			onStop := f.onStop
			f.mu.Unlock()
			if onStop != nil {
				onStop(id)
			}
		case "status":
			if r.URL.RawQuery == "" {
				f.mu.Lock()
				reply["ok"], reply["status"] = !f.failConfirm, "running"
				f.mu.Unlock()
				break
			}
			pid, _ := strconv.Atoi(r.URL.Query().Get("pid"))
			f.mu.Lock()
			exit, done := f.exits[pid]
			f.mu.Unlock()
			reply["exitCode"] = -1
			if done {
				reply["exitCode"] = exit
				if f.noExitTool.Load() {
					delete(reply, "exitCode")
					reply["status"] = "done"
				}
			}
		case "stdout":
			pid, _ := strconv.Atoi(r.URL.Query().Get("pid"))
			f.mu.Lock()
			reply["stdout"] = f.outputs[pid]
			f.mu.Unlock()
		case "files":
			var body struct {
				ContainerPath string `json:"containerPath"`
				Data          []byte `json:"data"`
			}
			if f.boundWrites.Load() || len(parts) != 4 || parts[3] != "upload" || json.UnmarshalRead(r.Body, &body) != nil ||
				os.WriteFile(podPath(body.ContainerPath), body.Data, 0o600) != nil {
				fail()
				return
			}
		case "exec":
			var body struct {
				Command string            `json:"command"`
				Wait    bool              `json:"wait"`
				Env     map[string]string `json:"env"`
			}
			payload, err := io.ReadAll(io.LimitReader(r.Body, 60<<10))
			if err != nil || json.Unmarshal(payload, &body) != nil {
				fail()
				return
			}
			if strings.Contains(body.Command, "beam-review-env-marker") {
				f.envInCommand.Store(true)
			}
			// Parse the SDK's shell quoting with shlex. Run the real image
			// helper and its supervised child under the fixture's home.
			parser := exec.CommandContext(r.Context(), "/usr/bin/python3", "-I", "-c", "import json,shlex,sys;print(json.dumps(shlex.split(sys.argv[1])))", body.Command)
			data, err := parser.Output()
			var argv []string
			if err != nil || json.Unmarshal(data, &argv) != nil || len(argv) != 6 || argv[0] != "/usr/bin/python3" || argv[3] != beamHelper {
				fail()
				return
			}
			var args map[string]any
			if json.Unmarshal([]byte(argv[5]), &args) != nil {
				fail()
				return
			}
			for _, key := range []string{"dir", "cwd", "root", "path", "source", "temp"} {
				if val, ok := args[key].(string); ok && val != "" {
					args[key] = podPath(val)
				}
			}
			if argv[4] == "write-chunk" && args["offset"] != float64(0) && f.rejectChunk.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if f.loseExit.Load() && (argv[4] == "poll" || argv[4] == "cancel") {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if argv[4] == "cancel" {
				f.mu.Lock()
				f.cancelCount++
				f.mu.Unlock()
			}
			argsJSON, _ := json.Marshal(args)
			argv[5] = string(argsJSON)
			cmd := exec.CommandContext(context.WithoutCancel(r.Context()), argv[0], argv[1:]...)
			cmd.Dir = root
			cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + root}
			for key, value := range body.Env {
				cmd.Env = append(cmd.Env, key+"="+value)
			}
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Start(); err != nil {
				fail()
				return
			}
			pid := cmd.Process.Pid
			reply["pid"] = pid
			if !body.Wait {
				f.mu.Lock()
				f.lastLaunch = id
				f.launches[id]++
				f.mu.Unlock()
			}
			if body.Wait && !f.asyncTool.Load() {
				err := cmd.Wait()
				reply["done"], reply["exitCode"], reply["stdout"] = true, cmd.ProcessState.ExitCode(), stdout.String()
				if f.noExitTool.Load() {
					delete(reply, "exitCode")
				}
				if argv[4] == "poll" && f.corruptFrame.Load() {
					var page beamProcessPoll
					if json.Unmarshal(stdout.Bytes(), &page) == nil && page.Frame.Length != nil && *page.Frame.Length > 0 && f.corruptFrame.Swap(false) {
						reply["stdout"] = "{"
					}
				}
				if err != nil && cmd.ProcessState.ExitCode() == 0 {
					fail()
					return
				}
			} else {
				go func() {
					_ = cmd.Wait()
					f.mu.Lock()
					f.exits[pid] = cmd.ProcessState.ExitCode()
					f.outputs[pid] = stdout.String()
					f.mu.Unlock()
				}()
				if !body.Wait && f.dropLaunch.Swap(false) {
					w.WriteHeader(http.StatusServiceUnavailable)
					_ = json.MarshalWrite(w, map[string]string{"errorMsg": "beam-review-env-marker"})
					return
				}
			}
		default:
			fail()
			return
		}
	default:
		fail()
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.MarshalWrite(w, reply)
}

func TestUserBeamRunnerStreamsAndCancelsCommandsAndReadsWorkspace(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the Beam image helper requires Linux")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	data := t.TempDir()
	fixture := &beamFixture{root: data, pods: map[string]string{}, exits: map[int]int{}, expired: map[string]bool{}, outputs: map[int]string{}, launches: map[string]int{}}
	server := httptest.NewServer(fixture)
	defer server.Close()
	to, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Open(ctx, filepath.Join(data, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	q := sqlc.New(conn)
	_, err = q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: "beam", Name: "Beam", Kind: string(KindE2B), Secret: "beam-synthetic",
		Config: `{"backend":"beam","template":"stub-synthetic","timeoutSeconds":2}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, bot := range []string{"bot-one", "bot-two"} {
		_, err = q.CreateBot(ctx, sqlc.CreateBotParams{ID: bot, Name: bot, RunnerID: "beam", ThinkingLevel: "off"})
		if err != nil {
			t.Fatal(err)
		}
	}
	manager := func() *Manager {
		m := NewManager(ManagerConfig{DataDir: data, Queries: q})
		m.e2b.beamHTTP.Transport = beamTestTransport{to}
		t.Cleanup(func() { _ = m.Close(context.Background()) })
		return m
	}
	m := manager()
	probe, err := m.Probe(ctx, nil, Spec{Kind: KindE2B, Secret: "beam-synthetic", Config: `{"backend":"beam","template":"stub-synthetic"}`})
	if err != nil || !probe.OK {
		t.Fatalf("Beam probe=%+v err=%v", probe, err)
	}
	h, err := m.Open(ctx, "bot-one", "")
	if err != nil {
		t.Fatal(err)
	}
	env, err := h.Env(ctx, "", map[string]string{"BEAM_FIXTURE": "available"})
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := strings.Builder{}, strings.Builder{}
	res, err := env.Exec(ctx, []string{"python3", "-c", `import os; os.write(1,b'tick\n'*14000+b'last'); os.write(2,b'err-tail'); assert os.environ['BEAM_FIXTURE']=='available'; raise SystemExit(7)`}, &durableenv.ShellExecOptions{
		OnOutput: func(_ context.Context, text string, info durableenv.ShellOutputInfo) {
			if info.Stream == durableenv.ShellStdout {
				stdout.WriteString(text)
			} else {
				stderr.WriteString(text)
			}
		},
	})
	if err != nil || res.ExitCode != 7 || stdout.String() != strings.Repeat("tick\n", 14000)+"last" || stderr.String() != "err-tail" {
		t.Fatalf("exit=%+v err=%v stdout=%d stderr=%q", res, err, stdout.Len(), stderr.String())
	}

	t.Run("keeps command credentials out of the command", func(t *testing.T) {
		for _, inherit := range []bool{true, false} {
			res, err := env.Exec(ctx, []string{"/usr/bin/python3", "-c",
				"import os,sys; inherit = sys.argv[1] == 'true'; assert ('BEAM_FIXTURE' in os.environ) == inherit; assert ('HOME' in os.environ) == inherit; assert os.environ.get('REVIEW_TOKEN')",
				strconv.FormatBool(inherit)},
				&durableenv.ShellExecOptions{InheritEnv: &inherit, Env: map[string]string{"REVIEW_TOKEN": "beam-review-env-marker"}})
			if err != nil || res.ExitCode != 0 || fixture.envInCommand.Load() {
				t.Errorf("inherit=%t exit=%d credential in command=%t err=%v", inherit, res.ExitCode, fixture.envInCommand.Load(), err)
			}
		}
	})

	t.Run("lists and reads workspace instructions through a symlink", func(t *testing.T) {
		const instructions = "review instructions"
		if err := env.WriteFile(ctx, "real/AGENTS.md", instructions); err != nil {
			t.Fatal(err)
		}
		if _, err := env.Exec(ctx, "ln -s real alias", nil); err != nil {
			t.Fatal(err)
		}
		resolved, err := env.CanonicalPath(ctx, "alias/AGENTS.md")
		if err != nil || !strings.HasSuffix(resolved, "/real/AGENTS.md") {
			t.Fatalf("canonical path: %q %v", resolved, err)
		}
		entries, err := env.ListDir(ctx, "alias")
		if err != nil || len(entries) != 1 || entries[0].Name != "AGENTS.md" {
			t.Fatalf("list: %v %v", entries, err)
		}
		text, err := env.ReadTextFile(ctx, "alias/AGENTS.md")
		if err != nil || text != instructions {
			t.Fatalf("instructions: %q %v", text, err)
		}
	})

	t.Run("writes bounded chunks and keeps the original on failure", func(t *testing.T) {
		fixture.boundWrites.Store(true)
		defer fixture.boundWrites.Store(false)
		contents := bytes.Repeat([]byte{255, 0, 1}, 38000)
		if err := env.WriteFile(ctx, "chunked", contents); err != nil {
			t.Fatal(err)
		}
		fixture.rejectChunk.Store(true)
		err := env.WriteFile(ctx, "chunked", bytes.Repeat([]byte("z"), len(contents)))
		fixture.rejectChunk.Store(false)
		if err == nil {
			t.Fatal("write reported success after a failed chunk")
		}
		actual, err := env.ReadBinaryFile(ctx, "chunked")
		if err != nil || !bytes.Equal(actual, contents) {
			t.Fatalf("previous content was lost: %d %v", len(actual), err)
		}
		entries, err := env.ListDir(ctx, ".")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name, ".dex-beam-") {
				t.Fatal("temporary write remains")
			}
		}
		result, err := env.Exec(ctx, []string{"python3", "-c", "import sys; sys.stdout.write('x' * 500000); sys.stderr.write('tail')"},
			&durableenv.ShellExecOptions{Spill: new(durableenv.ShellSpillOptions{AfterBytes: 1000})})
		if err != nil || result.SpillPath == "" {
			t.Fatalf("spill: %+v %v", result, err)
		}
		spill, err := env.ReadBinaryFile(ctx, result.SpillPath)
		if err != nil || len(spill) != 500004 || bytes.Count(spill, []byte("x")) != 500000 || !bytes.Contains(spill, []byte("tail")) {
			t.Fatalf("spill length: %d %v", len(spill), err)
		}
		if err := env.Remove(ctx, result.SpillPath, nil); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("accepts optional exit codes and waits for asynchronous image tools", func(t *testing.T) {
		fixture.noExitTool.Store(true)
		defer fixture.noExitTool.Store(false)
		if _, err := env.ReadTextFile(ctx, "real/AGENTS.md"); err != nil {
			t.Fatalf("inline: %v", err)
		}
		fixture.asyncTool.Store(true)
		defer fixture.asyncTool.Store(false)
		if _, err := env.ReadTextFile(ctx, "real/AGENTS.md"); err != nil {
			t.Fatalf("async: %v", err)
		}
	})

	raw := bytes.Repeat([]byte{0, 255, 17}, 100000)
	if err := env.WriteFile(ctx, "binary", raw); err != nil {
		t.Fatal(err)
	}
	reconnected, err := manager().Open(ctx, "bot-one", "")
	if err != nil {
		t.Fatal(err)
	}
	actual, err := ReadFileIn(ctx, reconnected, reconnected.Workspace(), "binary", int64(len(raw)))
	if err != nil || !bytes.Equal(actual, raw) {
		t.Fatalf("reconnected bytes=%d, err=%v", len(actual), err)
	}
	if _, err := ReadFileIn(ctx, reconnected, reconnected.Workspace(), "binary", int64(len(raw))-1); err == nil {
		t.Fatal("published a file above its limit")
	}
	other, err := m.Open(ctx, "bot-two", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadWorkspaceFile(ctx, other, "binary", int64(len(raw))); err == nil {
		t.Fatal("a different bot read the file")
	}
	if _, err := env.Exec(ctx, `mkdir -p ../outside; cp binary ../outside/data; ln -s ../outside escape; ln -s binary link; mkfifo pipe`, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"escape/data", "link", "pipe"} {
		if _, err := ReadWorkspaceFile(ctx, h, name, int64(len(raw))); err == nil {
			t.Fatalf("published %s", name)
		}
	}
	bound, err := q.GetBot(ctx, "bot-one")
	if err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	startTTL := fixture.ttls
	sandboxRoot := fixture.pods[bound.RunnerSandboxID]
	fixture.mu.Unlock()
	releasePath := filepath.Join(sandboxRoot, "workspace", "release")
	renewed := false
	res, err = env.Exec(ctx, `printf waiting; while [ ! -f release ]; do sleep 0.05; done`, &durableenv.ShellExecOptions{
		Timeout: new(6.0),
		OnOutput: func(active context.Context, out string, _ durableenv.ShellOutputInfo) {
			if out != "waiting" {
				return
			}
			limit, stop := context.WithTimeout(active, 4*time.Second)
			defer stop()
			for limit.Err() == nil {
				fixture.mu.Lock()
				renewed = fixture.ttls >= startTTL+2 // Initial renewal plus an active heartbeat.
				fixture.mu.Unlock()
				if renewed {
					if err := os.WriteFile(releasePath, nil, 0o600); err != nil {
						t.Error(err)
					}
					return
				}
				_ = waitBeamPoll(limit)
			}
		},
	})
	if err != nil || res.ExitCode != 0 || !renewed {
		t.Fatalf("running command did not renew the original sandbox: %+v %v", res, err)
	}

	fixture.corruptFrame.Store(true)
	if _, err := env.Exec(ctx, "printf x >> no-replay; printf data", nil); err == nil {
		t.Fatal("reported success after a corrupt output frame")
	}
	if count, err := env.ReadTextFile(ctx, "no-replay"); err != nil || count != "x" {
		t.Fatalf("a failed command was lost or repeated: %q %v", count, err)
	}

	siblingCtx, stopSibling := context.WithCancel(ctx)
	defer stopSibling()
	siblingReady := make(chan struct{})
	siblingDone := make(chan error, 1)
	go func() {
		var output strings.Builder
		result, err := env.Exec(siblingCtx, `printf ready; while [ ! -f sibling-release ]; do sleep 0.05; done; printf survived`, &durableenv.ShellExecOptions{
			Timeout: new(10.0),
			OnOutput: func(_ context.Context, text string, _ durableenv.ShellOutputInfo) {
				output.WriteString(text)
				if output.String() == "ready" {
					close(siblingReady)
				}
			},
		})
		if err == nil && (result.ExitCode != 0 || output.String() != "readysurvived") {
			err = fmt.Errorf("other command got exit %d and output %q", result.ExitCode, output.String())
		}
		siblingDone <- err
	}()
	select {
	case <-siblingReady:
	case err := <-siblingDone:
		t.Fatalf("other command did not start: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	t.Run("an unsent command preserves the active workspace", func(t *testing.T) {
		// JSON cannot encode this argument. The gateway must not run it.
		if _, err := env.Exec(ctx, []string{"/bin/true", string([]byte{0xff})}, nil); err == nil ||
			strings.Contains(err.Error(), "unconfirmed") {
			t.Errorf("unsent command outcome was not known: %v", err)
		}
		if count, err := env.ReadTextFile(ctx, "no-replay"); err != nil || count != "x" {
			t.Errorf("unsent command made the workspace unavailable: %q %v", count, err)
		}
	})
	var escapedOutput strings.Builder
	commandCtx, stop := context.WithCancel(ctx)
	defer stop()
	_, err = env.Exec(commandCtx, `python3 -c 'import os,time; os.setsid(); print(os.getpid(), flush=True); time.sleep(60)' & wait`, &durableenv.ShellExecOptions{
		OnOutput: func(_ context.Context, s string, _ durableenv.ShellOutputInfo) {
			escapedOutput.WriteString(s)
			if strings.HasSuffix(escapedOutput.String(), "\n") {
				stop()
			}
		},
	})
	if err == nil || strings.Contains(err.Error(), "unconfirmed") {
		t.Fatalf("expected confirmed cancellation, got %v", err)
	}
	pid, pidErr := strconv.Atoi(strings.TrimSpace(escapedOutput.String()))
	if pidErr != nil || pid <= 0 {
		t.Fatalf("escaped child did not report its PID: %q", escapedOutput.String())
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); !os.IsNotExist(err) {
		t.Fatalf("escaped child still exists: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sandboxRoot, "workspace", "sibling-release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-siblingDone:
		if err != nil {
			t.Fatalf("cancellation affected the other command: %v", err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	_, err = env.Exec(ctx, `sleep 60 & wait`, &durableenv.ShellExecOptions{Timeout: new(0.2)})
	if err == nil || !strings.Contains(err.Error(), "timeout:") {
		t.Fatalf("expected confirmed timeout, got %v", err)
	}
	config, err := q.GetRunner(ctx, "beam")
	if err != nil {
		t.Fatal(err)
	}
	_, err = q.CreateRunner(ctx, sqlc.CreateRunnerParams{
		ID: "beam-override", Name: "Beam override", Kind: string(KindE2B), Config: config.Config, Secret: config.Secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	override, err := m.Open(ctx, "bot-one", "beam-override")
	if err != nil {
		t.Fatal(err)
	}
	overrideEnv, err := override.Env(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if exists, err := overrideEnv.Exists(ctx, "binary"); err != nil || exists {
		t.Fatalf("the override shared the default workspace: %t %v", exists, err)
	}
	t.Run("an override retries cleanup before replacing the lease", func(t *testing.T) {
		fixture.mu.Lock()
		fixture.failStop = true
		fixture.mu.Unlock()
		defer func() {
			fixture.mu.Lock()
			fixture.failStop = false
			fixture.mu.Unlock()
		}()
		fixture.dropLaunch.Store(true)
		if _, err := overrideEnv.Exec(ctx, "printf x >> override-attempts", nil); err == nil ||
			!strings.Contains(err.Error(), "unconfirmed") {
			t.Fatalf("expected an unconfirmed start: %v", err)
		}
		fixture.mu.Lock()
		oldID := fixture.lastLaunch
		fixture.mu.Unlock()
		if _, err := override.Env(ctx, "", nil); err == nil || LeaseExpired(override) {
			t.Fatalf("override reopened before cleanup confirmation: %v", err)
		}
		fixture.mu.Lock()
		fixture.failStop = false
		fixture.mu.Unlock()
		if _, err := override.Env(ctx, "", nil); err == nil || !LeaseExpired(override) {
			t.Fatalf("override lease was not released after cleanup: %v", err)
		}
		fixture.mu.Lock()
		attempts, stopped := fixture.launches[oldID], fixture.expired[oldID]
		fixture.mu.Unlock()
		if !stopped || attempts != 1 {
			t.Fatalf("old override %q: stopped=%t launches=%d", oldID, stopped, attempts)
		}
		next, err := m.Open(ctx, "bot-one", "beam-override")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = next.Close(ctx) }()
		e, err := next.Env(ctx, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := e.Exec(ctx, "test ! -e override-attempts", nil)
		if err != nil || res.ExitCode != 0 {
			t.Fatalf("failed command appeared in the replacement: %+v %v", res, err)
		}
	})
	if err := override.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := overrideEnv.Exists(ctx, "binary"); err == nil {
		t.Fatal("the temporary container remained usable after close")
	}
	if _, err := env.Exec(ctx, []string{"/no-such-beam-command"}, nil); err == nil {
		t.Fatal("missing executable had a successful result")
	}
	bot, err := q.GetBot(ctx, "bot-one")
	if err != nil {
		t.Fatal(err)
	}
	fixture.mu.Lock()
	root, canceled, ttls := fixture.pods[bot.RunnerSandboxID], fixture.cancelCount, fixture.ttls
	fixture.mu.Unlock()
	entries, err := os.ReadDir(filepath.Join(root, "tmp"))
	if err != nil || len(entries) != 0 || canceled < 1 || ttls < 1 {
		t.Fatalf("command cleanup: files=%v cancel=%d ttl=%d err=%v", entries, canceled, ttls, err)
	}
	fixture.mu.Lock()
	fixture.failStop = true
	fixture.mu.Unlock()
	t.Run("a generic 404 cannot confirm reset", func(t *testing.T) {
		fixture.unknownStop.Store(true)
		defer fixture.unknownStop.Store(false)
		if err := m.ResetBot(ctx, "bot-one"); err == nil {
			t.Fatal("generic 404 reported a successful stop")
		}
		row, err := q.GetBot(ctx, "bot-one")
		if err != nil || row.RunnerSandboxID != bot.RunnerSandboxID {
			t.Fatalf("generic 404 lost the earlier container ID: %q %v", row.RunnerSandboxID, err)
		}
	})
	if err := m.ResetBot(ctx, "bot-one"); err == nil {
		t.Fatal("reported reset success on a rejected stop")
	}
	beforeRetry, err := q.GetBot(ctx, "bot-one")
	if err != nil || beforeRetry.RunnerSandboxID != bot.RunnerSandboxID {
		t.Fatalf("failed reset lost the old sandbox ID: %q %v", beforeRetry.RunnerSandboxID, err)
	}
	fixture.mu.Lock()
	fixture.failStop = false
	fixture.failConfirm = true
	fixture.mu.Unlock()
	if err := m.ResetBot(ctx, "bot-one"); err == nil {
		t.Fatal("reported reset success when Beam failed to confirm the stop")
	}
	beforeRetry, err = q.GetBot(ctx, "bot-one")
	if err != nil || beforeRetry.RunnerSandboxID != bot.RunnerSandboxID {
		t.Fatalf("unconfirmed reset lost the old sandbox ID: %q %v", beforeRetry.RunnerSandboxID, err)
	}
	fixture.mu.Lock()
	fixture.failConfirm = false
	fixture.mu.Unlock()
	if err := m.ResetBot(ctx, "bot-one"); err != nil {
		t.Fatal(err)
	}
	bot, err = q.GetBot(ctx, "bot-one")
	if err != nil || bot.RunnerSandboxID != "" {
		t.Fatalf("reset left %q: %v", bot.RunnerSandboxID, err)
	}
	if _, err := env.Exec(ctx, "printf never-replay", nil); err == nil {
		t.Fatal("continued a command on the expired instance")
	}
	replacement, err := h.Env(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := replacement.Exec(ctx, "printf new-operation", nil); err != nil {
		t.Fatal(err)
	}
	if exists, err := replacement.Exists(ctx, "binary"); err != nil || exists {
		t.Fatalf("new instance retained old workspace: exists=%t err=%v", exists, err)
	}

	t.Run("recovers from an explicitly expired container", func(t *testing.T) {
		old, err := q.GetBot(ctx, "bot-one")
		if err != nil || old.RunnerSandboxID == "" {
			t.Fatalf("missing binding: %v", err)
		}
		fixture.mu.Lock()
		delete(fixture.pods, old.RunnerSandboxID)
		fixture.expired[old.RunnerSandboxID] = true
		fixture.mu.Unlock()
		if _, err := replacement.Exec(ctx, "printf never-replay", nil); err == nil {
			t.Fatal("ran in an expired container")
		}
		if _, err := manager().Open(ctx, "bot-one", ""); err != nil {
			t.Fatal(err)
		}
		next, err := q.GetBot(ctx, "bot-one")
		if err != nil || next.RunnerSandboxID == old.RunnerSandboxID || next.RunnerSandboxID == "" {
			t.Fatalf("no fresh binding: %v", err)
		}
	})

	t.Run("an unknown exit blocks even an already-open handle", func(t *testing.T) {
		first, err := m.Open(ctx, "bot-one", "")
		if err != nil {
			t.Fatal(err)
		}
		second, err := m.Open(ctx, "bot-one", "")
		if err != nil {
			t.Fatal(err)
		}
		e, err := first.Env(ctx, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		otherEnv, err := second.Env(ctx, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		fixture.terminalOnce.Store(true)
		defer fixture.terminalOnce.Store(false)
		fixture.loseExit.Store(true)
		_, err = e.Exec(ctx, "printf once", nil)
		fixture.loseExit.Store(false)
		if err == nil || !strings.Contains(err.Error(), "exit in Beam is unconfirmed") {
			t.Fatalf("missing unconfirmed exit: %v", err)
		}
		if _, err := otherEnv.Exec(ctx, "printf never", nil); err == nil {
			t.Fatal("second handle reused the quarantined container")
		}
		row, err := q.GetBot(ctx, "bot-one")
		if err != nil || row.RunnerSandboxID != "" {
			t.Errorf("confirmed stop left the binding %q: %v", row.RunnerSandboxID, err)
		}
		if _, err := manager().Open(ctx, "bot-one", ""); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("confirmed stop preserves a changed binding", func(t *testing.T) {
		h, err := m.Open(ctx, "bot-one", "")
		if err != nil {
			t.Fatal(err)
		}
		e, err := h.Env(ctx, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		const replacementID = "new-binding"
		fixture.mu.Lock()
		fixture.onStop = func(string) {
			_, err := q.SetBotRunnerSandboxID(ctx, sqlc.SetBotRunnerSandboxIDParams{
				BotID: "bot-one", RunnerID: "beam", SandboxID: replacementID,
			})
			if err != nil {
				t.Error(err)
			}
		}
		fixture.mu.Unlock()
		defer func() {
			fixture.mu.Lock()
			fixture.onStop = nil
			fixture.mu.Unlock()
		}()
		fixture.dropLaunch.Store(true)
		if _, err := e.Exec(ctx, "true", nil); err == nil {
			t.Fatal("unconfirmed command start succeeded")
		}
		row, err := q.GetBot(ctx, "bot-one")
		if err != nil || row.RunnerSandboxID != replacementID {
			t.Fatalf("stop cleared a newer binding: %q %v", row.RunnerSandboxID, err)
		}
	})

	t.Run("a lost start cannot reuse its container after restart", func(t *testing.T) {
		fresh, err := m.Open(ctx, "bot-two", "")
		if err != nil {
			t.Fatal(err)
		}
		e, err := fresh.Env(ctx, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		old, err := q.GetBot(ctx, "bot-two")
		if err != nil {
			t.Fatal(err)
		}
		fixture.mu.Lock()
		fixture.failStop = true
		oldRoot := fixture.pods[old.RunnerSandboxID]
		fixture.mu.Unlock()
		fixture.dropLaunch.Store(true)
		if _, err := e.Exec(ctx, "printf x >> attempts", nil); err == nil ||
			!strings.Contains(err.Error(), "unconfirmed") || strings.Contains(err.Error(), "beam-review-env-marker") {
			t.Fatalf("missing uncertain result: %v", err)
		}
		if _, err := manager().Open(ctx, "bot-two", ""); err == nil {
			t.Fatal("reused a container whose stop was not confirmed")
		}
		if _, err := e.Exec(ctx, "printf replay >> attempts", nil); err == nil {
			t.Fatal("old execution environment remained usable")
		}
		fixture.mu.Lock()
		fixture.failStop = false
		fixture.mu.Unlock()
		if _, err := manager().Open(ctx, "bot-two", ""); err != nil {
			t.Fatal(err)
		}
		after, err := q.GetBot(ctx, "bot-two")
		if err != nil || after.RunnerSandboxID == old.RunnerSandboxID || after.RunnerSandboxID == "" {
			t.Fatalf("did not replace quarantined binding: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(oldRoot, "workspace", "attempts"))
		if err != nil || string(data) != "x" {
			t.Fatalf("command was lost or replayed: %q %v", data, err)
		}
	})

}
