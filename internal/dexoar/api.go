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

func rpcCall[T any](ctx context.Context, t Transport, method string, params any) (T, error) {
	var res T
	err := t.Call(ctx, method, params, &res)
	return res, err
}

type handleParams struct {
	HandleID string `json:"handleId"`
}

type runtimeTimeoutParams struct {
	RuntimeID string `json:"runtimeId,omitempty"`
	TimeoutMS int64  `json:"timeoutMs,omitzero"`
}

// Call forwards a raw JSON-RPC 2.0 call to the underlying transport.
func (a *API) Call(ctx context.Context, method string, params, out any) error {
	return a.t.Call(ctx, method, params, out)
}

// Ping verifies daemon health and returns runtime metadata.
func (a *API) Ping(ctx context.Context) (PingResult, error) {
	return rpcCall[PingResult](ctx, a.t, "ping", nil)
}

// Installation probes runtime installation status and declared capabilities.
func (a *API) Installation(ctx context.Context, runtimeID string, timeout time.Duration) ([]InstallationReport, error) {
	return rpcCall[[]InstallationReport](ctx, a.t, "runtime.installation", runtimeTimeoutParams{RuntimeID: runtimeID, TimeoutMS: timeout.Milliseconds()})
}

// AccountStatus probes authentication status for one or all runtimes.
func (a *API) AccountStatus(ctx context.Context, runtimeID string, timeout time.Duration) ([]AccountStatusReport, error) {
	return rpcCall[[]AccountStatusReport](ctx, a.t, "runtime.accountStatus", runtimeTimeoutParams{RuntimeID: runtimeID, TimeoutMS: timeout.Milliseconds()})
}

// AccountUsage fetches account usage details for one runtime.
func (a *API) AccountUsage(ctx context.Context, runtimeID string, timeout time.Duration) (AccountUsageReport, error) {
	return rpcCall[AccountUsageReport](ctx, a.t, "runtime.accountUsage", runtimeTimeoutParams{RuntimeID: runtimeID, TimeoutMS: timeout.Milliseconds()})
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
	return rpcCall[ModelsReport](ctx, a.t, "runtime.models", params)
}

// Manage runs a validated runtime action and forwards installer progress.
func (a *API) Manage(ctx context.Context, action string, params InstallParams, progress func(SessionEvent)) (InstallReport, error) {
	if action == "install" {
		params.HandleID = uuid.NewV4().String()
		defer a.t.Subscribe(params.HandleID, progress)()
	}
	return rpcCall[InstallReport](ctx, a.t, "runtime."+action, params)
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
		_ = a.t.Call(cancelCtx, "runtime.login.cancel", handleParams{HandleID: handleID}, nil)
	})
	report, err := rpcCall[LoginReport](ctx, a.t, "runtime.login", params)
	// Call can observe Done before context starts the cancellation callback.
	if ctx.Err() == nil {
		stopCancel()
	}
	return report, err
}

// OpenSession opens a runtime session and delivers events to onEvent when non-nil.
func (a *API) OpenSession(ctx context.Context, params OpenParams, onEvent func(SessionEvent)) (OpenResult, error) {
	return a.t.OpenSession(ctx, params, onEvent)
}

// Input sends prompt or steer input to an open session.
func (a *API) Input(ctx context.Context, params InputParams) (ControlOutcome, error) {
	return rpcCall[ControlOutcome](ctx, a.t, "session.input", params)
}

// Compact triggers native manual compaction on an open session.
func (a *API) Compact(ctx context.Context, params CompactParams) (ControlOutcome, error) {
	return rpcCall[ControlOutcome](ctx, a.t, "session.compact", params)
}

// Configure updates model or reasoning effort between turns on an open session.
func (a *API) Configure(ctx context.Context, params ConfigureParams) (ControlOutcome, error) {
	return rpcCall[ControlOutcome](ctx, a.t, "session.configure", params)
}

// StopTask stops one native background task within an open session.
func (a *API) StopTask(ctx context.Context, params StopTaskParams) (ControlOutcome, error) {
	return rpcCall[ControlOutcome](ctx, a.t, "session.stopTask", params)
}

// Abort interrupts the active turn on an open session.
func (a *API) Abort(ctx context.Context, handleID string) (ControlOutcome, error) {
	return rpcCall[ControlOutcome](ctx, a.t, "session.abort", handleParams{HandleID: handleID})
}

// Status returns the folded root agent status for an open session.
func (a *API) Status(ctx context.Context, handleID string) (StatusResult, error) {
	return rpcCall[StatusResult](ctx, a.t, "session.status", handleParams{HandleID: handleID})
}

// ContextBreakdown returns the runtime's current context window breakdown, or nil if unavailable.
func (a *API) ContextBreakdown(ctx context.Context, handleID string) (*ContextBreakdown, error) {
	return rpcCall[*ContextBreakdown](ctx, a.t, "session.contextBreakdown", handleParams{HandleID: handleID})
}

// Resources returns host memory and process count for an open session, or nil if unavailable.
func (a *API) Resources(ctx context.Context, handleID string) (*SessionResources, error) {
	return rpcCall[*SessionResources](ctx, a.t, "session.resources", handleParams{HandleID: handleID})
}

// CloseSession closes an open session and removes its event listener.
func (a *API) CloseSession(ctx context.Context, handleID string) error {
	return a.t.CloseSession(ctx, handleID)
}
