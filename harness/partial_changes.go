package harness

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/durable/delta"
)

type textChange struct {
	field  string
	suffix strings.Builder
}

type partialChanges struct {
	text  map[int]*textChange
	calls map[int]*argumentStream
}

func (p *partialChanges) observe(event ai.StreamEvent) {
	i := event.ContentIndex
	switch event.Type {
	case ai.EventTextDelta, ai.EventThinkingDelta:
		field := "text"
		if event.Type == ai.EventThinkingDelta {
			field = "thinking"
		}
		if p.text == nil {
			p.text = make(map[int]*textChange)
		}
		if p.text[i] == nil || p.text[i].field != field {
			p.text[i] = &textChange{field: field}
		}
		p.text[i].suffix.WriteString(event.Delta)
	case ai.EventTextEnd, ai.EventThinkingEnd:
		delete(p.text, i)
	case ai.EventToolCallStart:
		if p.calls == nil {
			p.calls = make(map[int]*argumentStream)
		}
		p.calls[i] = &argumentStream{}
	case ai.EventToolCallDelta:
		if call := p.calls[i]; call != nil && (event.Delta == "" || !call.feed(event.Delta)) {
			delete(p.calls, i)
		}
	case ai.EventStart, ai.EventTextStart, ai.EventThinkingStart, ai.EventDone, ai.EventError:
		return
	case ai.EventToolCallEnd:
		delete(p.calls, i)
	}
}

// Stream commits are serialized. Keep the pending changes until adoption,
// so a failed transaction consumes neither arguments nor text.
func (p *partialChanges) adopted() {
	clear(p.text)
	for i, call := range p.calls {
		if call.fallback {
			delete(p.calls, i)
			continue
		}
		call.committed = true
		call.changes = nil
	}
}

func (p *partialChanges) write(live *delta.Object, attempt int, message *ai.AssistantMessage) error {
	// Convert metadata through the normal wire types without encoding
	// growing text and tracked arguments on every partial.
	copyMsg := *message
	copyMsg.Content = slices.Clone(message.Content)
	fields := make(map[any]delta.Plan)
	for i, t := range p.text {
		fields[i] = delta.Plan{Fields: map[any]delta.Plan{t.field: {Append: t.suffix.String()}}}
	}
	for i, b := range copyMsg.Content {
		switch block := b.(type) {
		case ai.TextContent:
			block.Text = ""
			copyMsg.Content[i] = block
		case ai.ThinkingContent:
			block.Thinking = ""
			copyMsg.Content[i] = block
		case ai.ToolCall:
			if p.calls[i] != nil {
				block.Arguments = nil
				copyMsg.Content[i] = block
				fields[i] = delta.Plan{Fields: map[any]delta.Plan{"arguments": {Keep: true}}}
			}
		}
	}
	raw, err := durable.ToJSONValue(copyMsg)
	if err != nil {
		return err
	}
	wire, _ := raw.(durable.JSONObject)
	content, _ := wire["content"].([]any)
	if len(content) != len(message.Content) {
		return fmt.Errorf("invalid assistant content")
	}
	for i, b := range message.Content {
		block, ok := content[i].(durable.JSONObject)
		if !ok {
			return fmt.Errorf("invalid assistant block %d", i)
		}
		switch v := b.(type) {
		case ai.TextContent:
			block["text"] = v.Text
		case ai.ThinkingContent:
			block["thinking"] = v.Thinking
		}
	}
	if !live.Has("generation") {
		if err := live.Set("generation", durable.JSONObject{"attempt": attempt}); err != nil {
			return err
		}
	}
	generation := live.Object("generation")
	previous := generation.Object("message").Array("content")
	recoveries := make(map[int][]delta.Op)
	for i, call := range p.calls {
		call.finishFragment()
		call.fallback = false
		if i >= len(content) {
			continue
		}
		block, ok := message.Content[i].(ai.ToolCall)
		if !ok {
			continue
		}
		if call.committed && (i >= previous.Len() || !previous.Object(i).Has("arguments")) {
			if block.Arguments != nil {
				call.fallback = true
				item, _ := content[i].(durable.JSONObject)
				item["arguments"] = block.Arguments
				delete(fields, i)
				recoveries[i] = nil
			} else {
				var replay argumentStream
				replay.feed(call.source.String())
				replay.finishFragment()
				recoveries[i] = replay.changes
			}
		}
	}
	if err := generation.Assign("message", raw, delta.Plan{Fields: map[any]delta.Plan{"content": {Fields: fields}}}); err != nil {
		return err
	}
	for i, call := range p.calls {
		if i >= len(content) {
			continue
		}
		if _, ok := message.Content[i].(ai.ToolCall); !ok {
			continue
		}
		ops := call.changes
		if recovered, ok := recoveries[i]; ok {
			ops = recovered
		}
		if err := generation.ApplyAt([]any{"message", "content", i, "arguments"}, ops); err != nil {
			return err
		}
	}
	return nil
}
