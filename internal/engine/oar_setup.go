package engine

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"io"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// OARRuntime describes one CLI runtime on the selected Runner.
type OARRuntime struct {
	ID, Installation, Version, Command, Status string
}

// OAREvent contains a browser action or a handoff to the Runner's terminal.
type OAREvent struct {
	Kind, URL, Code string
}

// ErrOARNotFound means the Runner could not resolve the fixed OAR command.
var ErrOARNotFound = errors.New("OAR executable not found on the selected Runner")

var oarRuntimeID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var oarDeviceCode = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 -]{0,63}$`)

func validOARRuntimeID(id string) bool { return id != "all" && oarRuntimeID.MatchString(id) }

type oarSetupReport struct {
	ID           string `json:"runtimeId"`
	Error        string `json:"error"`
	Unsupported  string `json:"unsupported"`
	Installation struct {
		Kind             string `json:"kind"`
		Command          string `json:"command"`
		Version          string `json:"version"`
		InstalledVersion string `json:"installedVersion"`
	} `json:"installation"`
	Status struct {
		Kind string `json:"kind"`
	} `json:"status"`
	Install struct {
		Kind string `json:"kind"`
	} `json:"install"`
	Result struct {
		Kind string `json:"kind"`
	} `json:"result"`
}

// OARRuntimes probes installation and best-effort login status on the selected Runner.
func (c *Catalog) OARRuntimes(ctx context.Context, runnerID string) ([]OARRuntime, error) {
	runtimes := make([]OARRuntime, 0)
	settings := ProviderSettings{API: "oar", Command: "oar", RunnerID: runnerID}
	err := c.withCLIProbe(ctx, settings, "runtime discovery", func(ctx context.Context, b CLIBinding) error {
		var installs []oarSetupReport
		exit, err := readOARSetupReport(ctx, b, &installs, "installation", "--json")
		if err != nil {
			return err
		}
		// OAR exits 1 when an individual runtime's probe throws.
		if len(installs) == 0 || (exit != 0 && exit != 1) {
			return errors.New("OAR could not list runtime installations")
		}

		accounts := make(map[string]string)
		accountCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var statuses []oarSetupReport
		exit, err = readOARSetupReport(accountCtx, b, &statuses, "account", "status", "--json")
		if err == nil && (exit == 0 || exit == 1) {
			for _, row := range statuses {
				if row.Error == "" && (row.Status.Kind == "logged_in" || row.Status.Kind == "logged_out") {
					accounts[row.ID] = row.Status.Kind
				}
			}
		}
		for _, row := range installs {
			if !validOARRuntimeID(row.ID) {
				continue
			}
			runtime := OARRuntime{ID: row.ID, Installation: "unknown", Status: "unknown"}
			switch inst := row.Installation; inst.Kind {
			case "available", "not_found", "unsupported":
				runtime.Installation = inst.Kind
				runtime.Version = cmp.Or(inst.Version, inst.InstalledVersion)
				runtime.Command = inst.Command
			}
			if status := accounts[row.ID]; status != "" && runtime.Installation == "available" {
				runtime.Status = status
			}
			runtimes = append(runtimes, runtime)
		}
		return nil
	})
	if errors.Is(err, exec.ErrNotFound) {
		err = ErrOARNotFound
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return runtimes, err
}

// SetupOAR invokes the fixed OAR executable on the selected Runner.
func (c *Catalog) SetupOAR(ctx context.Context, runnerID, action, runtimeID, line string, emit func(OAREvent) error) error {
	switch {
	case (runtimeID != "codex" && runtimeID != "antigravity") || !validOARRuntimeID(runtimeID):
		return errors.Join(ErrInvalidInput, errors.New("only the Codex and Antigravity CLI runtimes are supported"))
	case action != "install" && action != "login":
		return errors.Join(ErrInvalidInput, errors.New("choose install or sign in"))
	case line != "":
		return errors.Join(ErrInvalidInput, errors.New("the selected runtime has no selectable release line"))
	}

	settings := ProviderSettings{API: "oar", Command: "oar", RunnerID: runnerID}
	err := c.withCLICommand(ctx, settings, action, 10*time.Minute, func(ctx context.Context, b CLIBinding) error {
		if action == "login" {
			return oarSetupLogin(ctx, b, runtimeID, emit)
		}
		args := []string{"install", runtimeID}
		if line != "" {
			args = append(args, "--line", line)
		}
		var report oarSetupReport
		exit, err := readOARSetupReport(ctx, b, &report, append(args, "--json")...)
		if err != nil {
			return err
		}
		if report.ID != runtimeID || report.Error != "" {
			return errors.New("OAR could not install this runtime")
		}
		if report.Unsupported != "" || report.Install.Kind == "unsupported" {
			return emit(OAREvent{Kind: "manual"})
		}
		if exit != 0 || (report.Install.Kind != "installed" && report.Install.Kind != "already_installed") {
			return errors.New("OAR could not install this runtime")
		}
		return nil
	})
	if errors.Is(err, exec.ErrNotFound) {
		err = ErrOARNotFound
	}
	return err
}

func startOARSetup(ctx context.Context, b CLIBinding, args []string) (cliProcess, error) {
	proc, err := b.start(ctx, args)
	if err != nil {
		if ctx.Err() != nil {
			return cliProcess{}, context.Cause(ctx)
		}
		if errors.Is(err, exec.ErrNotFound) || (b.remote != nil && strings.Contains(err.Error(), "cannot find the CLI executable")) {
			return cliProcess{}, ErrOARNotFound
		}
		return cliProcess{}, &privateError{message: "Could not start OAR on the selected Runner", cause: err}
	}
	return proc, nil
}

func readOARSetupReport(ctx context.Context, b CLIBinding, report any, args ...string) (int, error) {
	proc, err := startOARSetup(ctx, b, args)
	if err != nil {
		return 0, err
	}
	const limit = 4 << 20
	raw, readErr := io.ReadAll(io.LimitReader(proc.stdout, limit+1))
	complete := readErr == nil && len(raw) <= limit
	result := proc.stop(complete)
	if ctx.Err() != nil {
		return 0, context.Cause(ctx)
	}
	if !complete || !result.GroupGone {
		return 0, errors.New("could not read the OAR report")
	}
	if err := json.Unmarshal(raw, report); err != nil {
		return 0, errors.New("OAR returned an invalid report")
	}
	return result.ExitCode, nil
}

func oarSetupLogin(ctx context.Context, b CLIBinding, runtimeID string, emit func(OAREvent) error) error {
	proc, err := startOARSetup(ctx, b, []string{"account", "login", runtimeID, "--json"})
	if err != nil {
		return err
	}
	stopped := false
	defer func() {
		if !stopped {
			proc.stop(false)
		}
	}()
	scanner := bufio.NewScanner(proc.stdout)
	var report *oarSetupReport
	for scanner.Scan() {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		var message struct {
			Event struct {
				Kind string `json:"kind"`
				URL  string `json:"url"`
				URI  string `json:"verificationUri"`
				Code string `json:"userCode"`
			} `json:"event"`
			Prompt *struct{}       `json:"prompt"`
			Result *oarSetupReport `json:"result"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &message); err != nil {
			return errors.New("OAR returned an invalid sign-in event")
		}
		if message.Prompt != nil {
			result := proc.stop(false)
			stopped = true
			if !result.GroupGone {
				return errors.New("could not stop OAR sign-in on the selected Runner")
			}
			return emit(OAREvent{Kind: "manual"})
		}
		if message.Result != nil {
			report = message.Result
		}
		event := message.Event
		switch {
		case event.Kind == "auth_url" && validOARAuthURL(event.URL):
			err = emit(OAREvent{Kind: "auth_url", URL: event.URL})
		case event.Kind == "device_code" && validOARAuthURL(event.URI) && oarDeviceCode.MatchString(event.Code):
			err = emit(OAREvent{Kind: "device_code", URL: event.URI, Code: event.Code})
		}
		if err != nil {
			return err
		}
	}

	complete := scanner.Err() == nil
	result := proc.stop(complete)
	stopped = true
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	if !complete || !result.GroupGone || report == nil || report.ID != runtimeID || report.Error != "" {
		return errors.New("OAR could not complete sign-in")
	}
	if report.Unsupported != "" || report.Result.Kind == "unsupported" {
		return emit(OAREvent{Kind: "manual"})
	}
	if result.ExitCode != 0 || report.Result.Kind != "logged_in" {
		return errors.New("OAR could not complete sign-in")
	}
	return nil
}

func validOARAuthURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil
}
