package engine

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"html"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Pi-in-Go/PiG/ai"
)

func fakeProvider(inputSuffixes ...string) *ai.ModelsProvider {
	defs := []ai.FauxModelDefinition{}
	for _, id := range []string{"echo", "context", "prompt", "direct", "direct-content", "shout", "clear-project", "bash", "memory", "section", "tool", "tool-report-fail", "spawn", "spawn-notify", "spawn-monitor", "spawn-quiet", "report-series", "think", "mixed", "files", "tool-retry", "tool-names", "all-tools"} {
		defs = append(defs, ai.FauxModelDefinition{ID: id, Reasoning: id == "think"})
	}
	defs = append(defs, ai.FauxModelDefinition{ID: "section-small", ContextWindow: 36000},
		ai.FauxModelDefinition{ID: "window"},
		ai.FauxModelDefinition{ID: "window-small", ContextWindow: 36000},
	)
	faux := ai.NewFauxProvider(ai.FauxConfig{ProviderID: "faux", Models: defs, TokensPerSecond: 200})
	reply := ai.FauxResponseFactory(func(t ai.TranscriptContext, o ai.StreamOptions, _ *ai.FauxProviderState, m *ai.Model) (ai.AssistantMessage, error) {
		text := trimInputSuffixes(lastUserText(t), inputSuffixes)
		var last ai.Message
		for _, message := range t.Messages() {
			if message.MessageRole() != "system" {
				last = message
			}
		}
		switch m.ID {
		case "prompt":
			systems := []ai.Message{}
			for _, message := range t.Messages() {
				if message.MessageRole() == "system" {
					systems = append(systems, message)
				}
			}
			body, err := json.Marshal(systems)
			if err != nil {
				return ai.AssistantMessage{}, err
			}
			pattern, err := regexp.Compile(text)
			if err != nil {
				return ai.AssistantMessage{}, err
			}
			return fakeText(strings.Join(pattern.FindAllString(string(body), -1), ",")), nil
		case "tool-names":
			names := map[string]bool{}
			for _, message := range t.Messages() {
				if system, ok := message.(ai.SystemMessage); ok {
					for _, tool := range system.ToolsRemoved {
						delete(names, tool.Name)
					}
					for _, tool := range system.ToolsAdded {
						names[tool.Name] = true
					}
				}
			}
			return fakeText(strings.Join(slices.Sorted(maps.Keys(names)), ",")), nil
		case "all-tools":
			if result, ok := last.(ai.ToolResultMessage); ok && result.ToolName == "codemode" {
				out := strings.TrimSpace(ai.ContentText(result.Content, ""))
				if _, body, ok := strings.Cut(out, "\nOutput:\n"); ok {
					out = strings.TrimSpace(body)
				}
				return fakeText(out), nil
			}
			return fakeCall("codemode", map[string]any{"code": `return Object.keys(tools).sort().join(",")`}), nil
		case "context":
			users := []ai.UserContent{}
			for _, message := range t.Messages() {
				if user, ok := message.(ai.UserMessage); ok {
					users = append(users, user.Content)
				}
			}
			data, err := json.Marshal(users)
			return fakeText("context: " + string(data)), err
		case "memory":
			return fakeText("memory: " + fakeSection(t, "memory")), nil
		case "window", "window-small":
			return fakeText(fmt.Sprintf("%s: %d", text, m.Capabilities.ContextWindow)), nil
		case "section", "section-small":
			return fakeText("section: " + fakeSection(t, text)), nil
		case "think":
			level := string(o.Thinking)
			if level == "" {
				level = "off"
			}
			return fakeText("think " + level + ": " + text), nil
		case "clear-project":
			if result, ok := last.(ai.ToolResultMessage); ok {
				switch result.ToolName {
				case "session_update":
					return fakeCall("bash", map[string]any{"command": "pwd"}), nil
				case "tool_search":
					return fakeCall("session_update", map[string]any{"cwd": ""}), nil
				default:
					return fakeText(strings.TrimSpace(ai.ContentText(result.Content, ""))), nil
				}
			}
			if !fakeExposed(t, "session_update") {
				return fakeCall("tool_search", map[string]any{"query": "session_update"}), nil
			}
			return fakeCall("session_update", map[string]any{"cwd": ""}), nil
		case "bash":
			if result, ok := last.(ai.ToolResultMessage); ok {
				return fakeText("bash: " + strings.TrimSpace(ai.ContentText(result.Content, ""))), nil
			}
			return fakeCall("bash", map[string]any{"command": fakeBashCommand(text)}), nil
		case "tool", "tool-report-fail", "direct", "direct-content":
			// The fixture parses the user prompt as literal arguments, not natural language.
			text = fakeWithoutTask(text)
			text = fakeUnwrapTaskWake(text)
			if strings.HasPrefix(text, "[Monitor due: ") || strings.HasPrefix(text, "[Monitor terminal check: ") || strings.HasPrefix(text, answerTextPrefix) {
				_, text, _ = strings.Cut(text, "\n")
			}
			name, argsText, hasArgs := strings.Cut(text, " ")
			if result, ok := last.(ai.ToolResultMessage); ok && result.ToolName == name {
				if m.ID == "tool-report-fail" && name == "session_report" {
					return ai.AssistantMessage{}, fmt.Errorf("faux scripted failure after session_report")
				}
				prefix := "tool: "
				if result.IsError {
					prefix = "tool error: "
				}
				if m.ID == "direct-content" {
					body, err := json.Marshal(result.Content)
					return fakeText(prefix + string(body)), err
				}
				return fakeText(prefix + strings.TrimSpace(ai.ContentText(result.Content, ""))), nil
			}
			if name == "notify_user" && strings.Contains(argsText, `"publish"`) {
				return fakePublishThenNotify(t, last, argsText)
			}
			_, afterResult := last.(ai.ToolResultMessage)
			if (m.ID == "tool" || m.ID == "tool-report-fail" || m.ID == "direct-content") && !afterResult && !fakeExposed(t, name) {
				return fakeCall("tool_search", map[string]any{"query": name}), nil
			}
			args := map[string]any{}
			if hasArgs {
				if err := json.Unmarshal([]byte(argsText), &args); err != nil {
					return ai.AssistantMessage{}, fmt.Errorf("faux/tool requires JSON arguments")
				}
			}
			return fakeCall(name, args), nil
		case "tool-retry":
			return fakeRetry(t, text, inputSuffixes)
		case "files":
			if result, ok := last.(ai.ToolResultMessage); ok && result.ToolName == "artifact_publish" {
				return fakeText("files: done"), nil
			}
			if !fakeExposed(t, "artifact_publish") {
				return fakeCall("tool_search", map[string]any{"query": "artifact_publish"}), nil
			}
			var paths []string
			if err := json.Unmarshal([]byte(text), &paths); err != nil {
				return ai.AssistantMessage{}, err
			}
			calls := ai.FauxContentBlocks{}
			for _, path := range paths {
				calls = append(calls, ai.FauxToolCall("artifact_publish", map[string]any{"path": path}, nil))
			}
			return ai.FauxAssistantMessage(calls, ai.FauxAssistantMessageOptions{StopReason: "toolUse"}), nil
		case "mixed":
			// One message with two tool calls: ask_user from the JSON in the message, and bash.
			for _, message := range t.Messages() {
				if result, ok := message.(ai.ToolResultMessage); ok && result.ToolName == "ask_user" {
					return fakeText("mixed: " + strings.TrimSpace(ai.ContentText(result.Content, ""))), nil
				}
			}
			_, argsText, _ := strings.Cut(text, " ")
			args := map[string]any{}
			if err := json.Unmarshal([]byte(argsText), &args); err != nil {
				return ai.AssistantMessage{}, fmt.Errorf("faux/mixed requires ask_user JSON arguments")
			}
			return ai.FauxAssistantMessage(ai.FauxContentBlocks{ai.FauxToolCall("ask_user", args, nil), ai.FauxToolCall("bash", map[string]any{"command": "echo mixed"}, nil)}, ai.FauxAssistantMessageOptions{StopReason: "toolUse"}), nil
		case "report-series":
			return fakeReportSeries(t, text)
		case "spawn", "spawn-notify", "spawn-monitor", "spawn-quiet":
			_, afterSearch := last.(ai.ToolResultMessage)
			if result, ok := last.(ai.ToolResultMessage); ok && result.ToolName != "tool_search" {
				if m.ID == "spawn-quiet" && !result.IsError {
					return fakeText(""), nil
				}
				prefix := "spawn: "
				if result.IsError {
					prefix = "spawn error: "
				}
				return fakeText(prefix + strings.TrimSpace(ai.ContentText(result.Content, ""))), nil
			}
			var args map[string]any
			if err := json.Unmarshal([]byte(text), &args); err != nil || args == nil {
				return ai.AssistantMessage{}, fmt.Errorf("faux/spawn requires a JSON object")
			}
			if result, ok := args["session-result"]; ok {
				if m.ID == "spawn-quiet" {
					return fakeText(""), nil
				}
				if result, ok := result.(map[string]any); m.ID == "spawn-notify" && ok {
					// A child titled "Notify: <text>" makes Main post <text> with no explicit channel.
					title, _ := result["title"].(string)
					content, custom := strings.CutPrefix(title, "Notify: ")
					if custom || title == "Web notification fixture" {
						if !afterSearch && !fakeExposed(t, "notify_user") {
							return fakeCall("tool_search", map[string]any{"query": "notify_user"}), nil
						}
						if !custom {
							content = "Reviewed child conclusion"
						}
						return fakeCall("notify_user", map[string]any{"content": content}), nil
					}
				}
				data, err := json.Marshal(result, json.Deterministic(true))
				return fakeText("session-result: " + string(data)), err
			}
			if result, ok := args["background-result"]; ok {
				if wake, ok := result.(map[string]any); m.ID == "spawn-monitor" && ok && wake["event"] == "exited" {
					label, _ := wake["label"].(string)
					if step, ok := strings.CutPrefix(label, "chain fixture "); ok {
						if remaining, err := strconv.Atoi(step); err == nil && remaining > 1 {
							if !afterSearch && !fakeExposed(t, "monitor_create") {
								return fakeCall("tool_search", map[string]any{"query": "monitor_create"}), nil
							}
							return fakeCall("monitor_create", map[string]any{"command": "printf ready", "wake": "exit", "label": fmt.Sprintf("chain fixture %d", remaining-1)}), nil
						}
					}
					if label == "check fixture" || label == "chain fixture 1" {
						if !afterSearch && !fakeExposed(t, "monitor_create") {
							return fakeCall("tool_search", map[string]any{"query": "monitor_create"}), nil
						}
						return fakeCall("monitor_create", map[string]any{"delaySeconds": 60, "maxRuns": 2, "intervalSeconds": 60, "prompt": "fixture ready", "command": "exit 10"}), nil
					}
				}
				data, err := json.Marshal(result, json.Deterministic(true))
				return fakeText("background-result: " + string(data)), err
			}
			// The optional "tool" field names a session tool; the default creates a child session.
			name := "session_new"
			if tool, ok := args["tool"].(string); ok {
				name = tool
				delete(args, "tool")
			}
			if !afterSearch && !fakeExposed(t, name) {
				return fakeCall("tool_search", map[string]any{"query": name}), nil
			}
			return fakeCall(name, args), nil
		default:
			return fakeText(m.ID + ": " + text), nil
		}
	})
	provider := faux.Provider()
	stream := provider.Stream
	provider.Stream = func(ctx context.Context, model *ai.Model, transcript ai.TranscriptContext, options ai.StreamOptions) (*ai.AssistantMessageEventStream, error) {
		// Queue each response before Stream consumes it; factories run asynchronously.
		faux.AppendResponses([]ai.FauxResponseStep{reply})
		return stream(ctx, model, transcript, options)
	}
	provider.StreamSimple = provider.Stream
	return provider
}
func fakeText(text string) ai.AssistantMessage {
	return ai.FauxAssistantMessage(ai.FauxContentString(text), ai.FauxAssistantMessageOptions{})
}
func fakeCall(name string, args map[string]any) ai.AssistantMessage {
	return ai.FauxAssistantMessage(ai.FauxContentBlocks{ai.FauxToolCall(name, args, nil)}, ai.FauxAssistantMessageOptions{StopReason: "toolUse"})
}

