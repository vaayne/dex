package engine

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

var (
	errAgyTransport  = errors.New("agy ACP connection ended")
	errAgyPermission = errors.New("agy requested permission that Dex cannot grant")
	errAgyDeadline   = errors.New("local agy deadline exceeded")
)

// AgyBinding is local to a specific host, OS user, home, and project path.
// Dex never exposes the CLI session ID in the transcript or API.
type AgyBinding struct {
	HostKey, Cwd, ExternalID string
	CreationStarted          bool
	ProcessGroup             int
}

func (a *Bots) PinAgy(ctx context.Context, cwd string) (AgyBinding, error) {
	var pin AgyBinding
	if !filepath.IsAbs(cwd) {
		return pin, agyPinError("an absolute local project directory is required")
	}
	path, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return pin, agyPinError("the local project directory is unavailable")
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return pin, agyPinError("the local project directory is unavailable")
	}
	key, err := a.agyHostKey(ctx)
	if err != nil {
		return pin, err
	}
	return AgyBinding{HostKey: key, Cwd: path}, nil
}

func agyPinError(detail string) error { return errors.Join(ErrInvalidInput, errors.New(detail)) }

func (a *Bots) agyHostKey(ctx context.Context) (string, error) {
	var id string
	switch runtime.GOOS {
	case "linux":
		if raw, err := os.ReadFile("/etc/machine-id"); err == nil {
			id = strings.TrimSpace(string(raw))
		}
	case "darwin":
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
		cmd.Env = []string{}
		if raw, err := cmd.Output(); err == nil {
			for line := range strings.SplitSeq(string(raw), "\n") {
				if key, value, ok := strings.Cut(strings.TrimSpace(line), " = "); ok && key == `"IOPlatformUUID"` {
					id = strings.Trim(value, `"`)
					break
				}
			}
		}
	}
	home, err := filepath.EvalSymlinks(a.config.Home)
	if id == "" || err != nil || !filepath.IsAbs(home) {
		return "", agyPinError("cannot identify this local agy host and home")
	}
	sum := sha256.Sum256([]byte(runtime.GOOS + "\x00" + id + "\x00" + strconv.Itoa(os.Getuid()) + "\x00" + home))
	return hex.EncodeToString(sum[:]), nil
}

