package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// AcpInteraction is the Owner-facing view of one live CLI request.
type AcpInteraction struct {
	ID      string          `json:"id"`
	Kind    string          `json:"kind"`
	CLI     string          `json:"cli"`
	Title   string          `json:"title"`
	Detail  string          `json:"detail,omitempty"`
	Options []AcpPermission `json:"options,omitempty"`
	Fields  []AcpField      `json:"fields,omitempty"`
	URL     string          `json:"url,omitempty"`
	Host    string          `json:"host,omitempty"`
}

type AcpPermission struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type AcpInteractionAnswer struct {
	ID       string                    `json:"interactionId"`
	Action   string                    `json:"action"`
	OptionID string                    `json:"optionId,omitempty"`
	Answers  map[string]jsontext.Value `json:"answers,omitempty"`
}

type acpInteractionAnswerJSON AcpInteractionAnswer

func (a *AcpInteractionAnswer) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, (*acpInteractionAnswerJSON)(a), json.RejectUnknownMembers(true))
}

// Accepts checks both the action and its payload against the particular CLI request.
func (a AcpInteraction) Accepts(answer AcpInteractionAnswer) bool {
	if a.Kind == "permission" {
		return answer.Answers == nil && (answer.Action == "cancel" && answer.OptionID == "" ||
			answer.Action == "select" && slices.ContainsFunc(a.Options, func(o AcpPermission) bool { return o.ID == answer.OptionID }))
	}
	if answer.OptionID != "" {
		return false
	}
	switch answer.Action {
	case "decline", "cancel":
		return answer.Answers == nil
	case "accept":
		if a.Kind == "url" {
			return answer.Answers == nil
		}
		return a.Kind == "form" && validAcpAnswers(a.Fields, answer.Answers)
	default:
		return false
	}
}

type acpInteractionHook func(context.Context, AcpInteraction) AcpInteractionAnswer

type acpInteractions struct {
	onRequest acpInteractionHook
	cli       string
	start     func(jsontext.Value, string, AcpInteraction) // non-nil only during an interactive prompt
	pending   *acpPendingInteraction                       // guarded by writeMu
	work      sync.WaitGroup
	requested bool
}

type acpPendingInteraction struct {
	rpcID, elicitationID string
	cancel               context.CancelFunc
}

type acpPermissionToolCall struct {
	ID        string         `json:"toolCallId"`
	Title     string         `json:"title"`
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	RawInput  jsontext.Value `json:"rawInput"`
	Locations jsontext.Value `json:"locations"`
}

type acpPermissionToolState struct {
	Title, Name, Kind string
	inputDetail       string
	locations         jsontext.Value
	needsTarget       bool
}

func (t *acpPermissionToolState) merge(update acpPermissionToolCall) {
	t.Title = cmp.Or(acpPrefix(update.Title, 1024), t.Title)
	t.Name = cmp.Or(acpPrefix(update.Name, 1024), t.Name)
	t.Kind = cmp.Or(acpPrefix(update.Kind, 64), t.Kind)
	// An explicit null or empty value clears the old field. An omitted field keeps it.
	if len(update.RawInput) != 0 {
		t.inputDetail = acpPermissionInputDetail(update.RawInput)
		t.needsTarget = len(update.RawInput) > acpToolFieldLimit && t.inputDetail == ""
	}
	if len(update.Locations) != 0 {
		t.locations = nil
		if len(update.Locations) <= acpToolFieldLimit {
			t.locations = update.Locations
		}
	}
}

func acpPermissionInputDetail(raw jsontext.Value) string {
	// Decode only operation targets. A large write body must not hide its path.
	var input struct {
		Command       jsontext.Value `json:"command"`
		Args          jsontext.Value `json:"args"`
		Cwd           jsontext.Value `json:"cwd"`
		Path          jsontext.Value `json:"path"`
		FilePath      jsontext.Value `json:"file_path"`
		CamelFilePath jsontext.Value `json:"filePath"`
		Paths         jsontext.Value `json:"paths"`
	}
	if raw.Kind() != jsontext.KindBeginObject || json.Unmarshal(raw, &input) != nil {
		return ""
	}
	var details []string
	for _, field := range []struct {
		key string
		raw jsontext.Value
	}{
		{"command", input.Command}, {"args", input.Args}, {"cwd", input.Cwd}, {"path", input.Path},
		{"file_path", input.FilePath}, {"filePath", input.CamelFilePath}, {"paths", input.Paths},
	} {
		raw := field.raw
		var text string
		if raw.Kind() == jsontext.KindString {
			_ = json.Unmarshal(raw, &text)
		} else if raw.Kind() == jsontext.KindBeginArray {
			var parts []string
			if json.Unmarshal(raw, &parts) == nil {
				// Keep argument and path boundaries visible.
				text = string(raw)
			}
		}
		if text != "" {
			details = append(details, field.key+": "+acpPrefix(text, 4096))
		}
	}
	return acpPrefix(strings.Join(details, "\n"), 4096)
}

