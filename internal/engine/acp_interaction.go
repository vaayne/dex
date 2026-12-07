package engine

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"slices"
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

type acpInteractionRequest struct {
	SessionID string         `json:"sessionId"`
	RequestID jsontext.Value `json:"requestId"`
	ToolCall  struct {
		Title string `json:"title"`
	} `json:"toolCall"`
	Subject struct {
		Type     string `json:"type"`
		Command  string `json:"command"`
		ToolCall struct {
			Title string `json:"title"`
		} `json:"toolCall"`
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

func (r acpInteractionRequest) permission(cli string) (AcpInteraction, bool) {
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
	return AcpInteraction{
		Kind: "permission", CLI: cli, Options: r.Options,
		Title:  acpPrefix(cmp.Or(r.Title, r.ToolCall.Title, r.Subject.ToolCall.Title, "Permission requested"), 512),
		Detail: acpPrefix(cmp.Or(r.Subject.Command, r.Description, r.Subject.ToolCall.Title), 4096),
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
	permission := method == "session/request_permission"
	kind := "form" // Only permission and form accept results have a special payload.
	answer := AcpInteractionAnswer{Action: "decline"}
	if permission {
		kind, answer.Action = "permission", "cancel"
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	live := p.interactions.start != nil
	if valid && !alreadyDenied && p.ctx.Err() == nil && p.interactions.pending == nil {
		if permission && p.autoApprove {
			if i := slices.IndexFunc(req.Options, func(opt AcpPermission) bool { return opt.Kind == "allow_once" && opt.ID != "" }); i >= 0 {
				answer = AcpInteractionAnswer{Action: "select", OptionID: req.Options[i].ID}
			}
		} else if live {
			interaction, ok := req.permission(p.interactions.cli)
			if !permission {
				interaction, ok = req.elicitation(p.interactions.cli)
			}
			if ok && len(id) <= 4096 {
				p.interactions.requested = true
				p.interactions.start(id, req.ElicitationID, interaction)
				return nil
			}
		}
	}
	if permission && answer.Action == "cancel" && !live && p.ctx.Err() == nil {
		deny()
	}
	return p.writeFrame(map[string]any{"id": id, "result": acpInteractionResult(kind, answer)})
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
