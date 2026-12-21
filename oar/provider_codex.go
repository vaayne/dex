package oar

import (
	"encoding/json"
	"fmt"
	"strings"
)

// CodexProjectionState is the pure fold state of the original Codex
// app-server notification projection (runtimes/codex/projection.ts).
type CodexProjectionState struct {
	RootThreadID    string
	Compacting      bool
	lastErrorDetail string
	retries         map[string]int
	messages        map[string]codexMessage
	Subagents       map[string]codexSubagent
	Edges           []SessionEdge
}

type codexSubagent struct {
	parent string
	path   string
	ended  bool
}

type codexMessage struct {
	threadID  string
	turnID    string
	phase     string
	streamed  bool
	completed bool
}

// InitialCodexProjection opens projection state for one root thread.
func InitialCodexProjection(rootThreadID string) *CodexProjectionState {
	return &CodexProjectionState{
		RootThreadID: rootThreadID,
		retries:      map[string]int{},
		messages:     map[string]codexMessage{},
		Subagents:    map[string]codexSubagent{},
	}
}

var codexToolItemTypes = map[string]bool{
	"commandExecution": true, "fileChange": true, "mcpToolCall": true,
	"webSearch": true, "sleep": true, "collabAgentToolCall": true,
}

var codexNamedFailures = map[string]FailureClass{
	"unauthorized":          FailureAuth,
	"modelNotFound":         FailureModelUnavailable,
	"usageLimitExceeded":    FailureQuota,
	"rateLimitExceeded":     FailureRateLimited,
	"serverOverloaded":      FailureOverloaded,
	"internalServerError":   FailureProvider,
	"contextWindowExceeded": FailureInputTooLarge,
}

var codexTransportFailureVariants = []string{
	"httpConnectionFailed", "responseStreamConnectionFailed",
	"responseStreamDisconnected", "responseTooManyFailedAttempts",
}

var codexErrorCodes = map[string]FailureClass{
	"invalid_api_key": FailureAuth, "model_not_found": FailureModelUnavailable,
	"rate_limit_exceeded": FailureRateLimited, "insufficient_quota": FailureQuota,
	"organization_usage_limit_exceeded": FailureQuota, "usage_limit_reached": FailureQuota,
	"usage_not_included": FailureQuota, "credit_balance_exhausted": FailureBilling,
	"context_length_exceeded": FailureInputTooLarge, "server_is_overloaded": FailureOverloaded,
	"authentication_error": FailureAuth, "not_found_error": FailureModelUnavailable,
	"rate_limit_error": FailureRateLimited, "billing_error": FailureBilling,
	"overloaded_error": FailureOverloaded, "api_error": FailureProvider,
	"server_error": FailureProvider, "invalid_request_error": FailureInvalidRequest,
}

func failureFromStatus(status int) FailureClass {
	switch status {
	case 400:
		return FailureInvalidRequest
	case 401:
		return FailureAuth
	case 402:
		return FailureBilling
	case 404:
		return FailureModelUnavailable
	case 429:
		return FailureRateLimited
	case 503, 529:
		return FailureOverloaded
	}
	if status >= 500 && status < 600 {
		return FailureProvider
	}
	return FailureUnknown
}

func failureFromErrorBody(text string) FailureClass {
	var body map[string]any
	if json.Unmarshal([]byte(text), &body) != nil {
		return FailureUnknown
	}
	errObj := asMap(body["error"])
	if errObj == nil {
		return FailureUnknown
	}
	if code := asString(errObj["code"]); code != "" {
		if class, ok := codexErrorCodes[code]; ok {
			return class
		}
	}
	kind := asString(errObj["type"])
	if class, ok := codexErrorCodes[kind]; ok {
		return class
	}
	return FailureUnknown
}