// fakePublishThenNotify runs `notify_user {"publish": <path>, ...}` as a model does: it publishes the
// file with artifact_publish, then sends notify_user with that artifactId and version.
func fakePublishThenNotify(t ai.TranscriptContext, last ai.Message, argsText string) (ai.AssistantMessage, error) {
	args := map[string]any{}
	if err := json.Unmarshal([]byte(argsText), &args); err != nil {
		return ai.AssistantMessage{}, fmt.Errorf("faux/tool requires JSON arguments")
	}
	if result, ok := last.(ai.ToolResultMessage); ok && result.ToolName == "artifact_publish" {
		text := strings.TrimSpace(ai.ContentText(result.Content, ""))
		if result.IsError {
			return fakeText("tool error: " + text), nil
		}
		var published struct {
			ID      string `json:"id"`
			Version int    `json:"version"`
		}
		if err := json.Unmarshal([]byte(text), &published); err != nil {
			return ai.AssistantMessage{}, err
		}
		delete(args, "publish")
		args["artifactId"], args["version"] = published.ID, published.Version
		return fakeCall("notify_user", args), nil
	}
	if !fakeExposed(t, "artifact_publish") {
		return fakeCall("tool_search", map[string]any{"query": "artifact_publish"}), nil
	}
	return fakeCall("artifact_publish", map[string]any{"path": args["publish"]}), nil
}

