package session

import (
	"context"

	"github.com/vaayne/dex/internal/engine"

	"github.com/vaayne/dex/harness/durable"
)

// DreamMessageRequest selects one field and a rune offset in a dream record.
type DreamMessageRequest struct {
	MessageID string `json:"messageId"`
	Field     string `json:"field"`
	Offset    int    `json:"offset"`
}

// DreamMessagePage contains a bounded part of the original message.
type DreamMessagePage struct {
	Text       string `json:"text"`
	NextOffset int    `json:"nextOffset"`
	HasMore    bool   `json:"hasMore"`
}

func DreamMessageExtension(botID string, cli engine.CLITools, read func(context.Context, engine.TaskContext, DreamMessageRequest) (DreamMessagePage, error)) *engine.Extension {
	tool := dreamMessageTool(read)
	return &engine.Extension{Name: "dream-message", Tools: []*durable.ToolRegistration{tool.CLINative(botID, cli, true)}}
}

// AccountDreamMessageExtension checks the native turn grant for each evidence read.
func AccountDreamMessageExtension(runtime string, cli engine.CLITools, read func(context.Context, engine.TaskContext, DreamMessageRequest) (DreamMessagePage, error)) *engine.Extension {
	tool := dreamMessageTool(read)
	return &engine.Extension{Name: "dream-message", Tools: []*durable.ToolRegistration{cli.Expose(tool.AccountNative(runtime), tool, true)}}
}

func dreamMessageTool(read func(context.Context, engine.TaskContext, DreamMessageRequest) (DreamMessagePage, error)) engine.ContextJSONTool {
	return engine.NewContextJSONTool("memory_source_read", "Read a page of the original user message or answer for a source supplied in this memory consolidation run. Offset is in Unicode characters; use nextOffset while hasMore is true.",
		engine.ObjectSchema([]string{"messageId", "field", "offset"}, map[string]any{
			"messageId": map[string]any{"type": "string", "minLength": 1}, "field": map[string]any{"type": "string", "enum": []string{"user", "answer"}}, "offset": map[string]any{"type": "integer", "minimum": 0},
		}), read != nil, read)
}
