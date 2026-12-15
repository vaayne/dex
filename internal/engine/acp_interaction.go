package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// AcpInteraction is the Owner-facing view of one live CLI request.
type AcpInteraction struct {
	ID      string          `json:"id"`
	CLI     string          `json:"cli"`
	Title   string          `json:"title"`
	Detail  string          `json:"detail,omitempty"`
	Options []AcpPermission `json:"options"`
}

type AcpPermission struct {
	ID   string `json:"optionId"`
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type AcpInteractionAnswer struct {
	InteractionID string `json:"interactionId"`
	Action        string `json:"action"`
	OptionID      string `json:"optionId,omitempty"`
}

type acpInteractionAnswerJSON AcpInteractionAnswer

func (a *AcpInteractionAnswer) UnmarshalJSON(raw []byte) error {
	return json.Unmarshal(raw, (*acpInteractionAnswerJSON)(a), json.RejectUnknownMembers(true))
}

// Accepts checks both the action and its payload against the particular CLI request.
func (a AcpInteraction) Accepts(answer AcpInteractionAnswer) bool {
	return answer.Action == "cancel" && answer.OptionID == "" ||
		answer.Action == "select" && slices.ContainsFunc(a.Options, func(o AcpPermission) bool { return o.ID == answer.OptionID })
}

type acpInteractionHook func(context.Context, AcpInteraction) AcpInteractionAnswer

type acpInteractions struct {
	onRequest acpInteractionHook
	cli       string
	promptCtx context.Context
	prompting bool                   // read loop only
	pending   *acpPendingInteraction // guarded by writeMu
	work      sync.WaitGroup
}

type acpPendingInteraction struct {
	rpcID  string
	cancel context.CancelFunc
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
	dexTool           string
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
		raw := update.RawInput
		t.dexTool = ""
		// Only a dex MCP call needs a full decode. Other inputs can be large write bodies.
		if strings.HasPrefix(t.Name, acpDexToolPrefix) || isAcpDexMCPInputName(t.Name) && bytes.Contains(raw, []byte(`"ServerName"`)) {
			var input any
			if json.Unmarshal(raw, &input) == nil {
				if tool, args, ok := acpDexTool(t.Name, input); ok {
					t.dexTool = acpPrefix(tool, 1024)
					if args == nil {
						args = map[string]any{}
					}
					raw, _ = json.Marshal(args)
				}
			}
		}
		t.inputDetail = acpPermissionInputDetail(raw)
		t.needsTarget = len(update.RawInput) > acpToolFieldLimit && t.inputDetail == ""
		if t.inputDetail == "" && !t.needsTarget && t.dexTool != "" {
			// A Dex tool such as session_new has no command or path. Show its arguments so the
			// owner sees what the call does.
			var args any
			if json.Unmarshal(raw, &args) == nil {
				if text, err := json.Marshal(args, json.Deterministic(true)); err == nil && string(text) != "{}" {
					t.inputDetail = acpPrefix(string(text), 1024)
				}
			}
		}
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
	Title       string          `json:"title"`
	Description string          `json:"description"`
	Options     []AcpPermission `json:"options"`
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
	if tool.dexTool != "" {
		// The card names a Dex tool as the transcript does. The CLI label adds nothing.
		title, toolLabel = tool.dexTool, ""
	}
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
		CLI: cli, Options: r.Options,
		Title: acpPrefix(cmp.Or(title, "Permission requested"), 512), Detail: acpPrefix(strings.Join(details, "\n"), 4096),
	}, true
}

// pick selects the first option of this kind, or cancels.
func (r acpInteractionRequest) pick(kind string) AcpInteractionAnswer {
	if i := slices.IndexFunc(r.Options, func(opt AcpPermission) bool { return opt.Kind == kind && opt.ID != "" }); i >= 0 {
		return AcpInteractionAnswer{Action: "select", OptionID: r.Options[i].ID}
	}
	return AcpInteractionAnswer{Action: "cancel"}
}

func acpInteractionResult(answer AcpInteractionAnswer) map[string]any {
	outcome := map[string]string{"outcome": "cancelled"}
	if answer.Action == "select" {
		outcome = map[string]string{"outcome": "selected", "optionId": answer.OptionID}
	}
	return map[string]any{"outcome": outcome}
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

func (p *acpRPC) cancelInteraction(raw jsontext.Value) {
	var notice struct {
		ID        jsontext.Value `json:"requestId"`
		SessionID string         `json:"sessionId"`
	}
	if json.Unmarshal(raw, &notice) != nil || notice.SessionID != "" && notice.SessionID != p.sessionID {
		return
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if pending := p.interactions.pending; pending != nil && pending.rpcID == acpInteractionID(notice.ID) {
		pending.cancel()
	}
}

// interactionRequest handles the write or starts a worker without waiting for the Owner.
// deny keeps the fast permission-denial path outside a prompt turn, such as model discovery.
func (p *acpRPC) interactionRequest(id jsontext.Value, raw jsontext.Value, alreadyDenied bool, deny func()) error {
	var req acpInteractionRequest
	valid := json.Unmarshal(raw, &req) == nil && req.SessionID != "" && req.SessionID == p.sessionID && len(req.RequestID) == 0
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	live := p.interactions.promptCtx != nil
	available := !alreadyDenied && p.ctx.Err() == nil && p.interactions.pending == nil
	answer := AcpInteractionAnswer{Action: "cancel"}
	if valid && available {
		if p.autoApprove {
			answer = req.pick("allow_once")
		} else if live && len(id) <= 4096 {
			if interaction, ok := req.permission(p.interactions.cli, p.tools); ok {
				p.startInteraction(p.interactions.promptCtx, id, interaction)
				return nil
			}
		}
	}
	if answer.Action == "cancel" && !live && p.ctx.Err() == nil {
		if p.interactions.prompting {
			// Decline only this tool call. The CLI reports the failure and continues the turn.
			answer = req.pick("reject_once")
		} else {
			deny()
		}
	}
	return p.writeFrame(map[string]any{"id": id, "result": acpInteractionResult(answer)})
}

// startInteraction runs under writeMu. The callback must return when its context ends.
func (p *acpRPC) startInteraction(prompt context.Context, id jsontext.Value, interaction AcpInteraction) {
	ctx, cancel := context.WithTimeout(prompt, acpDefaultTimeout)
	p.interactions.pending = &acpPendingInteraction{rpcID: acpInteractionID(id), cancel: cancel}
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
		if err := p.writeFrame(map[string]any{"id": id, "result": acpInteractionResult(answer)}); err != nil {
			p.cancel()
		}
	})
}
