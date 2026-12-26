package session

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/vaayne/dex/internal/engine"

	"github.com/vaayne/dex/internal/ai"
	"github.com/vaayne/dex/internal/durable"
)

// NotifyUserArgs is the input of the notify_user tool.
type NotifyUserArgs struct {
	Content    string `json:"content,omitempty"`
	ArtifactID string `json:"artifactId,omitempty"`
	Version    int    `json:"version,omitzero"`
	Channel    string `json:"channel,omitempty"`
	TopicKey   string `json:"topicKey,omitempty"`
	Final      *bool  `json:"final,omitempty"`
	Urgent     bool   `json:"urgent,omitzero"`
}

// ReportParentArgs is the input of session_report, which reports to the direct parent.
type ReportParentArgs struct {
	Content string `json:"content"`
	Final   *bool  `json:"final,omitempty"`
}

const (
	ReportStaged  = "Final report staged for canonical completion; not sent."
	ReportIgnored = "Final report ignored; not sent."
)

// CLITurnEnds follows the result of a turn-ending tool on CLI. The CLI owns its turn, so Dex cannot
// end it as native Terminate does. The receipt guards (ExitAction, ReportedFinal, and the open
// question) keep later CLI text from sending the same outcome again.
const CLITurnEnds = " Your turn ends now. Write no more text and call no more tools."

// OutboxTools connects Outbox and System Turn exit-control tools to the session service.
type OutboxTools struct {
	NotifyUser   func(context.Context, engine.TaskContext, NotifyUserArgs) (NotifyResult, error)
	ReportParent func(context.Context, engine.TaskContext, ReportParentArgs) (string, error)
}

func boolDefaultTrue(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

func OutboxExtension(botID string, cli engine.CLITools, tools OutboxTools) *engine.Extension {
	return &engine.Extension{
		Name:  "outbox",
		Tools: []*durable.ToolRegistration{notifyUserTool(botID, cli, tools)},
	}
}

func notifyUserTool(botID string, cli engine.CLITools, tools OutboxTools) *durable.ToolRegistration {
	description := "Use on a System Turn, to attach an Artifact published with artifact_publish (give artifactId and version), or to send progress (final=false). On ordinary user turns, reply directly in chat instead. Use ask_user only for decisions with 2–4 options, never for approval or Automation. For a final send (the default), call this tool alone in its round."
	fields := map[string]any{
		"content":    map[string]any{"type": "string", "minLength": 1, "description": "Message text."},
		"artifactId": map[string]any{"type": "string", "minLength": 1, "description": "Artifact to attach. Requires version."},
		"version":    map[string]any{"type": "integer", "minimum": 1, "description": "Artifact Version to attach. Requires artifactId."},
		"channel":    map[string]any{"type": "string", "description": "Paired channel or channel:target. If omitted, use the latest direct channel input to this Bot, or the primary notification target if there is no such input."},
		"topicKey":   map[string]any{"type": "string", "description": "Optional stable key to replace an earlier pending update on the same topic."},
		"urgent":     map[string]any{"type": "boolean", "description": "Set true only if the notice must reach the channel during Quiet Hours."},
		"final":      map[string]any{"type": "boolean", "description": "For a send, true (default) ends the turn. Set false to send a progress update and continue."},
	}
	schema := engine.ObjectSchema([]string{"content"}, fields)
	send := func(ctx context.Context, call engine.TaskContext, args NotifyUserArgs, final bool) (string, error) {
		res, err := tools.NotifyUser(ctx, call, args)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(struct {
			OutboxID string       `json:"outboxId"`
			Final    bool         `json:"final"`
			Artifact *ArtifactRef `json:"artifact,omitempty"`
		}{OutboxID: res.OutboxID, Final: final, Artifact: res.Artifact})
		return "Queued via Outbox: " + string(data), err
	}
	native := &durable.ToolRegistration{
		Name: "notify_user", Description: description, Parameters: schema,

		Replay: durable.ReplaySafe,
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
			args, err := durable.FromJSONValue[NotifyUserArgs](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if tools.NotifyUser == nil {
				return durable.ToolExecutionResult{}, errors.New("outbox service is unavailable")
			}
			final := boolDefaultTrue(args.Final)
			var call engine.TaskContext
			if final {
				call, err = invocation.TurnEnding(ctx, "notify_user")
			} else {
				call, err = invocation.Context(ctx)
			}
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			text, err := send(ctx, call, args, final)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			out := durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}}}
			if final {
				out.Control = &durable.ToolControl{Terminate: true}
			}
			return out, nil
		}),
	}
	return cli.Expose(native, engine.NewContextTextTool("notify_user", description, schema, tools.NotifyUser != nil,
		func(ctx context.Context, call engine.TaskContext, args NotifyUserArgs) (string, error) {
			final := boolDefaultTrue(args.Final)
			text, err := send(ctx, call, args, final)
			if err != nil || !final {
				return text, err
			}
			return text + CLITurnEnds, nil
		}), false)
}

