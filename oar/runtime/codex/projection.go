package codex

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
	"github.com/vaayne/dex/oar/session"
)

// ProjectionState is the pure fold state of the original Codex
// app-server notification projection (runtimes/codex/projection.ts).
type ProjectionState struct {
	RootThreadID    string
	Compacting      bool
	lastErrorDetail string
	retries         map[string]int
	messages        map[string]codexMessage
	Subagents       map[string]codexSubagent
	Edges           []contract.SessionEdge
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

// InitialProjection opens projection state for one root thread.
func InitialProjection(rootThreadID string) *ProjectionState {
	return &ProjectionState{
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

var codexNamedFailures = map[string]contract.FailureClass{
	"unauthorized":          contract.FailureAuth,
	"modelNotFound":         contract.FailureModelUnavailable,
	"usageLimitExceeded":    contract.FailureQuota,
	"rateLimitExceeded":     contract.FailureRateLimited,
	"serverOverloaded":      contract.FailureOverloaded,
	"internalServerError":   contract.FailureProvider,
	"contextWindowExceeded": contract.FailureInputTooLarge,
}

var codexTransportFailureVariants = []string{
	"httpConnectionFailed", "responseStreamConnectionFailed",
	"responseStreamDisconnected", "responseTooManyFailedAttempts",
}

var codexErrorCodes = map[string]contract.FailureClass{
	"invalid_api_key": contract.FailureAuth, "model_not_found": contract.FailureModelUnavailable,
	"rate_limit_exceeded": contract.FailureRateLimited, "insufficient_quota": contract.FailureQuota,
	"organization_usage_limit_exceeded": contract.FailureQuota, "usage_limit_reached": contract.FailureQuota,
	"usage_not_included": contract.FailureQuota, "credit_balance_exhausted": contract.FailureBilling,
	"context_length_exceeded": contract.FailureInputTooLarge, "server_is_overloaded": contract.FailureOverloaded,
	"authentication_error": contract.FailureAuth, "not_found_error": contract.FailureModelUnavailable,
	"rate_limit_error": contract.FailureRateLimited, "billing_error": contract.FailureBilling,
	"overloaded_error": contract.FailureOverloaded, "api_error": contract.FailureProvider,
	"server_error": contract.FailureProvider, "invalid_request_error": contract.FailureInvalidRequest,
}

func failureFromStatus(status int) contract.FailureClass {
	switch status {
	case 400:
		return contract.FailureInvalidRequest
	case 401:
		return contract.FailureAuth
	case 402:
		return contract.FailureBilling
	case 404:
		return contract.FailureModelUnavailable
	case 429:
		return contract.FailureRateLimited
	case 503, 529:
		return contract.FailureOverloaded
	}
	if status >= 500 && status < 600 {
		return contract.FailureProvider
	}
	return contract.FailureUnknown
}

func failureFromErrorBody(text string) contract.FailureClass {
	var body map[string]any
	if json.Unmarshal([]byte(text), &body) != nil {
		return contract.FailureUnknown
	}
	errObj := jsonx.Map(body["error"])
	if errObj == nil {
		return contract.FailureUnknown
	}
	if code := jsonx.String(errObj["code"]); code != "" {
		if class, ok := codexErrorCodes[code]; ok {
			return class
		}
	}
	kind := jsonx.String(errObj["type"])
	if class, ok := codexErrorCodes[kind]; ok {
		return class
	}
	return contract.FailureUnknown
}

func codexFailure(reason string, turnError any) contract.FailedTurn {
	errObj := jsonx.Map(turnError)
	message := jsonx.String(errObj["message"])
	const prefix = "Error running remote compact task: "
	body := strings.TrimPrefix(message, prefix)
	info := errObj["codexErrorInfo"]
	failure := contract.FailureUnknown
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
			sub := jsonx.Map(v[variant])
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
	return contract.FailedTurn{Kind: "failed", Failure: failure, Reason: reason, Status: status}
}

func codexOutcomeFromTurn(p *ProjectionState, _ string, turn map[string]any) contract.TurnOutcome {
	status := jsonx.String(turn["status"])
	switch status {
	case "interrupted":
		return contract.TurnOutcome{Kind: "aborted"}
	case "completed":
		return contract.TurnOutcome{Kind: "completed"}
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
		out := contract.TurnOutcome{Kind: "failed", Failure: failed.Failure, Reason: failed.Reason, Status: failed.Status, Credential: failed.Credential}
		if failed.Failure == contract.FailureQuota && failed.ResetsAt != "" {
			out.ResetsAt = failed.ResetsAt
		}
		return out
	}
}

func rawJSONString(s string) json.RawMessage { return jsonx.Marshal(s) }

func codexModelAndEffort(model, effort any, clearOnNull bool) []contract.EventBody {
	var events []contract.EventBody
	if s, ok := model.(string); ok && s != "" {
		events = append(events, contract.EventBody{Kind: "model", Model: s})
	}
	switch v := effort.(type) {
	case string:
		if v != "" {
			events = append(events, contract.EventBody{Kind: "effort", Effort: rawJSONString(v)})
		}
	case nil:
		if clearOnNull {
			events = append(events, contract.EventBody{Kind: "effort", Effort: json.RawMessage("null")})
		}
	}
	return events
}

func codexItemInput(item map[string]any) string {
	switch jsonx.String(item["type"]) {
	case "commandExecution":
		return jsonx.String(item["command"])
	case "fileChange":
		if changes, ok := item["changes"]; ok {
			return string(jsonx.Marshal(changes))
		}
	case "mcpToolCall":
		if args, ok := item["arguments"]; ok {
			return string(jsonx.Marshal(args))
		}
	case "collabAgentToolCall":
		if item["tool"] != nil || item["prompt"] != nil {
			return string(jsonx.Marshal(map[string]any{"tool": item["tool"], "prompt": item["prompt"]}))
		}
	case "webSearch":
		return jsonx.String(item["query"])
	case "sleep":
		if n, ok := item["durationMs"]; ok {
			return string(jsonx.Marshal(map[string]any{"durationMs": n}))
		}
	}
	return ""
}

func codexToolTextParts(value any) []contract.ToolOutputPart {
	list, ok := value.([]any)
	if !ok {
		return nil
	}
	var out []contract.ToolOutputPart
	for _, raw := range list {
		part := jsonx.Map(raw)
		if part == nil {
			continue
		}
		switch jsonx.String(part["type"]) {
		case "text":
			out = append(out, contract.ToolOutputPart{Type: "text", Text: jsonx.String(part["text"])})
		case "image":
			out = append(out, contract.ToolOutputPart{Type: "image", MediaType: jsonx.String(part["mimeType"]), Data: jsonx.String(part["data"])})
		default:
			out = append(out, contract.ToolOutputPart{Type: "other", Value: jsonx.Marshal(part)})
		}
	}
	return out
}

func codexToolContent(item map[string]any) []contract.ToolOutputPart {
	switch jsonx.String(item["type"]) {
	case "commandExecution":
		if out := jsonx.String(item["aggregatedOutput"]); out != "" {
			return []contract.ToolOutputPart{{Type: "text", Text: out}}
		}
		if st := jsonx.String(item["status"]); st != "" {
			return []contract.ToolOutputPart{{Type: "text", Text: st}}
		}
	case "fileChange":
		if st := jsonx.String(item["status"]); st != "" {
			return []contract.ToolOutputPart{{Type: "text", Text: st}}
		}
	case "mcpToolCall":
		if errObj := jsonx.Map(item["error"]); errObj != nil {
			if msg := jsonx.String(errObj["message"]); msg != "" {
				return []contract.ToolOutputPart{{Type: "text", Text: "error: " + msg}}
			}
		}
		if result := jsonx.Map(item["result"]); result != nil {
			if parts := codexToolTextParts(result["content"]); len(parts) > 0 {
				return parts
			}
			return []contract.ToolOutputPart{{Type: "other", Value: jsonx.Marshal(result)}}
		}
	case "webSearch":
		if results, ok := item["results"]; ok {
			return []contract.ToolOutputPart{{Type: "other", Value: jsonx.Marshal(results)}}
		}
	}
	return nil
}

var codexChangeKinds = map[string]string{"add": "added", "update": "modified", "delete": "deleted"}

func codexFileChanges(item map[string]any) []contract.FileChange {
	if jsonx.String(item["type"]) != "fileChange" || jsonx.String(item["status"]) != "completed" {
		return nil
	}
	changes, _ := item["changes"].([]any)
	var out []contract.FileChange
	for _, value := range changes {
		entry := jsonx.Map(value)
		path := jsonx.String(entry["path"])
		if path == "" {
			continue
		}
		kind := "unknown"
		var moveTo string
		if native := jsonx.Map(entry["kind"]); native != nil {
			if mapped, ok := codexChangeKinds[jsonx.String(native["type"])]; ok {
				kind = mapped
			}
			moveTo = jsonx.String(native["move_path"])
		}
		change := contract.FileChange{Path: path, Kind: kind}
		if kind == "modified" && moveTo != "" {
			change.MoveTo = moveTo
		}
		out = append(out, change)
	}
	return out
}

func codexToolEnd(item map[string]any, itemID string) contract.EventBody {
	event := contract.EventBody{Kind: "tool_call_ended", CallID: itemID}
	if content := codexToolContent(item); len(content) > 0 {
		event.Content = jsonx.Marshal(content)
	}
	switch jsonx.String(item["status"]) {
	case "completed":
		event.Result = "ok"
	case "failed":
		event.Result = "failed"
	}
	if jsonx.String(item["type"]) == "commandExecution" {
		if raw, ok := item["exitCode"]; ok {
			event.ExitCode = jsonx.Marshal(raw)
		}
	}
	if changes := codexFileChanges(item); len(changes) > 0 {
		event.FileChanges = changes
	}
	return event
}

func codexToolViews(method string, item map[string]any) []contract.EventBody {
	itemType := jsonx.String(item["type"])
	if item == nil || !codexToolItemTypes[itemType] {
		return nil
	}
	itemID := jsonx.String(item["id"])
	if itemID == "" {
		itemID = "unknown"
	}
	if method == "item/started" {
		event := contract.EventBody{Kind: "tool_call_started", CallID: itemID, Tool: itemType}
		if input := codexItemInput(item); input != "" {
			event.Input = input
		}
		if itemType == "mcpToolCall" {
			event.Server = jsonx.String(item["server"])
			event.ToolName = jsonx.String(item["tool"])
		}
		return []contract.EventBody{event}
	}
	return []contract.EventBody{codexToolEnd(item, itemID)}
}

func codexReasoningContent(item map[string]any) *contract.ReasoningContent {
	if jsonx.String(item["type"]) != "reasoning" {
		return nil
	}
	texts := func(value any) []string {
		list, ok := value.([]any)
		if !ok {
			return nil
		}
		var out []string
		for _, part := range list {
			if text := jsonx.String(jsonx.Map(part)["text"]); text != "" {
				out = append(out, text)
			}
		}
		return out
	}
	parts := append(texts(item["summary"]), texts(item["content"])...)
	if len(parts) > 0 {
		return &contract.ReasoningContent{Kind: "text", Text: strings.Join(parts, "\n")}
	}
	if jsonx.String(item["encrypted_content"]) != "" {
		return &contract.ReasoningContent{Kind: "redacted"}
	}
	return &contract.ReasoningContent{Kind: "empty"}
}

func codexGoal(params map[string]any) (json.RawMessage, bool) {
	goal := jsonx.Map(params["goal"])
	if goal == nil || jsonx.String(goal["objective"]) == "" || jsonx.String(goal["status"]) == "" {
		return nil, false
	}
	snapshot := contract.GoalSnapshot{Objective: jsonx.String(goal["objective"]), Status: jsonx.String(goal["status"])}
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
	return jsonx.Marshal(snapshot), true
}

func codexTokenUsage(params map[string]any) *contract.UsageReport {
	tokenUsage := jsonx.Map(params["tokenUsage"])
	total := jsonx.Map(tokenUsage["total"])
	if total == nil {
		return nil
	}
	input, okIn := total["inputTokens"].(float64)
	output, okOut := total["outputTokens"].(float64)
	if !okIn || !okOut {
		return nil
	}
	tokens := &contract.TokenTotals{Input: int64(input), Output: int64(output)}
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
	report := &contract.UsageReport{Tokens: tokens}
	if last := jsonx.Map(tokenUsage["last"]); last != nil {
		li, okIn := last["inputTokens"].(float64)
		lo, okOut := last["outputTokens"].(float64)
		if okIn && okOut && total != nil {
			// `last` is the most recent model call, the context reading.
			context := &contract.ContextUsage{}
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
	if text := jsonx.String(item["text"]); text != "" {
		return text
	}
	if parts, ok := item["content"].([]any); ok {
		var b strings.Builder
		for _, entry := range parts {
			part := jsonx.Map(entry)
			kind := jsonx.String(part["type"])
			if kind == "text" || kind == "outputText" {
				b.WriteString(jsonx.String(part["text"]))
			}
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	return jsonx.String(item["text"])
}

func codexTaskViews(item map[string]any) []contract.EventBody {
	taskID := jsonx.String(item["agentThreadId"])
	if jsonx.String(item["type"]) != "subAgentActivity" || taskID == "" {
		return nil
	}
	switch jsonx.String(item["kind"]) {
	case "started":
		event := contract.EventBody{Kind: "task_started", TaskID: taskID, TaskType: contract.TaskTypeAgent, NativeType: "subAgent",
			ChildSessionID: taskID, Background: new(true)}
		if model := jsonx.String(item["model"]); model != "" {
			event.Model = model
		}
		if path := jsonx.String(item["agentPath"]); path != "" {
			event.Description = path
		}
		if id := jsonx.String(item["id"]); id != "" {
			event.ToolCallID = id
		}
		return []contract.EventBody{event}
	case "completed":
		return []contract.EventBody{{Kind: "task_ended", TaskID: taskID, Status: string(contract.TaskCompleted)}}
	case "interrupted":
		return []contract.EventBody{{Kind: "task_ended", TaskID: taskID, Status: string(contract.TaskStopped)}}
	}
	return nil
}

func (p *ProjectionState) aboutOwnChild(reporter string, item map[string]any) bool {
	if jsonx.String(item["type"]) != "subAgentActivity" {
		return true
	}
	child := jsonx.String(item["agentThreadId"])
	if child == "" {
		child = jsonx.String(item["id"])
	}
	if known, ok := p.Subagents[child]; ok {
		return known.parent == reporter
	}
	path := jsonx.String(item["agentPath"])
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

func (p *ProjectionState) collabEdges(reporter string, item map[string]any) {
	itemType := jsonx.String(item["type"])
	isCollab := itemType == "collabAgentToolCall" || itemType == "collabToolCall" || itemType == "subAgentActivity"
	if !isCollab {
		return
	}
	if itemType == "subAgentActivity" && !p.aboutOwnChild(reporter, item) {
		return
	}
	parent := jsonx.String(item["senderThreadId"])
	if parent == "" {
		parent = reporter
	}
	children := jsonx.Strings(item["receiverThreadIds"])
	if id := jsonx.String(item["agentThreadId"]); id != "" {
		children = append(children, id)
	}
	for _, child := range children {
		if child == "" || child == parent {
			continue
		}
		p.Edges = append(p.Edges, contract.SessionEdge{Parent: parent, Child: child, Via: "tool_call"})
	}
}

func (p *ProjectionState) nextSubagents(reporter, method string, item map[string]any) {
	if method == "turn/started" && reporter != p.RootThreadID {
		if existing, ok := p.Subagents[reporter]; ok && existing.ended {
			existing.ended = false
			p.Subagents[reporter] = existing
		}
		return
	}
	if (method != "item/started" && method != "item/completed") || jsonx.String(item["type"]) != "subAgentActivity" {
		return
	}
	child := jsonx.String(item["agentThreadId"])
	if child == "" {
		return
	}
	existing, known := p.Subagents[child]
	path := jsonx.String(item["agentPath"])
	if path == "" {
		path = existing.path
	}
	entry := codexSubagent{parent: reporter, path: path}
	if jsonx.String(item["kind"]) == "started" {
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
		switch jsonx.String(item["kind"]) {
		case "completed", "interrupted":
			entry.ended = true
			if known {
				entry.parent = existing.parent
			}
			p.Subagents[child] = entry
		}
		return
	}
	if jsonx.String(item["kind"]) == "interacted" && !known {
		entry.ended = true
		p.Subagents[child] = entry
	}
}

// FoldNotification maps one Codex app-server notification to a frame body
// (native payload verbatim plus oar events) and updates projection state.
func (p *ProjectionState) FoldNotification(method string, raw json.RawMessage) contract.FrameBody {
	params := jsonx.DecodeParams(raw)
	reported := jsonx.String(params["threadId"])
	if method == "thread/started" {
		if id := jsonx.String(jsonx.Map(params["thread"])["id"]); id != "" {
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
			events = append(events, contract.EventBody{Kind: "task_updated", TaskID: threadID, Status: string(contract.TaskRunning)})
		}
	}
	events = append(events, p.viewEvents(threadID, method, params)...)
	spanID := jsonx.String(params["turnId"])
	if spanID == "" {
		spanID = jsonx.String(jsonx.Map(params["turn"])["id"])
	}
	body := contract.FrameBody{Type: method, Native: jsonx.Copy(raw), Events: events}
	if body.Events == nil {
		body.Events = []contract.EventBody{}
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
	if item := jsonx.Map(params["item"]); item != nil && jsonx.String(item["type"]) == "contextCompaction" && threadID == p.RootThreadID {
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
		if item := jsonx.Map(params["item"]); item != nil {
			p.collabEdges(threadID, item)
		}
	}
	p.nextSubagents(threadID, method, jsonx.Map(params["item"]))
	return body
}

func codexErrorDetail(params map[string]any) string {
	errorObj := jsonx.Map(params["error"])
	message := jsonx.String(errorObj["message"])
	details := jsonx.String(errorObj["additionalDetails"])
	parts := make([]string, 0, 2)
	if message != "" {
		parts = append(parts, message)
	}
	if details != "" {
		parts = append(parts, details)
	}
	return strings.Join(parts, ": ")
}

func (p *ProjectionState) messageEvents(threadID, method string, params map[string]any) []contract.EventBody {
	turnID := jsonx.String(params["turnId"])
	if method == "turn/completed" {
		ended := jsonx.String(jsonx.Map(params["turn"])["id"])
		for key, value := range p.messages {
			if value.threadID == threadID && (value.turnID == ended || value.turnID == "") {
				delete(p.messages, key)
			}
		}
		return nil
	}
	item := jsonx.Map(params["item"])
	delta := method == "item/agentMessage/delta"
	lifecycle := (method == "item/started" || method == "item/completed") && jsonx.String(item["type"]) == "agentMessage"
	if !delta && !lifecycle {
		return nil
	}
	messageID := jsonx.String(params["itemId"])
	if !delta {
		messageID = jsonx.String(item["id"])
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
		phase = jsonx.String(item["phase"])
	}
	var events []contract.EventBody
	var text string
	hasText := false
	if delta {
		text = jsonx.String(params["delta"])
		hasText = true
	} else if method == "item/completed" && !known.streamed && !known.completed && item != nil {
		t := codexMessageText(item)
		if t != "" {
			text = t
			hasText = true
		}
	}
	if hasText && (delta || text != "") {
		event := contract.EventBody{Kind: "text_delta", Text: text, MessageID: messageID, Phase: phase}
		events = append(events, event)
	} else if method == "item/completed" && known.streamed && !known.completed && phase != "" && phase != known.phase {
		events = append(events, contract.EventBody{Kind: "text_delta", Text: "", MessageID: messageID, Phase: phase})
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

func (p *ProjectionState) viewEvents(threadID, method string, params map[string]any) []contract.EventBody {
	switch method {
	case "error":
		willRetry, _ := params["willRetry"].(bool)
		if !willRetry {
			return nil
		}
		event := contract.EventBody{Kind: "retry", Attempt: new(p.retries[threadID] + 1)}
		if reason := codexErrorDetail(params); reason != "" {
			event.Reason = reason
		}
		return []contract.EventBody{event}
	case "mcpServer/startupStatus/updated":
		name := jsonx.String(params["name"])
		if name == "" || jsonx.String(params["threadId"]) == "" {
			return nil
		}
		switch jsonx.String(params["status"]) {
		case "starting":
			return []contract.EventBody{{Kind: "mcp_server_startup", Server: name, Status: "pending"}}
		case "ready", "failed", "cancelled":
			return []contract.EventBody{{Kind: "mcp_server_startup", Server: name, Status: jsonx.String(params["status"])}}
		}
	case "thread/started":
		thread := jsonx.Map(params["thread"])
		if threadID == p.RootThreadID || jsonx.String(thread["id"]) != threadID {
			return nil
		}
		return codexModelAndEffort(thread["model"], thread["reasoningEffort"], false)
	case "thread/goal/updated":
		goal, ok := codexGoal(params)
		if !ok {
			return nil
		}
		return []contract.EventBody{{Kind: "goal_changed", Goal: goal}}
	case "thread/goal/cleared":
		return []contract.EventBody{{Kind: "goal_changed", Goal: json.RawMessage("null")}}
	case "turn/started":
		return []contract.EventBody{{Kind: "turn_active"}}
	case "item/commandExecution/outputDelta":
		itemID := jsonx.String(params["itemId"])
		if itemID == "" {
			return nil
		}
		return []contract.EventBody{{Kind: "tool_call_progress", CallID: itemID, OutputDelta: jsonx.String(params["delta"])}}
	case "thread/compacted":
		if p.Compacting {
			return []contract.EventBody{{Kind: "compaction_ended", Outcome: rawJSONString("completed")}}
		}
	case "rawResponseItem/completed":
		if content := codexReasoningContent(jsonx.Map(params["item"])); content != nil {
			return []contract.EventBody{{Kind: "reasoning", Content: jsonx.Marshal(content)}}
		}
	case "item/started":
		item := jsonx.Map(params["item"])
		if item == nil {
			return nil
		}
		if jsonx.String(item["type"]) == "userMessage" {
			if content, ok := item["content"].([]any); ok {
				var b strings.Builder
				for _, entry := range content {
					part := jsonx.Map(entry)
					if jsonx.String(part["type"]) == "text" {
						b.WriteString(jsonx.String(part["text"]))
					}
				}
				return []contract.EventBody{{Kind: "user_message", Input: b.String(), Evidence: "turn_item",
					InputID: jsonx.String(item["clientId"]), NativeMessageID: jsonx.String(item["id"]), TurnID: jsonx.String(params["turnId"])}}
			}
			return nil
		}
		if jsonx.String(item["type"]) == "contextCompaction" {
			return []contract.EventBody{{Kind: "compaction_started"}}
		}
		return codexToolViews(method, item)
	case "item/completed":
		item := jsonx.Map(params["item"])
		if item == nil {
			return nil
		}
		if jsonx.String(item["type"]) == "contextCompaction" {
			return []contract.EventBody{{Kind: "compaction_ended", Outcome: rawJSONString("completed")}}
		}
		if jsonx.String(item["type"]) == "subAgentActivity" {
			if p.aboutOwnChild(threadID, item) {
				return codexTaskViews(item)
			}
			return nil
		}
		return codexToolViews(method, item)
	case "turn/completed":
		turn := jsonx.Map(params["turn"])
		outcome := codexOutcomeFromTurn(p, threadID, turn)
		event := contract.EventBody{Kind: "turn_ended", Outcome: jsonx.Marshal(outcome)}
		if threadID == p.RootThreadID {
			if turnID := jsonx.String(turn["id"]); turnID != "" {
				event.ForkAnchor = turnID
			}
		}
		return []contract.EventBody{event}
	case "thread/tokenUsage/updated":
		if usage := codexTokenUsage(params); usage != nil {
			return []contract.EventBody{{Kind: "usage", Usage: usage}}
		}
	case "thread/settings/updated":
		settings := jsonx.Map(params["threadSettings"])
		var events []contract.EventBody
		if tier := jsonx.String(settings["serviceTier"]); tier != "" {
			events = append(events, contract.EventBody{Kind: "service_tier", ServiceTier: tier})
		}
		return append(events, codexModelAndEffort(settings["model"], settings["effort"], true)...)
	}
	return nil
}

// FoldSessionNotification records one Codex app-server notification as a frame.
func FoldSessionNotification(s *session.Session, method string, params json.RawMessage, state *ProjectionState) contract.Frame {
	body := state.FoldNotification(method, params)
	return s.AppendFrame("", body.Type, body.Native, body.Events...)
}