// fakeReportSeries can hold a child after its first progress receipt so the browser can inspect it.
func fakeReportSeries(t ai.TranscriptContext, text string) (ai.AssistantMessage, error) {
	var args struct {
		Reports []string `json:"reports"`
		Gate    string   `json:"gate"`
		Final   string   `json:"final"`
	}
	if err := json.Unmarshal([]byte(text), &args); err != nil {
		return ai.AssistantMessage{}, err
	}
	reports, waited := 0, false
	for _, message := range slices.Backward(t.Messages()) {
		if message.MessageRole() == "user" {
			break
		}
		if result, ok := message.(ai.ToolResultMessage); ok {
			switch result.ToolName {
			case "session_report":
				reports++
			case "bash":
				waited = true
			}
		}
	}
	if reports == 1 && !waited && args.Gate != "" {
		return fakeCall("bash", map[string]any{"command": args.Gate}), nil
	}
	if reports < len(args.Reports) {
		return fakeCall("session_report", map[string]any{"content": args.Reports[reports], "final": false}), nil
	}
	if args.Final != "" {
		return fakeCall("session_report", map[string]any{"content": args.Final}), nil
	}
	return fakeText("Child run complete."), nil
}

func trimInputSuffixes(text string, suffixes []string) string {
	for _, suffix := range suffixes {
		if suffix != "" {
			text = strings.TrimSuffix(text, suffix)
		}
	}
	return text
}

