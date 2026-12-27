package app_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/sourcegraph/jsonrpc2"
	"github.com/vaayne/dex/internal/dexoar"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type accountCLIFixture struct {
	opened  chan dexoar.OpenParams
	input   chan dexoar.InputParams
	stopped chan dexoar.StopTaskParams
}

func (f accountCLIFixture) call(ctx context.Context, req *jsonrpc2.Request) (any, error) {
	var call outbound.DexOARCallParams
	if err := json.Unmarshal(*req.Params, &call); err != nil {
		return nil, err
	}
	var result any
	switch call.Method {
	case "runtime.installation":
		result = []dexoar.InstallationReport{{
			RuntimeID: "test-cli", Installation: &dexoar.Installation{Kind: "available"},
			Capabilities: &dexoar.DeclaredCapabilities{StopTask: true, MCPTransports: []string{"http"}},
		}}
	case "session.open":
		var open dexoar.OpenParams
		if err := json.Unmarshal(call.Params, &open); err != nil {
			return nil, err
		}
		result = dexoar.OpenResult{
			HandleID: open.HandleID, SessionID: open.HandleID, RuntimeID: open.RuntimeID,
			Capabilities: dexoar.OpenedCapabilities{Methods: dexoar.SessionMethodFlags{StopTask: true}},
		}
		select {
		case f.opened <- open:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	case "session.input":
		var input dexoar.InputParams
		if err := json.Unmarshal(call.Params, &input); err != nil {
			return nil, err
		}
		select {
		case f.input <- input:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		result = dexoar.ControlOutcome{Kind: "accepted"}
	case "session.status":
		result = dexoar.StatusResult{Value: dexoar.AgentStatus{Kind: "running"}}
	case "session.stopTask":
		var stop dexoar.StopTaskParams
		if err := json.Unmarshal(call.Params, &stop); err != nil {
			return nil, err
		}
		select {
		case f.stopped <- stop:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		result = dexoar.ControlOutcome{Kind: "accepted"}
	case "session.abort", "session.close":
		result = dexoar.ControlOutcome{Kind: "accepted"}
	default:
		return nil, fmt.Errorf("unhandled test OAR method %s", call.Method)
	}
	raw, err := json.Marshal(result)
	return struct {
		Result jsontext.Value `json:"result"`
	}{Result: raw}, err
}