func (t acpPermissionToolState) details() []string {
	var details []string
	if t.inputDetail != "" {
		details = append(details, t.inputDetail)
	}
	var locations []acpToolLocation
	if t.locations.Kind() != jsontext.KindBeginArray || json.Unmarshal(t.locations, &locations) != nil {
		return details
	}
	for _, loc := range locations {
		if loc.Path == "" {
			continue
		}
		path := acpPrefix(loc.Path, 4096)
		if loc.Line > 0 {
			path += ":" + strconv.FormatInt(loc.Line, 10)
		}
		details = append(details, "location: "+path)
		if len(details) >= 16 {
			break
		}
	}
	return details
}

type acpInteractionRequest struct {
	SessionID string                `json:"sessionId"`
	RequestID jsontext.Value        `json:"requestId"`
	ToolCall  acpPermissionToolCall `json:"toolCall"`
	Subject   struct {
		Type     string                `json:"type"`
		Command  string                `json:"command"`
		Cwd      string                `json:"cwd"`
		ToolCall acpPermissionToolCall `json:"toolCall"`
	} `json:"subject"`
	Title         string          `json:"title"`
	Description   string          `json:"description"`
	Options       []AcpPermission `json:"options"`
	Mode          string          `json:"mode"`
	Message       string          `json:"message"`
	Schema        *acpFormSchema  `json:"requestedSchema"`
	URL           string          `json:"url"`
	ElicitationID string          `json:"elicitationId"`
}

func (r acpInteractionRequest) permission(cli string, tools map[string]*acpToolOutput) (AcpInteraction, bool) {
	if len(r.Options) == 0 || len(r.Options) > 16 {
		return AcpInteraction{}, false
	}
	seen := map[string]bool{}
	for i, opt := range r.Options {
		if opt.ID == "" || len(opt.ID) > 4096 || seen[opt.ID] {
			return AcpInteraction{}, false
		}
		seen[opt.ID] = true
		switch opt.Kind {
		case "allow_once", "allow_always", "reject_once", "reject_always":
		default:
			return AcpInteraction{}, false
		}
		r.Options[i].Name = acpPrefix(cmp.Or(opt.Name, opt.ID), 256)
	}
	inline := r.ToolCall
	if r.Subject.Type == "tool_call" {
		inline = r.Subject.ToolCall
	}
	var tool acpPermissionToolState
	tracked := tools[inline.ID]
	if tracked != nil {
		tool = tracked.permission
	}
	tool.merge(inline)
	details := tool.details()
	if r.Subject.Type == "command" && r.Subject.Command != "" {
		details = append(details, "command: "+acpPrefix(r.Subject.Command, 4096))
		if r.Subject.Cwd != "" {
			details = append(details, "cwd: "+acpPrefix(r.Subject.Cwd, 4096))
		}
	}
	if tool.needsTarget && len(details) == 0 {
		return AcpInteraction{}, false
	}
	toolLabel := cmp.Or(tool.Title, tool.Name, tool.Kind)
	title := cmp.Or(r.Title, toolLabel)
	if toolLabel != "" && toolLabel != title {
		details = append(details, acpPrefix(toolLabel, 512))
	}
	if r.Description != "" {
		details = append(details, acpPrefix(r.Description, 4096))
	}
	if inline.ID != "" && title == "" && len(details) == 0 {
		return AcpInteraction{}, false
	}
	if tracked != nil {
		tracked.permission = tool
	}
	return AcpInteraction{
		Kind: "permission", CLI: cli, Options: r.Options,
		Title: acpPrefix(cmp.Or(title, "Permission requested"), 512), Detail: acpPrefix(strings.Join(details, "\n"), 4096),
	}, true
}

func (r acpInteractionRequest) elicitation(cli string) (AcpInteraction, bool) {
	interaction := AcpInteraction{Kind: r.Mode, CLI: cli, Title: "CLI question", Detail: acpPrefix(r.Message, 4096)}
	switch r.Mode {
	case "form":
		if r.Schema == nil {
			return AcpInteraction{}, false
		}
		fields, ok := r.Schema.fields()
		interaction.Title = acpPrefix(cmp.Or(r.Schema.Title, interaction.Title), 512)
		interaction.Fields = fields
		return interaction, ok
	case "url":
		link, err := url.Parse(r.URL)
		if err != nil || len(r.ElicitationID) == 0 || len(r.ElicitationID) > 4096 || len(r.URL) > 4096 ||
			!strings.HasPrefix(r.URL, "https://") && !strings.HasPrefix(r.URL, "http://") ||
			link.Hostname() == "" || link.User != nil || strings.ContainsAny(r.URL, "\\\r\n\t ") {
			return AcpInteraction{}, false
		}
		interaction.Title, interaction.URL, interaction.Host = "Open a link", r.URL, link.Host
		return interaction, true
	default:
		return AcpInteraction{}, false
	}
}