func fakeWithoutTask(text string) string {
	if strings.HasPrefix(text, "Dex Task: ") {
		if _, body, ok := strings.Cut(text, "\n\n"); ok {
			return body
		}
	}
	return text
}

// fakeRetry is faux/tool for approvals. An answer to a Question repeats the call of the last
// message that was not an answer. "twice <name> <JSON>" makes the same call twice in one message.
// The reply joins the results of the turn in call order.
func fakeRetry(t ai.TranscriptContext, text string, inputSuffixes []string) (ai.AssistantMessage, error) {
	text = fakeWithoutTask(text)
	messages := t.Messages()
	start := len(messages)
	for i, message := range slices.Backward(messages) {
		if _, ok := message.(ai.UserMessage); ok {
			start = i
			break
		}
	}
	for i := start - 1; strings.HasPrefix(text, answerTextPrefix) && i >= 0; i-- {
		if user, ok := messages[i].(ai.UserMessage); ok {
			if prior := fakeWithoutTask(trimInputSuffixes(fakeUserText(user), inputSuffixes)); !strings.HasPrefix(prior, answerTextPrefix) {
				text = prior
			}
		}
	}
	calls := 1
	if rest, ok := strings.CutPrefix(text, "twice "); ok {
		calls, text = 2, rest
	}
	name, argsText, hasArgs := strings.Cut(text, " ")
	var results []string
	for _, message := range messages[start:] {
		if result, ok := message.(ai.ToolResultMessage); ok && result.ToolName == name {
			prefix := "tool: "
			if result.IsError {
				prefix = "tool error: "
			}
			results = append(results, prefix+strings.TrimSpace(ai.ContentText(result.Content, "")))
		}
	}
	if len(results) > 0 {
		return fakeText(strings.Join(results, "\n")), nil
	}
	if !fakeExposed(t, name) && !slices.ContainsFunc(messages[start:], func(m ai.Message) bool { _, ok := m.(ai.ToolResultMessage); return ok }) {
		return fakeCall("tool_search", map[string]any{"query": name}), nil
	}
	args := map[string]any{}
	if hasArgs {
		if err := json.Unmarshal([]byte(argsText), &args); err != nil {
			return ai.AssistantMessage{}, fmt.Errorf("faux/tool-retry requires JSON arguments")
		}
	}
	blocks := ai.FauxContentBlocks{}
	for range calls {
		blocks = append(blocks, ai.FauxToolCall(name, args, nil))
	}
	return ai.FauxAssistantMessage(blocks, ai.FauxAssistantMessageOptions{StopReason: "toolUse"}), nil
}

