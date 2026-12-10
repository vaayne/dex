package engine

import (
	"strings"
	"testing"
)

func TestUserSeesTheTargetOfALargeAcpCallToolWrite(t *testing.T) {
	t.Parallel()
	// Given a write whose body exceeds the permission card input limit.
	body := strings.Repeat("private content ", 4<<10)
	request := acpInteractionRequest{ToolCall: acpPermissionToolCall{
		ID: "write", Name: acpDexToolPrefix + "call_tool", Title: "Write memory",
		RawInput: []byte(`{"name":"memory_write","arguments":{"path":"note.md","content":"` + body + `"}}`),
	}, Options: []AcpPermission{{ID: "always", Kind: "allow_always"}}}

	// The card names the Dex tool as the transcript does and shows its path without the write body.
	card, ok := request.permission("CLI", nil)
	if !ok || card.Title != "memory_write" || !strings.Contains(card.Detail, "path: note.md") || strings.Contains(card.Detail, "private content") {
		t.Fatalf("wrong permission card: %+v", card)
	}

	// A tool name alone does not make a large input safe to approve.
	request.ToolCall.RawInput = []byte(`{"name":"memory_write","arguments":{"content":"` + body + `"}}`)
	if _, ok := request.permission("CLI", nil); ok {
		t.Fatal("accepted a large write without a target")
	}
	request.ToolCall.Locations = []byte(`[{"path":"note.md","line":2}]`)
	card, ok = request.permission("CLI", nil)
	if !ok || !strings.Contains(card.Detail, "location: note.md:2") {
		t.Fatalf("a location must identify the write target: %+v", card)
	}

	// Antigravity names the Dex tool in its input. Its card looks the same.
	agy := acpInteractionRequest{ToolCall: acpPermissionToolCall{
		ID: "agy", Title: "MCP Tool call_tool",
		RawInput: []byte(`{"ServerName":"dex","ToolName":"call_tool","Arguments":{"name":"memory_write","arguments":{"path":"note.md"}}}`),
	}, Options: []AcpPermission{{ID: "once", Kind: "allow_once"}}}
	card, ok = agy.permission("CLI", nil)
	if !ok || card.Title != "memory_write" || card.Detail != "path: note.md" {
		t.Fatalf("wrong Antigravity permission card: %+v", card)
	}

	// A Dex tool without a command or a path shows its arguments.
	agy.ToolCall.RawInput = []byte(`{"ServerName":"dex","ToolName":"call_tool","Arguments":{"name":"session_new","arguments":{"title":"Fix","message":"Run the tests"}}}`)
	card, ok = agy.permission("CLI", nil)
	if !ok || card.Title != "session_new" || card.Detail != `{"message":"Run the tests","title":"Fix"}` {
		t.Fatalf("a Dex tool card must show its arguments: %+v", card)
	}
}