func acpInteractionResult(kind string, answer AcpInteractionAnswer) map[string]any {
	if kind == "permission" {
		outcome := map[string]string{"outcome": "cancelled"}
		if answer.Action == "select" {
			outcome = map[string]string{"outcome": "selected", "optionId": answer.OptionID}
		}
		return map[string]any{"outcome": outcome}
	}
	result := map[string]any{"action": cmp.Or(answer.Action, "cancel")}
	if answer.Action == "accept" && kind == "form" {
		result["content"] = answer.Answers
	}
	return result
}

func acpInteractionID(raw jsontext.Value) string {
	if raw.Kind() == '"' {
		var id string
		if json.Unmarshal(raw, &id) == nil {
			return "s:" + id
		}
	}
	if raw.Kind() == '0' {
		return "n:" + string(raw)
	}
	return ""
}

func (p *acpRPC) cancelInteraction(method string, raw jsontext.Value) {
	var notice struct {
		ID            jsontext.Value `json:"requestId"`
		ElicitationID string         `json:"elicitationId"`
		SessionID     string         `json:"sessionId"`
	}
	if json.Unmarshal(raw, &notice) != nil || notice.SessionID != "" && notice.SessionID != p.sessionID {
		return
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if pending := p.interactions.pending; pending != nil {
		if method == "$/cancel_request" && pending.rpcID == acpInteractionID(notice.ID) ||
			method == "elicitation/complete" && notice.ElicitationID != "" && pending.elicitationID == notice.ElicitationID {
			pending.cancel()
		}
	}
}

// interactionRequest handles the write or starts a worker without waiting for the Owner.
// deny preserves the immediate permission-denial path for noninteractive turns.
func (p *acpRPC) interactionRequest(id jsontext.Value, method string, raw jsontext.Value, alreadyDenied bool, deny func()) error {
	var req acpInteractionRequest
	valid := json.Unmarshal(raw, &req) == nil && req.SessionID != "" && req.SessionID == p.sessionID && len(req.RequestID) == 0
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	live := p.interactions.start != nil
	available := !alreadyDenied && p.ctx.Err() == nil && p.interactions.pending == nil
	answer := AcpInteractionAnswer{Action: "cancel"}
	if method == "elicitation/create" {
		if p.interactions.onRequest == nil {
			return p.writeInteractionError(id, -32601, "Method not supported")
		}
		if !valid || !live || len(id) > 4096 {
			return p.writeInteractionError(id, -32602, "Invalid params")
		}
		interaction, ok := req.elicitation(p.interactions.cli)
		if !ok {
			return p.writeInteractionError(id, -32602, "Invalid params")
		}
		if available {
			return p.dispatchInteraction(id, req.ElicitationID, interaction)
		}
		return p.writeFrame(map[string]any{"id": id, "result": acpInteractionResult(req.Mode, answer)})
	}
	if valid && available {
		if p.autoApprove {
			if i := slices.IndexFunc(req.Options, func(opt AcpPermission) bool { return opt.Kind == "allow_once" && opt.ID != "" }); i >= 0 {
				answer = AcpInteractionAnswer{Action: "select", OptionID: req.Options[i].ID}
			}
		} else if live && len(id) <= 4096 {
			if interaction, ok := req.permission(p.interactions.cli, p.tools); ok {
				return p.dispatchInteraction(id, "", interaction)
			}
		}
	}
	if answer.Action == "cancel" && !live && p.ctx.Err() == nil {
		deny()
	}
	return p.writeFrame(map[string]any{"id": id, "result": acpInteractionResult("permission", answer)})
}

// These helpers run under writeMu.
func (p *acpRPC) writeInteractionError(id jsontext.Value, code int, message string) error {
	return p.writeFrame(map[string]any{"id": id, "error": map[string]any{"code": code, "message": message}})
}

func (p *acpRPC) dispatchInteraction(id jsontext.Value, elicitationID string, interaction AcpInteraction) error {
	p.interactions.requested = true
	p.interactions.start(id, elicitationID, interaction)
	return nil
}

// startInteraction runs under writeMu. The callback must return when its context ends.
func (p *acpRPC) startInteraction(prompt context.Context, id jsontext.Value, elicitationID string, interaction AcpInteraction) {
	ctx, cancel := context.WithTimeout(prompt, acpDefaultTimeout)
	p.interactions.pending = &acpPendingInteraction{rpcID: acpInteractionID(id), elicitationID: elicitationID, cancel: cancel}
	p.interactions.work.Go(func() {
		defer cancel()
		answer := p.interactions.onRequest(ctx, interaction)
		p.writeMu.Lock()
		defer p.writeMu.Unlock()
		defer func() { p.interactions.pending = nil }()
		// EOF or a normal turn end has no request left to answer.
		if prompt.Err() != nil && p.ctx.Err() == nil {
			return
		}
		if p.ctx.Err() != nil || ctx.Err() != nil || !interaction.Accepts(answer) {
			answer = AcpInteractionAnswer{Action: "cancel"}
		}
		if err := p.writeFrame(map[string]any{"id": id, "result": acpInteractionResult(interaction.Kind, answer)}); err != nil {
			p.cancel()
		}
	})
}