// PromptAgy runs exactly one prompt per process. A later process must load the
// retained ID. The caller claims the prompt before entry, and claims creation
// immediately before session/new. Confirmation commits before the first prompt.
// The process group receipt prevents two live CLI processes after a Dex crash.
func (a *Bots) PromptAgy(ctx context.Context, binding AgyBinding, text string, setGroup func(context.Context, int, int) error, claimCreation func(context.Context) error, confirmCreation func(context.Context, string) error) (answer, failure string) {
	if binding.ExternalID == "" && binding.CreationStarted {
		return "", "agy session creation was not confirmed. Create a new child explicitly."
	}
	pin, err := a.PinAgy(ctx, binding.Cwd)
	if err != nil || pin.Cwd != binding.Cwd || pin.HostKey != binding.HostKey {
		return "", "The original local agy host, home, or project directory is unavailable."
	}
	if old := binding.ProcessGroup; old != 0 {
		if agyGroupExists(old) {
			return "", "The previous agy process has not exited. Check the project and the original process before sending a new message."
		}
		if err := setGroup(ctx, old, 0); err != nil {
			return "", "Could not clear the previous agy process record."
		}
	}
	// Reuse the host login PATH already captured by the engine. No other
	// login environment or bot settings belong in the ACP process.
	base, _, _ := a.env.snapshot()
	program, path := agyProgram(base["PATH"], binding.Cwd)
	if program == "" && base["PATH"] != a.config.BaseEnv["PATH"] {
		program, path = agyProgram(a.config.BaseEnv["PATH"], binding.Cwd)
	}
	if program == "" {
		return "", "agy is not available on the Dex host PATH."
	}
	ctx, cancel := context.WithTimeoutCause(ctx, cmp.Or(a.config.AgyTimeout, 30*time.Minute), errAgyDeadline)
	defer cancel()
	// Do not capture CLI logs, stderr, or the environment used by Dex tools.
	cmd := exec.CommandContext(ctx, program, "acp", "--disable-telemetry", "--cli_log_file", os.DevNull) //nolint:gosec // Only an absolute agy executable on the host PATH.
	cmd.Dir = binding.Cwd
	cmd.Env = []string{"HOME=" + a.config.Home, "PATH=" + path}
	for _, key := range []string{"TMPDIR", "USER", "LOGNAME", "LANG"} {
		if value := a.config.BaseEnv[key]; value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return "", "Could not start local agy."
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", "Could not start local agy."
	}
	defer stdout.Close()
	cmd.Cancel = sync.OnceValue(func() error {
		// Close our pipes even if a descendant still holds the other ends.
		_ = stdin.Close()
		_ = stdout.Close()
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	})
	if err := cmd.Start(); err != nil {
		return "", "Could not start local agy."
	}
	group := cmd.Process.Pid
	confirmed := false
	defer func() {
		var drained chan struct{}
		if confirmed && ctx.Err() == nil {
			_ = stdin.Close()
			drained = make(chan struct{})
			go func() {
				defer close(drained)
				_, _ = io.Copy(io.Discard, stdout)
			}()
			// Give agy time to save its session on EOF. Keep the leader
			// unreaped until group cleanup so its PID cannot be reused.
			grace := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
			case <-grace.C:
			}
			grace.Stop()
		}
		_ = cmd.Cancel()
		if drained != nil {
			<-drained
		}
		_ = cmd.Wait()
		if !agyGroupExists(group) {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = setGroup(cleanup, group, 0)
		}
	}()
	// A crash before this commit leaves no process that saw an ACP request.
	if err := setGroup(ctx, 0, group); err != nil {
		return "", "Could not save the local agy process record. No prompt was sent."
	}
	p := agyRPC{out: stdin, in: bufio.NewScanner(stdout), cancel: cancel}
	p.in.Buffer(nil, 1<<20)
	var hello struct {
		Version int `json:"protocolVersion"`
		Caps    struct {
			Load bool `json:"loadSession"`
		} `json:"agentCapabilities"`
	}
	if err := p.call(1, "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}}, &hello, nil); err != nil || hello.Version != 1 || !hello.Caps.Load {
		return "", agySetupFailure(err, "agy did not initialize with ACP v1 and session loading. Check the CLI and its login.")
	}
	params := map[string]any{"cwd": binding.Cwd, "mcpServers": []any{}}
	id := binding.ExternalID
	if id == "" {
		if err := claimCreation(ctx); err != nil {
			return "", "Could not reserve the original agy session."
		}
		var created struct {
			ID string `json:"sessionId"`
		}
		if err := p.call(2, "session/new", params, &created, nil); err != nil || created.ID == "" || len(created.ID) > 4096 {
			return "", agySetupFailure(err, "agy session creation was not confirmed. Check the CLI and its login before creating a new child.")
		}
		if err := confirmCreation(ctx, created.ID); err != nil {
			return "", "Could not save the original agy session. No prompt was sent."
		}
		id = created.ID
	} else {
		params["sessionId"] = id
		if err := p.call(2, "session/load", params, &struct{}{}, nil); err != nil {
			return "", agySetupFailure(err, "agy could not load the original session. Check the CLI and its login. No replacement was created.")
		}
	}
	if ctx.Err() != nil {
		return "", "The agy request ended before Dex sent a prompt."
	}
	var visible strings.Builder
	var stop struct {
		Reason string `json:"stopReason"`
	}
	prompt := map[string]any{"sessionId": id, "prompt": []map[string]string{{"type": "text", "text": text}}}
	err = p.call(3, "session/prompt", prompt, &stop, func(update jsontext.Value) {
		var notice struct {
			ID     string `json:"sessionId"`
			Update struct {
				Kind    string `json:"sessionUpdate"`
				Content struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"update"`
		}
		if json.Unmarshal(update, &notice) == nil && notice.ID == id && notice.Update.Kind == "agent_message_chunk" && notice.Update.Content.Type == "text" {
			visible.WriteString(notice.Update.Content.Text[:min(len(notice.Update.Content.Text), (256<<10)+1-visible.Len())])
		}
	})
	if err != nil {
		if errors.Is(err, errAgyTransport) && errors.Is(context.Cause(ctx), errAgyDeadline) {
			return "", "agy reached the local time limit. The prompt outcome is unknown. Check the project before sending a new message."
		}
		return "", agySetupFailure(err, AgyUnknownOutcome)
	}
	if stop.Reason != "end_turn" {
		return "", "agy ended without confirming a complete answer. Check the project before sending a new message."
	}
	answer = visible.String()
	if len(answer) > 256<<10 {
		answer = strings.ToValidUTF8(answer[:256<<10], "") + "\n[agy answer cut at 256 KiB.]"
	}
	if !utf8.ValidString(answer) {
		return "", "agy did not return valid text."
	}
	confirmed = true
	return answer, ""
}

func agyGroupExists(group int) bool {
	// Never kill a saved PID. It may belong to another process after restart.
	return !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH)
}

func agyProgram(path, cwd string) (program, cleanPath string) {
	var dirs []string
	for _, dir := range filepath.SplitList(path) {
		if !filepath.IsAbs(dir) {
			continue
		}
		dir = filepath.Clean(dir)
		if resolved, _ := filepath.EvalSymlinks(dir); dir == cwd || resolved == cwd {
			continue
		}
		dirs = append(dirs, dir)
		if program == "" {
			program, _ = exec.LookPath(filepath.Join(dir, "agy"))
		}
	}
	return program, strings.Join(dirs, string(os.PathListSeparator))
}

func agySetupFailure(err error, fallback string) string {
	if errors.Is(err, errAgyPermission) {
		return "agy requested permission. Dex denied it because this session cannot ask the owner for approval."
	}
	return fallback
}

type agyRPC struct {
	in     *bufio.Scanner
	out    io.Writer
	cancel context.CancelFunc
}

func (p agyRPC) write(packet map[string]any) error {
	packet["jsonrpc"] = "2.0"
	data, err := json.Marshal(packet)
	if err != nil {
		return errAgyTransport
	}
	if _, err := p.out.Write(append(data, '\n')); err != nil {
		return errAgyTransport
	}
	return nil
}

func (p agyRPC) call(id int, method string, params map[string]any, result any, update func(jsontext.Value)) error {
	if err := p.write(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	var denied *time.Timer
	defer func() {
		if denied != nil {
			denied.Stop()
		}
	}()
	for p.in.Scan() {
		var packet struct {
			Version string         `json:"jsonrpc"`
			ID      jsontext.Value `json:"id"`
			Method  string         `json:"method"`
			Params  jsontext.Value `json:"params"`
			Result  jsontext.Value `json:"result"`
			Error   jsontext.Value `json:"error"`
		}
		if json.Unmarshal(p.in.Bytes(), &packet) != nil || packet.Version != "2.0" {
			return errAgyTransport
		}
		if packet.Method == "" {
			if denied != nil {
				return errAgyPermission
			}
			if string(packet.ID) != strconv.Itoa(id) || len(packet.Error) != 0 || packet.Result.Kind() != '{' || json.Unmarshal(packet.Result, result) != nil {
				return errAgyTransport
			}
			return nil
		}
		if len(packet.ID) == 0 {
			if denied == nil && update != nil && packet.Method == "session/update" {
				update(packet.Params)
			}
			continue
		}
		if len(packet.ID) > 256 || (packet.ID.Kind() != '"' && packet.ID.Kind() != '0') {
			return errAgyTransport
		}
		if packet.Method == "session/request_permission" {
			if err := p.write(map[string]any{"id": packet.ID, "result": map[string]any{"outcome": map[string]string{"outcome": "cancelled"}}}); err != nil {
				return errAgyPermission
			}
			if denied == nil {
				// Give agy time to read the denial without waiting for user input.
				denied = time.AfterFunc(3*time.Second, p.cancel)
			}
			continue
		}
		if err := p.write(map[string]any{"id": packet.ID, "error": map[string]any{"code": -32601, "message": "Method not supported"}}); err != nil {
			return err
		}
	}
	if denied != nil {
		return errAgyPermission
	}
	return errAgyTransport
}
