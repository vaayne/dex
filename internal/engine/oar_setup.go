package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner"
)

// OARActionError carries only a public action and a validated outcome.
type OARActionError struct{ Message string }

func (e *OARActionError) Error() string { return e.Message }

// OARRuntime describes one CLI runtime on the selected Runner.
type OARRuntime struct {
	ID, Installation, Version, Command, Status, Source, Target string
	Actions                                                    []string
}

// OAREvent contains a browser action or a handoff to the Runner's terminal.
type OAREvent struct {
	Kind, URL, Code, Message string
}

var oarRuntimeID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
var oarDeviceCode = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 -]{0,63}$`)

func validOARRuntimeID(id string) bool { return id != "all" && oarRuntimeID.MatchString(id) }

func validOARAuthURL(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil
}

// OARRuntimes probes installation and best-effort login status on the selected Runner.
func (c *Catalog) OARRuntimes(ctx context.Context, runnerID string) ([]OARRuntime, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	remote := runnerID != "" && runnerID != runner.LocalID
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return nil, dexOARUserError(err, remote)
	}
	installs, err := api.Installation(ctx, "", 15*time.Second)
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, dexOARUserError(err, remote)
	}
	if len(installs) == 0 {
		return nil, errors.New("OAR could not list runtime installations")
	}
	accounts := make(map[string]string)
	accountCtx, accountCancel := context.WithTimeout(ctx, 10*time.Second)
	defer accountCancel()
	if statuses, err := api.AccountStatus(accountCtx, "", 10*time.Second); err == nil {
		for _, row := range statuses {
			if row.Error == "" && row.Status != nil && (row.Status.Kind == "logged_in" || row.Status.Kind == "logged_out") {
				accounts[row.RuntimeID] = row.Status.Kind
			}
		}
	}
	runtimes := make([]OARRuntime, 0, len(installs))
	for _, row := range installs {
		if !validOARRuntimeID(row.RuntimeID) {
			continue
		}
		rt := OARRuntime{ID: row.RuntimeID, Actions: row.Actions, Source: row.Source, Installation: "unknown", Status: "unknown"}
		if row.Target != "" {
			rt.Target = oarTargetPrefix(runnerID, row.RuntimeID) + row.Target
		}
		if row.Installation != nil {
			switch row.Installation.Kind {
			case "available", "not_found", "unsupported":
				rt.Installation = row.Installation.Kind
				rt.Version = cmp.Or(row.Installation.Version, row.Installation.InstalledVersion)
				rt.Command = row.Installation.Command
			}
		}
		if status := accounts[row.RuntimeID]; status != "" && rt.Installation == "available" {
			rt.Status = status
		}
		runtimes = append(runtimes, rt)
	}
	if ctx.Err() != nil {
		return nil, context.Cause(ctx)
	}
	return runtimes, nil
}

var oarTargetDigest = regexp.MustCompile("^[0-9a-f]{64}$")

func oarTargetPrefix(runnerID, runtimeID string) string {
	return cmp.Or(runnerID, runner.LocalID) + "/" + runtimeID + "/"
}

// SetupOAR runs one runtime action through dex-oar on the selected Runner.
func (c *Catalog) SetupOAR(ctx context.Context, runnerID, action, runtimeID, line, target string, emit func(OAREvent) error) error {
	switch {
	case !validOARRuntimeID(runtimeID):
		return errors.Join(ErrInvalidInput, errors.New("choose one OAR runtime"))
	case !slices.Contains([]string{"install", "login", "logout", "check", "upgrade", "uninstall"}, action) || (action == "uninstall" || action == "upgrade") != (target != ""):
		return errors.Join(ErrInvalidInput, errors.New("choose a runtime action and target"))
	case line != "" && (action != "install" || runtimeID != "opencode" || (line != "v1" && line != "v2")):
		return errors.Join(ErrInvalidInput, errors.New("choose a valid OpenCode release line"))
	}
	if target != "" {
		digest, ok := strings.CutPrefix(target, oarTargetPrefix(runnerID, runtimeID))
		if !ok || !oarTargetDigest.MatchString(digest) {
			return errors.Join(ErrInvalidInput, errors.New("check the Runner and confirm this runtime again"))
		}
		target = digest
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	remote := runnerID != "" && runnerID != runner.LocalID
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return dexOARUserError(err, remote)
	}
	setupErr := func(err error, fallback string) error {
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if ok, userErr := dexOARSetupError(err, remote); ok {
			return userErr
		}
		return &privateError{message: fallback, cause: err}
	}
	if action != "login" {
		var mu sync.Mutex
		var finished bool
		var streamErr error
		report, err := api.Manage(ctx, action, dexoar.InstallParams{RuntimeID: runtimeID, Line: line, Target: target, TimeoutMS: (10 * time.Minute).Milliseconds()}, func(ev dexoar.SessionEvent) {
			var step struct {
				Kind  string `json:"kind"`
				Index int    `json:"stageIndex"`
				Count int    `json:"totalStages"`
				Phase string `json:"phase"`
			}
			if json.Unmarshal(ev.Event, &step) != nil || step.Kind != "install_progress" || !slices.Contains([]string{"started", "progress", "completed", "failed"}, step.Phase) {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if !finished && streamErr == nil {
				streamErr = emit(OAREvent{Kind: "progress", Message: fmt.Sprintf("Stage %d of %d · %s", step.Index+1, step.Count, step.Phase)})
			}
		})
		mu.Lock()
		finished = true
		mu.Unlock()
		if streamErr != nil {
			return streamErr
		}
		if err != nil {
			return setupErr(err, "OAR could not complete "+action)
		}
		r := report.Result
		switch r.Kind {
		case "installed", "already_installed", "logged_out", "uninstalled":
			return nil
		case "ok", "current", "upgraded":
			message := "Up to date"
			if r.Kind == "upgraded" {
				message = "Upgraded"
			} else if r.UpdateAvailable {
				message = "Update available"
			}
			if r.Latest != "" {
				message += " · " + r.Latest
			}
			return emit(OAREvent{Kind: "result", Message: message})
		case "unsupported":
			if action == "install" {
				return emit(OAREvent{Kind: "manual"})
			}
		case "busy":
			return &OARActionError{Message: "Runtime in use. Finish active sessions or setup and retry."}
		}
		message := "Could not complete " + action + ". Refresh the Runner and retry."
		if slices.Contains([]string{"failed", "unsupported", "unchanged", "unavailable"}, r.Kind) {
			message = action + " · " + r.Kind
			if validOARRuntimeID(r.Reason) {
				message += " · " + r.Reason
			}
		}
		return &OARActionError{Message: message}
	}

	loginCtx, loginCancel := context.WithCancel(ctx)
	defer loginCancel()
	var emitMu sync.Mutex
	var emitErr error
	report, err := api.Login(loginCtx, dexoar.LoginParams{
		RuntimeID: runtimeID, OpenBrowser: false, TimeoutMS: (10 * time.Minute).Milliseconds(),
	}, func(ev dexoar.SessionEvent) {
		emitMu.Lock()
		defer emitMu.Unlock()
		if emitErr != nil {
			return
		}
		var wrapper struct {
			Kind  string `json:"kind"`
			Event struct {
				Kind string `json:"kind"`
				URL  string `json:"url"`
				URI  string `json:"verificationUri"`
				Code string `json:"userCode"`
			} `json:"event"`
		}
		if json.Unmarshal(ev.Event, &wrapper) != nil || wrapper.Kind != "login_event" {
			return
		}
		switch event := wrapper.Event; {
		case event.Kind == "auth_url" && validOARAuthURL(event.URL):
			emitErr = emit(OAREvent{Kind: "auth_url", URL: event.URL})
		case event.Kind == "device_code" && validOARAuthURL(event.URI) && oarDeviceCode.MatchString(event.Code):
			emitErr = emit(OAREvent{Kind: "device_code", URL: event.URI, Code: event.Code})
		}
		if emitErr != nil {
			loginCancel()
		}
	})
	emitMu.Lock()
	cbErr := emitErr
	emitMu.Unlock()
	if cbErr != nil {
		return cbErr
	}
	if err != nil {
		return setupErr(err, "OAR could not complete sign-in")
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	switch report.Result.Kind {
	case "busy":
		return &OARActionError{Message: "Runtime in use. Finish active sessions or setup and retry."}
	case "logged_in":
		return nil
	case "manual", "unsupported":
		return emit(OAREvent{Kind: "manual"})
	default:
		return errors.New("OAR could not complete sign-in")
	}
}
