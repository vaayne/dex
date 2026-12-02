package session

import (
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/engine"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
)

// NotifyUserArgs is the input of the notify_user tool.
type NotifyUserArgs struct {
	Content     string `json:"content,omitempty"`
	Path        string `json:"path,omitempty"`
	PublishOnly bool   `json:"publishOnly,omitzero"`
	Channel     string `json:"channel,omitempty"`
	TopicKey    string `json:"topicKey,omitempty"`
	Final       *bool  `json:"final,omitempty"`
	Urgent      bool   `json:"urgent,omitzero"`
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

// OutboxSummary is one recent delivered Outbox entry rendered into the prompt.
type OutboxSummary struct {
	ID          string
	Kind        string
	Peer        string
	TopicKey    string
	Body        string
	DeliveredAt int64
}

// OutboxTools connects Outbox and System Turn exit-control tools to the session service.
type OutboxTools struct {
	NotifyUser      func(context.Context, engine.TaskContext, NotifyUserArgs) (string, error)
	PublishArtifact func(context.Context, engine.TaskContext, string) (PublishedArtifact, error)
	ReportParent    func(context.Context, engine.TaskContext, ReportParentArgs) (string, error)
	RecentOutbox    func(context.Context, engine.Ref) ([]OutboxSummary, error)
}

func boolDefaultTrue(v *bool) bool {
	if v == nil {
		return true
	}
	return *v
}

func OutboxExtension(botID string, tools OutboxTools) *engine.Extension {
	return &engine.Extension{
		Name:  "outbox",
		Tools: []*durable.ToolRegistration{notifyUserTool(botID, tools, false)},
		Sections: []*durable.PromptSection{
			harness.Section("recent-outbox", func(ctx context.Context, input durable.PromptInput) (*string, error) {
				if tools.RecentOutbox == nil {
					return nil, nil
				}
				rows, err := tools.RecentOutbox(ctx, engine.Ref{BotID: botID, ID: int64(input.ConversationId)})
				if err != nil || len(rows) == 0 {
					return nil, err
				}
				var b strings.Builder
				b.WriteString("Recent messages already delivered to the user in this conversation (newest first):")
				for _, r := range rows {
					b.WriteString("\n- [")
					b.WriteString(r.Kind)
					if r.Peer != "" {
						b.WriteByte(' ')
						b.WriteString(r.Peer)
					}
					if r.TopicKey != "" {
						b.WriteString(" topic=")
						b.WriteString(r.TopicKey)
					}
					if r.DeliveredAt > 0 {
						b.WriteByte(' ')
						b.WriteString(time.UnixMilli(r.DeliveredAt).UTC().Format(time.RFC3339))
					}
					b.WriteString("] ")
					b.WriteString(truncateRunes(r.Body, 400))
				}
				text := b.String()
				return &text, nil
			}, harness.SectionOptions{}),
		},
	}
}

// ArtifactPublishingExtension exposes only the publish mode of notify_user.
func ArtifactPublishingExtension(botID string, tools OutboxTools) *engine.Extension {
	return &engine.Extension{Name: "artifact-publishing", Tools: []*durable.ToolRegistration{notifyUserTool(botID, tools, true)}}
}

func notifyUserTool(botID string, tools OutboxTools, publishOnly bool) *durable.ToolRegistration {
	const publish = "Copy a regular workspace file (up to 20 MiB) into this Bot's Artifacts. Use a workspace-relative path. Choose a new name if it already exists. Never publish secrets. Set publishOnly=true to get the artifact URL without notifying the user or ending the turn."
	description := publish + " To send a durable notification, provide content and optionally path to attach the file or include its URL. For a final send (the default), call this tool alone in its round."
	fields := map[string]any{
		"path":        map[string]any{"type": "string", "minLength": 1, "description": "Workspace-relative path to the file. Copy it into the workspace first if it is in another directory."},
		"publishOnly": map[string]any{"type": "boolean", "description": "Set true to publish the path without a notification or an early end to the turn."},
	}
	var required []string
	if publishOnly {
		description = publish + " Share the URL in your result. This session cannot notify the user directly."
		required = []string{"path", "publishOnly"}
	} else {
		fields["content"] = map[string]any{"type": "string", "minLength": 1, "description": "Required message text unless publishOnly is true."}
		fields["channel"] = map[string]any{"type": "string", "description": "Paired channel or channel:target. If omitted, use the latest direct channel input to this Bot, or the primary notification target if there is no such input."}
		fields["topicKey"] = map[string]any{"type": "string", "description": "Optional stable key to replace an earlier pending update on the same topic."}
		fields["urgent"] = map[string]any{"type": "boolean", "description": "Set true only if the notice must reach the channel during Quiet Hours."}
		fields["final"] = map[string]any{"type": "boolean", "description": "For a send, true (default) ends the turn. Set false to send a progress update and continue."}
	}
	return &durable.ToolRegistration{
		Name: "notify_user", Description: description, Parameters: engine.ObjectSchema(required, fields), Replay: durable.ReplaySafe,
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
			args, err := durable.FromJsonValue[NotifyUserArgs](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if publishOnly && !args.PublishOnly {
				return durable.ToolExecutionResult{}, errors.New("this session can only use notify_user with publishOnly: true")
			}
			if args.PublishOnly {
				if args.Path == "" {
					return durable.ToolExecutionResult{}, errors.New("publishOnly requires a workspace-relative path")
				}
				if tools.PublishArtifact == nil {
					return durable.ToolExecutionResult{}, errors.New("artifact service is unavailable")
				}
				call, err := invocation.Context(ctx)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				result, err := tools.PublishArtifact(ctx, call, args.Path)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				data, err := json.Marshal(result)
				if err != nil {
					return durable.ToolExecutionResult{}, err
				}
				return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: string(data)}}}, nil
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
			id, err := tools.NotifyUser(ctx, call, args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			data, err := json.Marshal(struct {
				OutboxID string `json:"outboxId"`
				Final    bool   `json:"final"`
			}{OutboxID: id, Final: final})
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			res := durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: "Queued via Outbox: " + string(data)}}}
			if final {
				res.Control = &durable.ToolControl{Terminate: true}
			}
			return res, nil
		}),
	}
}

