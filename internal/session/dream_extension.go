package session

import (
	"context"

	"github.com/recally-io/dex/internal/engine"

	"github.com/MichaelKinsy/PiG/durable"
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
	tool := engine.NewContextJSONTool("memory_source_read", "Read a page of the original user message or answer for a source supplied in this memory consolidation run. Offset is in Unicode characters; use nextOffset while hasMore is true.",
		engine.ObjectSchema([]string{"messageId", "field", "offset"}, map[string]any{
			"messageId": map[string]any{"type": "string", "minLength": 1}, "field": map[string]any{"type": "string", "enum": []string{"user", "answer"}}, "offset": map[string]any{"type": "integer", "minimum": 0},
		}), read != nil, read).CLINative(botID, cli, true)
	return &engine.Extension{Name: "dream-message", Tools: []*durable.ToolRegistration{tool}}
}
