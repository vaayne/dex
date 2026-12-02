package app

import (
	"context"
	"log/slog"

	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/pluginhost"
	"github.com/recally-io/dex/internal/session"
)

const toolGateFailed = "Dex could not check the tool policies for this call. Nothing ran."

// toolGate applies the toolBefore policies to each tool call. It fails closed: a call runs only
// after an allow, or after an ask and the Owner's approval of the same call in the same Session.
func toolGate(plugins func() *pluginhost.Service, sessions func() *session.Service) engine.ToolGate {
	return func(ctx context.Context, call engine.GateCall) (string, error) {
		decision, err := plugins().CheckTool(ctx, pluginhost.ToolCheck{BotID: call.BotID(), Tool: call.Tool, Arguments: call.Arguments, Nested: call.Nested})
		if err != nil {
			return gateFailure(ctx, call, err)
		}
		switch decision.Decision {
		case pluginhost.Allow:
		case pluginhost.Ask:
			if call.Nested {
				return "A tool policy asks the Owner about this call, and a code mode script cannot ask. Call " + call.Tool + " directly. Nothing ran.", nil
			}
			r, err := call.Context(ctx)
			if err != nil {
				return gateFailure(ctx, call, err)
			}
			// The Owner approves only a call that the Session can show in full. Dex can show a plugin
			// tool call with its Source, config and plugin. Other calls are denied.
			b := decision.Binding
			if b == nil {
				return session.CannotShowCall(call.Tool), nil
			}
			preview, ok, err := plugins().ToolPreview(ctx, call.Tool, call.Arguments, *b)
			if err != nil {
				return gateFailure(ctx, call, err)
			}
			if !ok {
				return session.CannotShowCall(call.Tool), nil
			}
			approval := session.ToolApproval{
				Tool: call.Tool, Digest: call.Digest, Reason: decision.Reason, Preview: preview,
				Plugin: &session.ToolPlugin{Name: b.Plugin, Digest: b.Digest, Generation: b.Generation, SourceID: b.SourceID, SourceGeneration: b.SourceGeneration},
			}
			approved, reason, err := sessions().ToolApprove(ctx, r, approval)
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
