package dexoar

import (
	"context"
	"time"
	"uuid"
)

// Transport executes JSON-RPC 2.0 calls and manages session event subscriptions
// against a local or remote dex-oar daemon.
type Transport interface {
	Call(ctx context.Context, method string, params, out any) error
	OpenSession(ctx context.Context, params OpenParams, onEvent func(SessionEvent)) (OpenResult, error)
	CloseSession(ctx context.Context, handleID string) error
	Subscribe(handleID string, onEvent func(SessionEvent)) func()
}

// API provides typed access to dex-oar over any Transport.
type API struct {
	t Transport
}

// NewAPI returns a typed API backed by t.
func NewAPI(t Transport) *API {
	return &API{t: t}
}

// Call forwards a raw JSON-RPC 2.0 call to the underlying transport.
func (a *API) Call(ctx context.Context, method string, params, out any) error {
	return a.t.Call(ctx, method, params, out)
}

// Ping verifies daemon health and returns runtime metadata.
func (a *API) Ping(ctx context.Context) (PingResult, error) {
	var res PingResult
	err := a.t.Call(ctx, "ping", nil, &res)
	return res, err
}

// Installation probes runtime installation status and declared capabilities.
func (a *API) Installation(ctx context.Context, runtimeID string, timeout time.Duration) ([]InstallationReport, error) {
	params := struct {
		RuntimeID string `json:"runtimeId,omitempty"`
		TimeoutMS int64  `json:"timeoutMs,omitzero"`
	}{
		RuntimeID: runtimeID,
		TimeoutMS: timeout.Milliseconds(),
	}
	var res []InstallationReport
	err := a.t.Call(ctx, "runtime.installation", params, &res)
	return res, err
}

// AccountStatus probes authentication status for one or all runtimes.
func (a *API) AccountStatus(ctx context.Context, runtimeID string, timeout time.Duration) ([]AccountStatusReport, error) {
	params := struct {
		RuntimeID string `json:"runtimeId,omitempty"`
		TimeoutMS int64  `json:"timeoutMs,omitzero"`
	}{
		RuntimeID: runtimeID,
		TimeoutMS: timeout.Milliseconds(),
	}
	var res []AccountStatusReport
	err := a.t.Call(ctx, "runtime.accountStatus", params, &res)
	return res, err
}

// AccountUsage fetches account usage details for one runtime.
func (a *API) AccountUsage(ctx context.Context, runtimeID string, timeout time.Duration) (AccountUsageReport, error) {
	params := struct {
		RuntimeID string `json:"runtimeId"`
		TimeoutMS int64  `json:"timeoutMs,omitzero"`
	}{
		RuntimeID: runtimeID,
		TimeoutMS: timeout.Milliseconds(),
	}
	var res AccountUsageReport
	err := a.t.Call(ctx, "runtime.accountUsage", params, &res)
	return res, err
}

// Models lists available models for one runtime in cwd.
func (a *API) Models(ctx context.Context, runtimeID, cwd string, timeout time.Duration) (ModelsReport, error) {
	params := struct {
		RuntimeID string `json:"runtimeId"`
		Cwd       string `json:"cwd,omitempty"`
		TimeoutMS int64  `json:"timeoutMs,omitzero"`
	}{
		RuntimeID: runtimeID,
		Cwd:       cwd,
		TimeoutMS: timeout.Milliseconds(),
	}
	var res ModelsReport
	err := a.t.Call(ctx, "runtime.models", params, &res)
	return res, err
}

// Install installs one runtime using OAR's non-interactive installer.
func (a *API) Install(ctx context.Context, params InstallParams) (InstallReport, error) {
	var res InstallReport
	err := a.t.Call(ctx, "runtime.install", params, &res)
	return res, err
}

