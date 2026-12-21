package engine

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"net/url"
	"regexp"
	"sync"
	"time"

	"github.com/recally-io/dex/internal/dexoar"
	"github.com/recally-io/dex/internal/runner"
)

// OARRuntime describes one CLI runtime on the selected Runner.
type OARRuntime struct {
	ID, Installation, Version, Command, Status string
}

// OAREvent contains a browser action or a handoff to the Runner's terminal.
type OAREvent struct {
	Kind, URL, Code string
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
		rt := OARRuntime{ID: row.RuntimeID, Installation: "unknown", Status: "unknown"}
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

// SetupOAR runs runtime install or sign-in through dex-oar on the selected Runner.
func (c *Catalog) SetupOAR(ctx context.Context, runnerID, action, runtimeID, line string, emit func(OAREvent) error) error {
	switch {
	case !validOARRuntimeID(runtimeID):
		return errors.Join(ErrInvalidInput, errors.New("choose one OAR runtime"))
	case action != "install" && action != "login":
		return errors.Join(ErrInvalidInput, errors.New("choose install or sign in"))
	case line != "" && (action != "install" || runtimeID != "opencode" || (line != "v1" && line != "v2")):
		return errors.Join(ErrInvalidInput, errors.New("choose a valid OpenCode release line"))
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	remote := runnerID != "" && runnerID != runner.LocalID
	api, err := c.dexOARAPI(ctx, runnerID)
	if err != nil {
		return dexOARUserError(err, remote)
	}
	if action == "install" {
		report, err := api.Install(ctx, dexoar.InstallParams{
			RuntimeID: runtimeID, Line: line, TimeoutMS: (10 * time.Minute).Milliseconds(),
		})
		if err != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if ok, userErr := dexOARSetupError(err, remote); ok {
				return userErr
			}
			return &privateError{message: "OAR could not install this runtime", cause: err}
		}
		switch report.Result.Kind {
		case "installed", "already_installed":
			return nil
		case "unsupported":
			return emit(OAREvent{Kind: "manual"})
		default:
			return errors.New("OAR could not install this runtime")
		}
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
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if ok, userErr := dexOARSetupError(err, remote); ok {
			return userErr
		}
		return &privateError{message: "OAR could not complete sign-in", cause: err}
	}
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	switch report.Result.Kind {
	case "logged_in":
		return nil
	case "manual", "unsupported":
		return emit(OAREvent{Kind: "manual"})
	default:
		return errors.New("OAR could not complete sign-in")
	}
}
