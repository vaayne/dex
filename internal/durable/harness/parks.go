package harness

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/durable"
)

func isCompositeTool(tool *durable.ToolRegistration) bool {
	return tool != nil && tool.Composite
}

func wrapCompositeTool(tool *durable.ToolRegistration, wrap func(*durable.ToolRegistration) *durable.ToolRegistration) *durable.ToolRegistration {
	base := tool
	if !isCompositeTool(tool) {
		orig := tool
		copied := *orig
		copied.Execute = func(ctx context.Context, args any, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
			res, err := orig.Execute(ctx, args, api)
			if err == nil && res.Park != nil {
				if carrier, ok := api.(interface{ recordBasePark(*durable.ToolPark) }); ok {
					carrier.recordBasePark(res.Park)
				}
			}
			return res, err
		}
		base = &copied
	}
	composite := wrap(base)
	if composite != nil {
		composite.Composite = true
	}
	return composite
}

func parkError(tool *durable.ToolRegistration, result durable.ToolExecutionResult, api *toolAPI) string {
	park := result.Park
	if park == nil {
		return ""
	}
	if park.Kind != durable.ToolParkSleep && park.Kind != durable.ToolParkWait {
		return fmt.Sprintf("a park's kind is sleep or wait, not %q", park.Kind)
	}
	if field := resultFieldOnPark(result); field != "" {
		return fmt.Sprintf("a park has no result field, but this one has %s", field)
	}
	if isCompositeTool(tool) && !api.hasBasePark(park) {
		return "a wrapper returned a park its base did not return"
	}
	return ""
}

func resultFieldOnPark(result durable.ToolExecutionResult) string {
	switch {
	case len(result.Output) > 0:
		return "output"
	case result.HasStructuredOutput:
		return "structuredOutput"
	case result.IsError != nil:
		return "isError"
	case result.HasDetails:
		return "details"
	case len(result.Diagnostics) > 0:
		return "diagnostics"
	case result.Usage != nil:
		return "usage"
	case result.Control != nil:
		return "control"
	default:
		return ""
	}
}