func codexFailure(reason string, turnError any) FailedTurn {
	errObj := asMap(turnError)
	message := asString(errObj["message"])
	const prefix = "Error running remote compact task: "
	body := strings.TrimPrefix(message, prefix)
	info := errObj["codexErrorInfo"]
	failure := FailureUnknown
	status := (*int)(nil)
	switch v := info.(type) {
	case string:
		if class, ok := codexNamedFailures[v]; ok {
			failure = class
		} else if v == "other" {
			if body != "" {
				failure = failureFromErrorBody(body)
			}
		}
	case map[string]any:
		for _, variant := range codexTransportFailureVariants {
			sub := asMap(v[variant])
			if sub == nil {
				continue
			}
			if n, ok := sub["httpStatusCode"].(float64); ok {
				status = new(int)
				*status = int(n)
				failure = failureFromStatus(*status)
				break
			}
		}
	}
	return FailedTurn{Kind: "failed", Failure: failure, Reason: reason, Status: status}
}

func codexOutcomeFromTurn(p *CodexProjectionState, _ string, turn map[string]any) TurnOutcome {
	status := asString(turn["status"])
	switch status {
	case "interrupted":
		return TurnOutcome{Kind: "aborted"}
	case "completed":
		return TurnOutcome{Kind: "completed"}
	default:
		word := status
		if word == "" {
			word = "unknown"
		}
		reason := word
		if p.lastErrorDetail != "" {
			reason = word + ": " + p.lastErrorDetail
		}
		failed := codexFailure(reason, turn["error"])
		out := TurnOutcome{Kind: "failed", Failure: failed.Failure, Reason: failed.Reason, Status: failed.Status, Credential: failed.Credential}
		if failed.Failure == FailureQuota && failed.ResetsAt != "" {
			out.ResetsAt = failed.ResetsAt
		}
		return out
	}
}

func rawJSONString(s string) json.RawMessage { return marshalRaw(s) }

func codexModelAndEffort(model, effort any, clearOnNull bool) []EventBody {
	var events []EventBody
	if s, ok := model.(string); ok && s != "" {
		events = append(events, EventBody{Kind: "model", Model: s})
	}
	switch v := effort.(type) {
	case string:
		if v != "" {
			events = append(events, EventBody{Kind: "effort", Effort: rawJSONString(v)})
		}
	case nil:
		if clearOnNull {
			events = append(events, EventBody{Kind: "effort", Effort: json.RawMessage("null")})
		}
	}
	return events
}

func codexItemInput(item map[string]any) string {
	switch asString(item["type"]) {
	case "commandExecution":
		return asString(item["command"])
	case "fileChange":
		if changes, ok := item["changes"]; ok {
			return string(marshalRaw(changes))
		}
	case "mcpToolCall":
		if args, ok := item["arguments"]; ok {
			return string(marshalRaw(args))
		}
	case "collabAgentToolCall":
		if item["tool"] != nil || item["prompt"] != nil {
			return string(marshalRaw(map[string]any{"tool": item["tool"], "prompt": item["prompt"]}))
		}
	case "webSearch":
		return asString(item["query"])
	case "sleep":
		if n, ok := item["durationMs"]; ok {
			return string(marshalRaw(map[string]any{"durationMs": n}))
		}
	}
	return ""
}

func codexToolTextParts(value any) []ToolOutputPart {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var out []ToolOutputPart
	for _, raw := range list {
		part := asMap(raw)
		if part == nil {
			continue
		}
		switch asString(part["type"]) {
		case "text":
			out = append(out, ToolOutputPart{Type: "text", Text: asString(part["text"])})
		case "image":
			out = append(out, ToolOutputPart{Type: "image", MediaType: asString(part["mimeType"]), Data: asString(part["data"])})
		default:
			out = append(out, ToolOutputPart{Type: "other", Value: marshalRaw(part)})
		}
	}
	return out
}