// answerTextPrefix starts the input of an answer to a Question.
const answerTextPrefix = "Answer to: "

func fakeUserText(m ai.UserMessage) string {
	switch c := m.Content.(type) {
	case ai.UserText:
		return string(c)
	case ai.UserContentBlocks:
		return ai.ContentText(c, "")
	}
	return ""
}

func lastUserText(t ai.TranscriptContext) string {
	for i := t.Len() - 1; i >= 0; i-- {
		if m, ok := t.At(i).(ai.UserMessage); ok {
			switch c := m.Content.(type) {
			case ai.UserText:
				return string(c)
			case ai.UserContentBlocks:
				return ai.ContentText(c, "")
			}
		}
	}
	return ""
}
func fakeSection(t ai.TranscriptContext, key string) string {
	text := ""
	for _, message := range t.Messages() {
		if m, ok := message.(ai.SystemMessage); ok {
			for _, section := range m.Sections {
				if section.Name == key {
					text = ""
					if section.Value != nil {
						text = *section.Value
					}
				}
			}
		}
	}
	return text
}
func fakeExposed(t ai.TranscriptContext, name string) bool {
	exposed := false
	for _, message := range t.Messages() {
		if m, ok := message.(ai.SystemMessage); ok {
			for _, tool := range m.ToolsRemoved {
				if tool.Name == name {
					exposed = false
				}
			}
			for _, tool := range m.ToolsAdded {
				if tool.Name == name {
					exposed = true
				}
			}
		}
	}
	return exposed
}

// fakeUnwrapTaskWake extracts the inner command text from a frozen timeline_entry
// Task wake so faux/tool can exercise tool calls inside a steered delivery turn.
func fakeUnwrapTaskWake(text string) string {
	if strings.HasPrefix(text, "Task wake: ") {
		if _, rest, ok := strings.Cut(text, "\n\n"); ok {
			text = rest
		}
	}
	if !strings.HasPrefix(text, "{") {
		return text
	}
	var payload struct {
		Items []struct {
			Reason string `json:"reason"`
			Output string `json:"output"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(text), &payload); err != nil || len(payload.Items) == 0 {
		return text
	}
	last := payload.Items[len(payload.Items)-1]
	if last.Reason != "timeline_entry" || last.Output == "" {
		return text
	}
	out := last.Output
	if strings.HasPrefix(out, "Owner wrote on Task ") {
		if _, body, ok := strings.Cut(out, "\n"); ok {
			return body
		}
	}
	if strings.HasPrefix(out, "<task-entry ") && strings.HasSuffix(out, "</task-entry>") {
		if _, rest, ok := strings.Cut(out, ">"); ok {
			return html.UnescapeString(strings.TrimSuffix(rest, "</task-entry>"))
		}
	}
	return out
}

func fakeBashCommand(text string) string {
	if !strings.HasPrefix(text, "Chats since the previous dream") {
		return text
	}
	lines := []string{}
	for line := range strings.SplitSeq(text, "\n") {
		if strings.HasPrefix(line, "{") {
			lines = append(lines, "'"+strings.ReplaceAll(line, "'", "'\\''")+"'")
		}
	}
	return "printf '%s\\n' " + strings.Join(lines, " ") + " >> \"$DEX_DATA_DIR/memory/dreams.md\" && echo dreamed"
}