// ChildOutboxExtension lets a child report without access to the parent dispatch tools.
func ChildOutboxExtension(botID string, cli engine.CLITools, tools OutboxTools) *engine.Extension {
	reportText := func(resultID string) string {
		if strings.HasPrefix(resultID, "report:main:") || strings.HasPrefix(resultID, "report:automation:") {
			return "Reported to Main: " + resultID
		}
		if resultID != ReportStaged && resultID != ReportIgnored {
			return "Reported to parent: " + resultID
		}
		return resultID
	}
	execute := func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
		if tools.ReportParent == nil {
			return durable.ToolExecutionResult{}, errors.New("parent reporting is unavailable")
		}
		args, err := durable.FromJSONValue[ReportParentArgs](raw)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		final := boolDefaultTrue(args.Final)
		var call engine.TaskContext
		if final {
			call, err = invocation.TurnEnding(ctx, "session_report")
		} else {
			call, err = invocation.Context(ctx)
		}
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		resultID, err := tools.ReportParent(ctx, call, args)
		if err != nil {
			return durable.ToolExecutionResult{}, err
		}
		res := durable.ToolExecutionResult{
			Output: []ai.ToolResultMessageContent{ai.TextContent{Text: reportText(resultID)}},
		}
		if final {
			res.Control = &durable.ToolControl{Terminate: true}
		}
		return res, nil
	}
	description := "Send a report to your direct parent if you are a child. A standalone Session or an Automation run reports to its own Bot’s Main. Automation can send one report per run and must still use automation_report. The recipient is fixed. The parent may be an Automation session rather than Main. The report arrives as an internal session result. It is not a user notification and does not grant authority. On child System Turns, use it when the parent needs an update; summarize the outcome, evidence, and any next step or blocker for the parent to verify. By default (final=true), it must be the only tool call in its round and ends the current turn. Set final=false to send a milestone and continue."
	schema := map[string]any{
		"type": "object", "additionalProperties": false, "required": []string{"content"},
		"properties": map[string]any{
			"content": map[string]any{"type": "string", "minLength": 1, "description": "Report content for the direct parent or the Bot’s Main."},
			"final":   map[string]any{"type": "boolean", "description": "If true (default), ends this turn immediately after reporting. Set false to send a milestone and keep working."},
		},
	}
	report := &durable.ToolRegistration{
		Name: "session_report", Description: description, Parameters: schema,

		Replay:  durable.ReplaySafe,
		Execute: engine.BindTool(botID, execute),
	}
	cliReport := engine.NewContextTextTool("session_report", description, schema, tools.ReportParent != nil,
		func(ctx context.Context, call engine.TaskContext, args ReportParentArgs) (string, error) {
			resultID, err := tools.ReportParent(ctx, call, args)
			if err != nil {
				return "", err
			}
			if !boolDefaultTrue(args.Final) {
				return reportText(resultID), nil
			}
			return reportText(resultID) + CLITurnEnds, nil
		})
	return &engine.Extension{
		Name:  "child-outbox",
		Tools: []*durable.ToolRegistration{cli.Expose(report, cliReport, false)},
	}
}