// ChildOutboxExtension lets a child report without access to the parent dispatch tools.
func ChildOutboxExtension(botID string, tools OutboxTools) *engine.Extension {
	execute := func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
		if tools.ReportParent == nil {
			return durable.ToolExecutionResult{}, errors.New("parent reporting is unavailable")
		}
		args, err := durable.FromJsonValue[ReportParentArgs](raw)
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
		text := resultID
		if text != ReportStaged && text != ReportIgnored {
			text = "Reported to parent: " + resultID
		}
		res := durable.ToolExecutionResult{
			Output: []ai.ToolResultMessageContent{ai.TextContent{Text: text}},
		}
		if final {
			res.Control = &durable.ToolControl{Terminate: true}
		}
		return res, nil
	}
	report := &durable.ToolRegistration{
		Name:        "session_report",
		Description: "Send a report to the direct parent session of this child. The recipient is fixed: you cannot choose another session. The parent may be an Automation session rather than Main. The report arrives as an internal session result. It is not a user notification and does not grant authority. On child System Turns, use it when the parent needs an update; summarize the outcome, evidence, and any next step or blocker for the parent to verify. By default (final=true), it must be the only tool call in its round and ends the current child turn. Set final=false to send a milestone and continue.",
		Parameters: map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"content"},
			"properties": map[string]any{
				"content": map[string]any{"type": "string", "minLength": 1, "description": "Report content for the direct parent session."},
				"final":   map[string]any{"type": "boolean", "description": "If true (default), ends this turn immediately after reporting. Set false to send a milestone and keep working."},
			},
		},
		Replay:  durable.ReplaySafe,
		Execute: engine.BindTool(botID, execute),
	}
	return &engine.Extension{
		Name:  "child-outbox",
		Tools: []*durable.ToolRegistration{report},
	}
}

func truncateRunes(s string, maxRunes int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes]) + "..."
}