func codexToolContent(item map[string]any) []ToolOutputPart {
	switch asString(item["type"]) {
	case "commandExecution":
		if out := asString(item["aggregatedOutput"]); out != "" {
			return []ToolOutputPart{{Type: "text", Text: out}}
		}
		if st := asString(item["status"]); st != "" {
			return []ToolOutputPart{{Type: "text", Text: st}}
		}
	case "fileChange":
		if st := asString(item["status"]); st != "" {
			return []ToolOutputPart{{Type: "text", Text: st}}
		}
	case "mcpToolCall":
		if errObj := asMap(item["error"]); errObj != nil {
			if msg := asString(errObj["message"]); msg != "" {
				return []ToolOutputPart{{Type: "text", Text: "error: " + msg}}
			}
		}
		if result := asMap(item["result"]); result != nil {
			if parts := codexToolTextParts(result["content"]); len(parts) > 0 {
				return parts
			}
			return []ToolOutputPart{{Type: "other", Value: marshalRaw(result)}}
		}
	case "webSearch":
		if results, ok := item["results"]; ok {
			return []ToolOutputPart{{Type: "other", Value: marshalRaw(results)}}
		}
	}
	return nil
}

var codexChangeKinds = map[string]string{"add": "added", "update": "modified", "delete": "deleted"}

func codexFileChanges(item map[string]any) []FileChange {
	if asString(item["type"]) != "fileChange" || asString(item["status"]) != "completed" {
		return nil
	}
	changes, _ := item["changes"].([]any)
	var out []FileChange
	for _, value := range changes {
		entry := asMap(value)
		path := asString(entry["path"])
		if path == "" {
			continue
		}
		kind := "unknown"
		var moveTo string
		if native := asMap(entry["kind"]); native != nil {
			if mapped, ok := codexChangeKinds[asString(native["type"])]; ok {
				kind = mapped
			}
			moveTo = asString(native["move_path"])
		}
		change := FileChange{Path: path, Kind: kind}
		if kind == "modified" && moveTo != "" {
			change.MoveTo = moveTo
		}
		out = append(out, change)
	}
	return out
}

func codexToolEnd(item map[string]any, itemID string) EventBody {
	event := EventBody{Kind: "tool_call_ended", CallID: itemID}
	if content := codexToolContent(item); len(content) > 0 {
		event.Content = marshalRaw(content)
	}
	switch asString(item["status"]) {
	case "completed":
		event.Result = "ok"
	case "failed":
		event.Result = "failed"
	}
	if asString(item["type"]) == "commandExecution" {
		if raw, ok := item["exitCode"]; ok {
			event.ExitCode = marshalRaw(raw)
		}
	}
	if changes := codexFileChanges(item); len(changes) > 0 {
		event.FileChanges = changes
	}
	return event
}

func codexToolViews(method string, item map[string]any) []EventBody {
	itemType := asString(item["type"])
	if item == nil || !codexToolItemTypes[itemType] {
		return nil
	}
	itemID := asString(item["id"])
	if itemID == "" {
		itemID = "unknown"
	}
	if method == "item/started" {
		event := EventBody{Kind: "tool_call_started", CallID: itemID, Tool: itemType}
		if input := codexItemInput(item); input != "" {
			event.Input = input
		}
		if itemType == "mcpToolCall" {
			event.Server = asString(item["server"])
			event.ToolName = asString(item["tool"])
		}
		return []EventBody{event}
	}
	return []EventBody{codexToolEnd(item, itemID)}
}

func codexReasoningContent(item map[string]any) *ReasoningContent {
	if asString(item["type"]) != "reasoning" {
		return nil
	}
	texts := func(value any) []string {
		list, ok := value.([]any)
		if !ok {
			return nil
		}
		var out []string
		for _, part := range list {
			if text := asString(asMap(part)["text"]); text != "" {
				out = append(out, text)
			}
		}
		return out
	}
	parts := append(texts(item["summary"]), texts(item["content"])...)
	if len(parts) > 0 {
		return &ReasoningContent{Kind: "text", Text: strings.Join(parts, "\n")}
	}
	if asString(item["encrypted_content"]) != "" {
		return &ReasoningContent{Kind: "redacted"}
	}
	return &ReasoningContent{Kind: "empty"}
}

