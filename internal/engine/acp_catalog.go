package engine

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/MichaelKinsy/PiG/ai"
)

// IsACP reports whether the catalog has a local ACP provider with this ID.
func (c *Catalog) IsACP(providerID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	return p != nil && p.settings.API == "acp"
}

// ACPProvider returns a copy of a registered local ACP provider's settings.
func (c *Catalog) ACPProvider(providerID string) (ProviderSettings, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.custom[providerID]
	if p == nil || p.settings.API != "acp" {
		return ProviderSettings{}, false
	}
	settings := p.settings
	settings.Models = slices.Clone(settings.Models)
	return settings, true
}

func acpExecutionPending(context.Context, *ai.Model, ai.TranscriptContext, ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
	return nil, errors.New("ACP execution not wired yet")
}

func fetchACPModels(ctx context.Context, p ProviderSettings) ([]*ai.Model, error) {
	if err := probeACP(ctx, p.Command); err != nil {
		return nil, err
	}
	m := customModel(p, "default")
	m.DisplayName = cmp.Or(p.Name, p.ID) + " CLI"
	return []*ai.Model{m}, nil
}

func probeACP(ctx context.Context, command string) error {
	var path []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(dir) {
			path = append(path, dir)
		}
	}
	program, err := findACPProgram(command, path)
	if err != nil {
		return &privateError{message: "ACP executable not found; install the CLI on the host PATH or set its absolute executable path", cause: err}
	}

	ctx, cancel := context.WithTimeoutCause(ctx, 5*time.Second, errors.New("ACP initialize timed out after 5 seconds; check the CLI and its login on the host"))
	defer cancel()
	args := []string{"acp"}
	if filepath.Base(program) == "agy" {
		args = append(args, "--disable-telemetry", "--cli_log_file", os.DevNull)
	}
	cmd := exec.CommandContext(ctx, program, args...) //nolint:gosec // The Owner specifies a host executable; no shell is used.
	cmd.Env = []string{"PATH=" + strings.Join(path, string(os.PathListSeparator))}
	for _, key := range []string{"HOME", "USER", "LOGNAME", "LANG", "TMPDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Close the reader on timeout even if a child process still holds stdout open.
	// Stop the process group before Wait can reap its leader.
	cmd.Cancel = nil
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return &privateError{message: "cannot open ACP input", cause: err}
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return &privateError{message: "cannot open ACP output", cause: err}
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return &privateError{message: "cannot start the ACP executable; check that it runs on the host", cause: err}
	}
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	stop := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stop()

	err = initializeACP(stdin, stdout)
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

func findACPProgram(command string, path []string) (string, error) {
	if filepath.IsAbs(command) {
		return exec.LookPath(command)
	}
	if command != "" && !strings.ContainsRune(command, filepath.Separator) {
		for _, dir := range path {
			if program, err := exec.LookPath(filepath.Join(dir, command)); err == nil {
				return program, nil
			}
		}
	}
	return "", exec.ErrNotFound
}

func initializeACP(stdin io.Writer, stdout io.Reader) error {
	const request = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}` + "\n"
	const badResponse = "invalid ACP initialize response; check that the CLI supports ACP v1 and can run on the host"
	if _, err := io.WriteString(stdin, request); err != nil {
		return &privateError{message: "cannot send ACP initialize request; check the CLI on the host", cause: err}
	}
	const maxOutput = 1 << 20
	scanner := bufio.NewScanner(io.LimitReader(stdout, maxOutput))
	scanner.Buffer(nil, maxOutput)
	for scanner.Scan() {
		var reply struct {
			JSONRPC string         `json:"jsonrpc"`
			ID      jsontext.Value `json:"id"`
			Method  string         `json:"method"`
			Error   jsontext.Value `json:"error"`
			Result  *struct {
				ProtocolVersion int `json:"protocolVersion"`
				Capabilities    struct {
					LoadSession bool `json:"loadSession"`
				} `json:"agentCapabilities"`
			} `json:"result"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &reply); err != nil {
			return &privateError{message: badResponse, cause: err}
		}
		if reply.JSONRPC != "2.0" {
			return errors.New(badResponse)
		}
		if len(reply.ID) == 0 && reply.Method != "" {
			continue // Notifications do not answer initialize.
		}
		if string(reply.ID) != "1" || reply.Method != "" || len(reply.Error) != 0 || reply.Result == nil {
			return errors.New(badResponse)
		}
		if reply.Result.ProtocolVersion != 1 || !reply.Result.Capabilities.LoadSession {
			return errors.New("the CLI must support ACP v1 with session loading; update or select another CLI")
		}
		return nil
	}
	return &privateError{message: "the CLI did not answer ACP initialize; check the CLI and its login on the host", cause: scanner.Err()}
}
