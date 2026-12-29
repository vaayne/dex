package session

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/engine"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// CheckReport is an automation's explicit result for its current input.
type CheckReport struct {
	Outcome   string `json:"outcome"`
	Summary   string `json:"summary"`
	ChangeKey string `json:"changeKey,omitempty"`
}

const routineCheckRules = "Before this automation run ends, call automation_report once with changed, unchanged or failed and a short summary. Use failed for missing prerequisites. Use unchanged only after successful checks. An optional stable change key marks duplicates without preventing actions. Errors or missing reports fail the run."
const automationLimits = "Do not ask questions or send notifications directly."
const BoundRoutineCheckSuffix = "\n\nAutomation reporting instructions (for this input only): " + automationLimits + " " + routineCheckRules + " Dex attaches the last file from artifact_publish."

// Keep the existing section and extension name for dedicated Automation sessions.
func RoutineCheckInstructions() *engine.Extension {
	return &engine.Extension{Name: "automation-check", Sections: []*durable.PromptSection{
		harness.Section("automation-check", func(context.Context, durable.PromptInput) (*string, error) {
			return new(routineCheckRules), nil
		}, harness.SectionOptions{Tag: new(false)}),
	}}
}

const automationReportDescription = "Report the outcome of the current Automation run. This tool only works during an Automation run. Use a stable change key to identify the same change across runs."

func automationReportSchema() map[string]any {
	return map[string]any{"type": "object", "additionalProperties": false, "required": []string{"outcome", "summary"}, "properties": map[string]any{
		"outcome":   map[string]any{"type": "string", "enum": []string{"changed", "unchanged", "failed"}},
		"summary":   map[string]any{"type": "string", "minLength": 1, "maxLength": 1000},
		"changeKey": map[string]any{"type": "string", "maxLength": 200},
	}}
}

const automationReportSaved = "Automation report saved."

func AccountCheckExtension(runtime string, cli engine.CLITools, report func(context.Context, engine.TaskContext, CheckReport) error) *engine.Extension {
	tool := engine.NewContextTextTool("automation_report", automationReportDescription, automationReportSchema(), true,
		func(ctx context.Context, call engine.TaskContext, args CheckReport) (string, error) {
			return automationReportSaved, report(ctx, call, args)
		})
	return &engine.Extension{Name: "automation-reporting", Tools: []*durable.ToolRegistration{cli.Expose(tool.AccountNative(runtime), tool, false)}}
}

func CheckExtension(botID string, cli engine.CLITools, report func(context.Context, engine.TaskContext, CheckReport) error) *engine.Extension {
	schema := automationReportSchema()
	native := &durable.ToolRegistration{Name: "automation_report", Description: automationReportDescription, Replay: durable.ReplaySafe, Parameters: schema,
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
			if report == nil {
				return durable.ToolExecutionResult{}, errors.New("automation_report reporting is unavailable")
			}
			args, err := durable.FromJSONValue[CheckReport](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			source, err := invocation.Source(ctx)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if err = report(ctx, source, args); err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: automationReportSaved}}}, nil
		})}
	cliTool := engine.NewContextTextTool("automation_report", automationReportDescription, schema, report != nil, func(ctx context.Context, source engine.TaskContext, args CheckReport) (string, error) {
		return automationReportSaved, report(ctx, source, args)
	})
	return &engine.Extension{Name: "automation-reporting", Tools: []*durable.ToolRegistration{cli.Expose(native, cliTool, false)}}
}
