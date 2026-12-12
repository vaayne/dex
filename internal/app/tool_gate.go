package app

import (
	"context"
	"encoding/json/v2"
	"log/slog"

	"github.com/recally-io/dex/internal/channel/pairing"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/pluginhost"
	"github.com/recally-io/dex/internal/session"
)

const (
	toolGateFailed = "Dex could not check the tool policies for this call. Nothing ran."
	toolGateSecret = "Tool arguments contain a known Vault value. Remove it before retrying. Nothing ran."
)

// toolGate applies the toolBefore policies to each tool call. It fails closed: a call runs only
// after an allow, or after an ask and the Owner's approval of the same call in the same Session.
func toolGate(plugins func() *pluginhost.Service, sessions func() *session.Service) engine.ToolGate {
	return func(ctx context.Context, call engine.GateCall) (string, error) {
		var caller engine.TaskContext
		scope, reason, err := sessions().CheckTaskTool(ctx, call)
		if err != nil {
			return gateFailure(ctx, call, err)
		}
		if reason != "" {
			return reason, nil
		}
		// A scoped command requires approval regardless of the plugin decision.
		// Keep its exact arguments out of policies as well as approval records.
		if scope != nil && call.ArgumentsContainKnownSecret() {
			return toolGateSecret, nil
		}
		if call.Tool == "notify_user" {
			var err error
			caller, err = call.Context(ctx)
			if err != nil {
				return gateFailure(ctx, call, err)
			}
			reason, err := sessions().CheckNotifySend(ctx, caller)
			if err != nil {
				return gateFailure(ctx, call, err)
			}
			if reason != "" {
				return reason, nil
			}
		}
		decision, err := plugins().CheckTool(ctx, pluginhost.ToolCheck{BotID: call.BotID(), Tool: call.Tool, Arguments: call.Arguments, Nested: call.Nested})
		if err != nil {
			return gateFailure(ctx, call, err)
		}
		if scope != nil && decision.Decision == pluginhost.Allow {
			decision.Decision = pluginhost.Ask
		}
		switch decision.Decision {
		case pluginhost.Allow:
		case pluginhost.Ask:
			if scope == nil && call.ArgumentsContainKnownSecret() {
				return toolGateSecret, nil
			}
			if call.Nested {
				if _, acp := engine.AcpProjectForTool(ctx); acp {
					return "A tool policy asks the Owner about this call, and a code mode script cannot ask. Use call_tool for " + call.Tool + ". Nothing ran.", nil
				}
				return "A tool policy asks the Owner about this call, and a code mode script cannot ask. Call " + call.Tool + " directly. Nothing ran.", nil
			}
			if caller.SourceRequestID == "" {
				caller, err = call.Context(ctx)
				if err != nil {
					return gateFailure(ctx, call, err)
				}
			}
			approval := session.ToolApproval{Tool: call.Tool, Digest: call.Digest, Reason: decision.Reason, Arguments: "(hidden)", Scope: scope}
			if b := decision.Binding; b != nil {
				approval.Plugin = &session.ToolPlugin{Name: b.Plugin, Digest: b.Digest, Generation: b.Generation, SourceID: b.SourceID, SourceGeneration: b.SourceGeneration}
			}
			if !pairing.IsChannelTool(call.Tool) {
				if data, err := json.Marshal(call.Arguments, json.Deterministic(true)); err == nil {
					approval.Arguments = string(data)
				}
			}
			approved, reason, err := sessions().ToolApprove(ctx, caller, approval)
			if err != nil {
				return gateFailure(ctx, call, err)
			}
			if !approved {
				return reason, nil
			}
		default:
			// A deny, or a decision that Dex does not know, never lets the call run.
			if decision.Reason == "" {
				return toolGateFailed, nil
			}
			return decision.Reason, nil
		}
		if decision.Binding == nil {
			return "", nil
		}
		pin, err := pluginhost.GatePin(call.Digest, *decision.Binding)
		if err == nil {
			err = call.Pin(ctx, pin)
		}
		if err != nil {
			return gateFailure(ctx, call, err)
		}
		return "", nil
	}
}

// gateFailure denies the call. A stop ends the call as interrupted.
func gateFailure(ctx context.Context, call engine.GateCall, err error) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	slog.ErrorContext(ctx, "tool gate", "bot", call.BotID(), "tool", call.Tool, "error", err)
	return toolGateFailed, nil
}