func codexGoal(params map[string]any) (json.RawMessage, bool) {
	goal := asMap(params["goal"])
	if goal == nil || asString(goal["objective"]) == "" || asString(goal["status"]) == "" {
		return nil, false
	}
	snapshot := GoalSnapshot{Objective: asString(goal["objective"]), Status: asString(goal["status"])}
	if budget, ok := goal["tokenBudget"]; ok {
		if n, ok := budget.(float64); ok {
			v := int64(n)
			snapshot.TokenBudget = &v
		}
	}
	for key, target := range map[string]**int64{"tokensUsed": &snapshot.TokensUsed, "timeUsedSeconds": &snapshot.TimeUsedSeconds, "createdAt": &snapshot.CreatedAt, "updatedAt": &snapshot.UpdatedAt} {
		if n, ok := goal[key].(float64); ok {
			v := int64(n)
			*target = &v
		}
	}
	return marshalRaw(snapshot), true
}

func codexTokenUsage(params map[string]any) *UsageReport {
	tokenUsage := asMap(params["tokenUsage"])
	total := asMap(tokenUsage["total"])
	if total == nil {
		return nil
	}
	input, okIn := total["inputTokens"].(float64)
	output, okOut := total["outputTokens"].(float64)
	if !okIn || !okOut {
		return nil
	}
	tokens := &TokenTotals{Input: int64(input), Output: int64(output)}
	if n, ok := total["cachedInputTokens"].(float64); ok {
		v := int64(n)
		tokens.CacheRead = &v
	}
	if n, ok := total["cacheWriteInputTokens"].(float64); ok {
		v := int64(n)
		tokens.CacheWrite = &v
	}
	if n, ok := total["reasoningOutputTokens"].(float64); ok {
		v := int64(n)
		tokens.Reasoning = &v
	}
	report := &UsageReport{Tokens: tokens}
	if last := asMap(tokenUsage["last"]); last != nil {
		li, okIn := last["inputTokens"].(float64)
		lo, okOut := last["outputTokens"].(float64)
		if okIn && okOut && total != nil {
			// `last` is the most recent model call, the context reading.
			context := &ContextUsage{}
			if window, ok := params["modelContextWindow"].(float64); ok {
				w := int64(window)
				context.ContextWindow = &w
				used := int64(li + lo)
				context.Tokens = &used
			}
			if context.ContextWindow != nil {
				report.Context = context
			}
		}
	}
	return report
}

