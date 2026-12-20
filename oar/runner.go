package oar

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Runtime describes a detected Go OAR provider executable.
type Runtime struct {
	ID                  string               `json:"id"`
	Command             string               `json:"command"`
	Version             string               `json:"version,omitempty"`
	Capabilities        []string             `json:"capabilities"`
	SessionCapabilities *SessionCapabilities `json:"sessionCapabilities,omitempty"`
	Available           bool                 `json:"available"`
}

var ErrNotFound = errors.New("oar: executable not found")

// Detect probes the fixed native executables used by Codex and Agy.
func Detect(ctx context.Context) ([]Runtime, error) {
	out := make([]Runtime, 0, 2)
	for _, spec := range []struct{ id, command string }{{"codex", "codex"}, {"agy", "agy"}} {
		path, err := exec.LookPath(spec.command)
		if err != nil {
			out = append(out, Runtime{ID: spec.id, Command: spec.command, Available: false})
			continue
		}
		version := probeVersion(ctx, path)
		var sessionCaps SessionCapabilities
		if spec.id == "codex" {
			sessionCaps = NewCodexAdaptor().SessionCapabilities()
		} else {
			sessionCaps = NewAgyAdaptor().SessionCapabilities()
		}
		out = append(out, Runtime{ID: spec.id, Command: path, Version: version, Available: true,
			Capabilities: []string{"record", "command", "event", "response", "session.start", "session.resume", "session.cancel", "transcript"}, SessionCapabilities: &sessionCaps})
	}
	return out, nil
}

func probeVersion(ctx context.Context, path string) string {
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	b, err := exec.CommandContext(c, path, "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// CommandSpec starts one provider process. Arguments and cwd are passed verbatim.
type CommandSpec struct {
	Runtime string
	Command string
	Args    []string
	CWD     string
	Env     []string
}

// Process exposes stdout and stderr while preserving the provider exit status.
type Process struct {
	Cmd    *exec.Cmd
	Stdout io.ReadCloser
	Stderr io.ReadCloser
}

func fixedProviderCommand(runtime, command string) (string, error) {
	if runtime != "codex" && runtime != "agy" {
		return "", errors.New("oar: runtime must be codex or agy")
	}
	fixed, err := exec.LookPath(runtime)
	if err != nil {
		return "", fmt.Errorf("oar: %s executable unavailable: %w", runtime, ErrNotFound)
	}
	if command == "" {
		command = fixed
	}
	if filepath.Clean(command) != filepath.Clean(fixed) {
		return "", errors.New("oar: command does not match detected provider executable")
	}
	return fixed, nil
}

func validateArgs(args []string) error {
	for _, arg := range args {
		if strings.IndexByte(arg, 0) >= 0 {
			return errors.New("oar: argument contains NUL byte")
		}
	}
	return nil
}

func StartProcess(ctx context.Context, spec CommandSpec) (*Process, error) {
	fixedPath, err := fixedProviderCommand(spec.Runtime, spec.Command)
	if err != nil {
		return nil, err
	}
	if err := validateArgs(spec.Args); err != nil {
		return nil, err
	}
	// fixedPath is restricted to the LookPath result for codex or agy above.
	cmd := exec.CommandContext(ctx, fixedPath) // #nosec G204 -- executable is fixed and validated above
	cmd.Args = append([]string{fixedPath}, spec.Args...)
	if spec.CWD != "" {
		cmd.Dir = filepath.Clean(spec.CWD)
	}
	if spec.Env != nil {
		cmd.Env = spec.Env
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &Process{Cmd: cmd, Stdout: stdout, Stderr: stderr}, nil
}

func (p *Process) Wait() (int, error) {
	err := p.Cmd.Wait()
	if err == nil {
		return 0, nil
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode(), err
	}
	return -1, err
}

// Relay converts provider JSONL into OAR records and writes a durable voyage.
func Relay(ctx context.Context, runtime, cwd, sessionID string, in io.Reader, out io.Writer) error {
	h := Header{Runtime: runtime, CWD: cwd, SessionID: sessionID, StartedAt: time.Now().UnixMilli(), Recorder: "dex-go-oar"}
	b, err := HeaderLine(h)
	if err != nil {
		return err
	}
	if err = WriteLine(out, b); err != nil {
		return err
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 4096), 16<<20)
	s := Start(sessionID)
	var seq int64
	for sc.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		r, err := parseProviderLine(sc.Bytes(), runtime+".event")
		if err != nil {
			return err
		}
		seq++
		r.Seq = seq
		r.SessionID = sessionID
		r.ReceivedAt = time.Now().UnixMilli()
		s.records = append(s.records, r)
		b, err := RecordLine(r)
		if err != nil {
			return err
		}
		if err = WriteLine(out, b); err != nil {
			return err
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	b, err = EndLine(time.Now().UnixMilli(), "completed")
	if err != nil {
		return err
	}
	return WriteLine(out, b)
}

func ExitStatus(err error) string {
	if err == nil {
		return "success"
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return "exit_" + strconv.Itoa(ee.ExitCode())
	}
	return fmt.Sprintf("error_%s", strings.ReplaceAll(err.Error(), " ", "_"))
}