// Login runs a runtime's non-interactive login flow and delivers progress events to onEvent.
// Canceling ctx sends runtime.login.cancel so the daemon stops the login flow promptly.
func (a *API) Login(ctx context.Context, params LoginParams, onEvent func(SessionEvent)) (LoginReport, error) {
	if params.HandleID == "" {
		params.HandleID = uuid.NewV4().String()
	}
	handleID := params.HandleID
	if onEvent != nil {
		unsubscribe := a.t.Subscribe(handleID, onEvent)
		defer unsubscribe()
	}
	stopCancel := context.AfterFunc(ctx, func() {
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = a.t.Call(cancelCtx, "runtime.login.cancel", struct {
			HandleID string `json:"handleId"`
		}{HandleID: handleID}, nil)
	})
	defer stopCancel()

	var res LoginReport
	err := a.t.Call(ctx, "runtime.login", params, &res)
	return res, err
}

// OpenSession opens a runtime session and delivers events to onEvent when non-nil.
func (a *API) OpenSession(ctx context.Context, params OpenParams, onEvent func(SessionEvent)) (OpenResult, error) {
	return a.t.OpenSession(ctx, params, onEvent)
}

// Input sends prompt, steer, or queue input to an open session.
func (a *API) Input(ctx context.Context, params InputParams) (ControlOutcome, error) {
	var res ControlOutcome
	err := a.t.Call(ctx, "session.input", params, &res)
	return res, err
}

// Compact triggers native manual compaction on an open session.
func (a *API) Compact(ctx context.Context, params CompactParams) (CompactOutcome, error) {
	var res CompactOutcome
	err := a.t.Call(ctx, "session.compact", params, &res)
	return res, err
}

// Configure updates model or reasoning effort between turns on an open session.
func (a *API) Configure(ctx context.Context, params ConfigureParams) (ControlOutcome, error) {
	var res ControlOutcome
	err := a.t.Call(ctx, "session.configure", params, &res)
	return res, err
}

// Withdraw removes a held queued input from an open session.
func (a *API) Withdraw(ctx context.Context, params WithdrawParams) (ControlOutcome, error) {
	var res ControlOutcome
	err := a.t.Call(ctx, "session.withdraw", params, &res)
	return res, err
}

// StopTask stops one native background task within an open session.
func (a *API) StopTask(ctx context.Context, params StopTaskParams) (ControlOutcome, error) {
	var res ControlOutcome
	err := a.t.Call(ctx, "session.stopTask", params, &res)
	return res, err
}

// Abort interrupts the active turn on an open session.
func (a *API) Abort(ctx context.Context, handleID string) (ControlOutcome, error) {
	params := struct {
		HandleID string `json:"handleId"`
	}{HandleID: handleID}
	var res ControlOutcome
	err := a.t.Call(ctx, "session.abort", params, &res)
	return res, err
}

// Status returns the folded root agent status for an open session.
func (a *API) Status(ctx context.Context, handleID string) (StatusResult, error) {
	params := struct {
		HandleID string `json:"handleId"`
	}{HandleID: handleID}
	var res StatusResult
	err := a.t.Call(ctx, "session.status", params, &res)
	return res, err
}

// ContextBreakdown returns the runtime's current context window breakdown, or nil if unavailable.
func (a *API) ContextBreakdown(ctx context.Context, handleID string) (*ContextBreakdown, error) {
	params := struct {
		HandleID string `json:"handleId"`
	}{HandleID: handleID}
	var res *ContextBreakdown
	err := a.t.Call(ctx, "session.contextBreakdown", params, &res)
	return res, err
}

// Resources returns host memory and process count for an open session, or nil if unavailable.
func (a *API) Resources(ctx context.Context, handleID string) (*SessionResources, error) {
	params := struct {
		HandleID string `json:"handleId"`
	}{HandleID: handleID}
	var res *SessionResources
	err := a.t.Call(ctx, "session.resources", params, &res)
	return res, err
}

// CloseSession closes an open session and removes its event listener.
func (a *API) CloseSession(ctx context.Context, handleID string) error {
	return a.t.CloseSession(ctx, handleID)
}