func codexMessageText(item map[string]any) string {
	if text := asString(item["text"]); text != "" {
		return text
	}
	if parts, ok := item["content"].([]any); ok {
		var b strings.Builder
		for _, entry := range parts {
			part := asMap(entry)
			kind := asString(part["type"])
			if kind == "text" || kind == "outputText" {
				b.WriteString(asString(part["text"]))
			}
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	return asString(item["text"])
}

func codexTaskViews(item map[string]any) []EventBody {
	taskID := asString(item["agentThreadId"])
	if asString(item["type"]) != "subAgentActivity" || taskID == "" {
		return nil
	}
	switch asString(item["kind"]) {
	case "started":
		event := EventBody{Kind: "task_started", TaskID: taskID, TaskType: TaskTypeAgent, NativeType: "subAgent",
			ChildSessionID: taskID, Background: new(true)}
		if model := asString(item["model"]); model != "" {
			event.Model = model
		}
		if path := asString(item["agentPath"]); path != "" {
			event.Description = path
		}
		if id := asString(item["id"]); id != "" {
			event.ToolCallID = id
		}
		return []EventBody{event}
	case "completed":
		return []EventBody{{Kind: "task_ended", TaskID: taskID, Status: string(TaskCompleted)}}
	case "interrupted":
		return []EventBody{{Kind: "task_ended", TaskID: taskID, Status: string(TaskStopped)}}
	}
	return nil
}

func (p *CodexProjectionState) aboutOwnChild(reporter string, item map[string]any) bool {
	if asString(item["type"]) != "subAgentActivity" {
		return true
	}
	child := asString(item["agentThreadId"])
	if child == "" {
		child = asString(item["id"])
	}
	if known, ok := p.Subagents[child]; ok {
		return known.parent == reporter
	}
	path := asString(item["agentPath"])
	if path == "" || child == p.RootThreadID {
		return false
	}
	slash := strings.LastIndex(path, "/")
	if slash <= 0 {
		return false
	}
	parentPath := path[:slash]
	if parentPath == "/root" {
		return reporter == p.RootThreadID
	}
	for id, thread := range p.Subagents {
		if thread.path == parentPath {
			return id == reporter
		}
	}
	return false
}

func (p *CodexProjectionState) collabEdges(reporter string, item map[string]any) {
	itemType := asString(item["type"])
	isCollab := itemType == "collabAgentToolCall" || itemType == "collabToolCall" || itemType == "subAgentActivity"
	if !isCollab {
		return
	}
	if itemType == "subAgentActivity" && !p.aboutOwnChild(reporter, item) {
		return
	}
	parent := asString(item["senderThreadId"])
	if parent == "" {
		parent = reporter
	}
	children := asStringSlice(item["receiverThreadIds"])
	if id := asString(item["agentThreadId"]); id != "" {
		children = append(children, id)
	}
	for _, child := range children {
		if child == "" || child == parent {
			continue
		}
		p.Edges = append(p.Edges, SessionEdge{Parent: parent, Child: child, Via: "tool_call"})
	}
}

func (p *CodexProjectionState) nextSubagents(reporter, method string, item map[string]any) {
	if method == "turn/started" && reporter != p.RootThreadID {
		if existing, ok := p.Subagents[reporter]; ok && existing.ended {
			existing.ended = false
			p.Subagents[reporter] = existing
		}
		return
	}
	if (method != "item/started" && method != "item/completed") || asString(item["type"]) != "subAgentActivity" {
		return
	}
	child := asString(item["agentThreadId"])
	if child == "" {
		return
	}
	existing, known := p.Subagents[child]
	path := asString(item["agentPath"])
	if path == "" {
		path = existing.path
	}
	entry := codexSubagent{parent: reporter, path: path}
	if asString(item["kind"]) == "started" {
		if known && !existing.ended && existing.parent == reporter && existing.path == path {
			return
		}
		p.Subagents[child] = entry
		return
	}
	provenOwn := false
	if known {
		provenOwn = existing.parent == reporter
	} else {
		provenOwn = p.aboutOwnChild(reporter, item)
	}
	if !provenOwn {
		return
	}
	if method == "item/completed" {
		switch asString(item["kind"]) {
		case "completed", "interrupted":
			entry.ended = true
			if known {
				entry.parent = existing.parent
			}
			p.Subagents[child] = entry
		}
		return
	}
	if asString(item["kind"]) == "interacted" && !known {
		entry.ended = true
		p.Subagents[child] = entry
	}
}

// FoldNotification maps one Codex app-server notification to a frame body
// (native payload verbatim plus oar events) and updates projection state.
func (p *CodexProjectionState) FoldNotification(method string, raw json.RawMessage) FrameBody {
	params := decodeParams(raw)
	reported := asString(params["threadId"])
	if method == "thread/started" {
		if id := asString(asMap(params["thread"])["id"]); id != "" {
			reported = id
		}
	}
	threadID := reported
	if threadID == "" {
		threadID = p.RootThreadID
	}
	events := p.messageEvents(threadID, method, params)
	if method == "turn/started" && threadID != p.RootThreadID {
		if existing, ok := p.Subagents[threadID]; ok && existing.ended {
			events = append(events, EventBody{Kind: "task_updated", TaskID: threadID, Status: string(TaskRunning)})
		}
	}
	events = append(events, p.viewEvents(threadID, method, params)...)
	spanID := asString(params["turnId"])
	if spanID == "" {
		spanID = asString(asMap(params["turn"])["id"])
	}
	body := FrameBody{Type: method, Native: rawCopy(raw), Events: events}
	if body.Events == nil {
		body.Events = []EventBody{}
	}
	_ = spanID // span identity travels on the record envelope; native keeps the ids.
	if method == "error" {
		detail := codexErrorDetail(params)
		if detail != "" {
			p.lastErrorDetail = detail
		}
		if willRetry, _ := params["willRetry"].(bool); willRetry {
			p.retries[threadID]++
		}
	}
	if method == "turn/completed" {
		delete(p.retries, threadID)
		if threadID == p.RootThreadID {
			p.lastErrorDetail = ""
		}
	}
	if item := asMap(params["item"]); item != nil && asString(item["type"]) == "contextCompaction" && threadID == p.RootThreadID {
		switch method {
		case "item/started":
			p.Compacting = true
		case "item/completed":
			p.Compacting = false
		}
	}
	if method == "thread/compacted" && threadID == p.RootThreadID {
		p.Compacting = false
	}
	if method == "item/started" || method == "item/completed" {
		if item := asMap(params["item"]); item != nil {
			p.collabEdges(threadID, item)
		}
	}
	p.nextSubagents(threadID, method, asMap(params["item"]))
	return body
}

func codexErrorDetail(params map[string]any) string {
	errorObj := asMap(params["error"])
	message := asString(errorObj["message"])
	details := asString(errorObj["additionalDetails"])
	parts := make([]string, 0, 2)
	if message != "" {
		parts = append(parts, message)
	}
	if details != "" {
		parts = append(parts, details)
	}
	return strings.Join(parts, ": ")
}

func (p *CodexProjectionState) messageEvents(threadID, method string, params map[string]any) []EventBody {
	turnID := asString(params["turnId"])
	if method == "turn/completed" {
		ended := asString(asMap(params["turn"])["id"])
		for key, value := range p.messages {
			if value.threadID == threadID && (value.turnID == ended || value.turnID == "") {
				delete(p.messages, key)
			}
		}
		return nil
	}
	item := asMap(params["item"])
	delta := method == "item/agentMessage/delta"
	lifecycle := (method == "item/started" || method == "item/completed") && asString(item["type"]) == "agentMessage"
	if !delta && !lifecycle {
		return nil
	}
	messageID := asString(params["itemId"])
	if !delta {
		messageID = asString(item["id"])
	}
	key := ""
	if messageID != "" {
		key = fmt.Sprintf("%s\x00%s\x00%s", threadID, turnID, messageID)
	}
	known, hasKnown := p.messages[key]
	phase := ""
	if delta {
		phase = known.phase
	} else if item != nil {
		phase = asString(item["phase"])
	}
	var events []EventBody
	var text string
	hasText := false
	if delta {
		text = asString(params["delta"])
		hasText = true
	} else if method == "item/completed" && !known.streamed && !known.completed && item != nil {
		t := codexMessageText(item)
		if t != "" {
			text = t
			hasText = true
		}
	}
	if hasText && (delta || text != "") {
		event := EventBody{Kind: "text_delta", Text: text, MessageID: messageID, Phase: phase}
		events = append(events, event)
	} else if method == "item/completed" && known.streamed && !known.completed && phase != "" && phase != known.phase {
		events = append(events, EventBody{Kind: "text_delta", Text: "", MessageID: messageID, Phase: phase})
	}
	if key != "" {
		next := codexMessage{threadID: threadID, turnID: turnID, phase: phase}
		if hasKnown {
			next.streamed = known.streamed
			next.completed = known.completed
		}
		if delta && text != "" {
			next.streamed = true
		}
		if method == "item/completed" {
			next.completed = true
		}
		p.messages[key] = next
	}
	return events
}

func (p *CodexProjectionState) viewEvents(threadID, method string, params map[string]any) []EventBody {
	switch method {
	case "error":
		willRetry, _ := params["willRetry"].(bool)
		if !willRetry {
			return nil
		}
		event := EventBody{Kind: "retry", Attempt: new(p.retries[threadID] + 1)}
		if reason := codexErrorDetail(params); reason != "" {
			event.Reason = reason
		}
		return []EventBody{event}
	case "mcpServer/startupStatus/updated":
		name := asString(params["name"])
		if name == "" || asString(params["threadId"]) == "" {
			return nil
		}
		switch asString(params["status"]) {
		case "starting":
			return []EventBody{{Kind: "mcp_server_startup", Server: name, Status: "pending"}}
		case "ready", "failed", "cancelled":
			return []EventBody{{Kind: "mcp_server_startup", Server: name, Status: asString(params["status"])}}
		}
	case "thread/started":
		thread := asMap(params["thread"])
		if threadID == p.RootThreadID || asString(thread["id"]) != threadID {
			return nil
		}
		return codexModelAndEffort(thread["model"], thread["reasoningEffort"], false)
	case "thread/goal/updated":
		goal, ok := codexGoal(params)
		if !ok {
			return nil
		}
		return []EventBody{{Kind: "goal_changed", Goal: goal}}
	case "thread/goal/cleared":
		return []EventBody{{Kind: "goal_changed", Goal: json.RawMessage("null")}}
	case "turn/started":
		return []EventBody{{Kind: "turn_active"}}
	case "item/commandExecution/outputDelta":
		itemID := asString(params["itemId"])
		if itemID == "" {
			return nil
		}
		return []EventBody{{Kind: "tool_call_progress", CallID: itemID, OutputDelta: asString(params["delta"])}}
	case "thread/compacted":
		if p.Compacting {
			return []EventBody{{Kind: "compaction_ended", Outcome: rawJSONString("completed")}}
		}
	case "rawResponseItem/completed":
		if content := codexReasoningContent(asMap(params["item"])); content != nil {
			return []EventBody{{Kind: "reasoning", Content: marshalRaw(content)}}
		}
	case "item/started":
		item := asMap(params["item"])
		if item == nil {
			return nil
		}
		if asString(item["type"]) == "userMessage" {
			if content, ok := item["content"].([]any); ok {
				var b strings.Builder
				for _, entry := range content {
					part := asMap(entry)
					if asString(part["type"]) == "text" {
						b.WriteString(asString(part["text"]))
					}
				}
				return []EventBody{{Kind: "user_message", Input: b.String(), Evidence: "turn_item",
					InputID: asString(item["clientId"]), NativeMessageID: asString(item["id"]), TurnID: asString(params["turnId"])}}
			}
			return nil
		}
		if asString(item["type"]) == "contextCompaction" {
			return []EventBody{{Kind: "compaction_started"}}
		}
		return codexToolViews(method, item)
	case "item/completed":
		item := asMap(params["item"])
		if item == nil {
			return nil
		}
		if asString(item["type"]) == "contextCompaction" {
			return []EventBody{{Kind: "compaction_ended", Outcome: rawJSONString("completed")}}
		}
		if asString(item["type"]) == "subAgentActivity" {
			if p.aboutOwnChild(threadID, item) {
				return codexTaskViews(item)
			}
			return nil
		}
		return codexToolViews(method, item)
	case "turn/completed":
		turn := asMap(params["turn"])
		outcome := codexOutcomeFromTurn(p, threadID, turn)
		event := EventBody{Kind: "turn_ended", Outcome: marshalRaw(outcome)}
		if threadID == p.RootThreadID {
			if turnID := asString(turn["id"]); turnID != "" {
				event.ForkAnchor = turnID
			}
		}
		return []EventBody{event}
	case "thread/tokenUsage/updated":
		if usage := codexTokenUsage(params); usage != nil {
			return []EventBody{{Kind: "usage", Usage: usage}}
		}
	case "thread/settings/updated":
		settings := asMap(params["threadSettings"])
		var events []EventBody
		if tier := asString(settings["serviceTier"]); tier != "" {
			events = append(events, EventBody{Kind: "service_tier", ServiceTier: tier})
		}
		return append(events, codexModelAndEffort(settings["model"], settings["effort"], true)...)
	}
	return nil
}
