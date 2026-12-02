package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
	"uuid"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	callPolicy = `return await globalThis.dexPlugin.hooks.toolBefore(load("request"));`
	// A policy has no network access, so it gets the webhook limit.
	policyTimeout   = webhookTimeout
	maxPolicyReason = 500
	maxPolicyResult = 4 << 10
)

// The decisions of the toolBefore policies.
const (
	Allow = "allow"
	Deny  = "deny"
	Ask   = "ask"
)

// policyRequest is the input of a toolBefore policy. The policy gets no Source, no secrets, and no
// network access, and it cannot write.
type policyRequest struct {
	Type      string           `json:"type"`
	Tool      string           `json:"tool"`
	Arguments map[string]any   `json:"arguments"`
	BotID     string           `json:"botId"`
	Caller    string           `json:"caller"`
	Config    api.PluginConfig `json:"config"`
}

type policyResult struct {
	Decision string  `json:"decision"`
	Reason   *string `json:"reason"`
}

// ToolCheck is one tool call before it runs. Arguments are the effective arguments.
type ToolCheck struct {
	BotID, Tool string
	Arguments   map[string]any
	// Nested is a call from a code mode script.
	Nested bool
}

// ToolDecision is the result of all policies of a call. Reason is for the model, or for the Owner
// with Ask.
type ToolDecision struct {
	Decision, Reason string
	// Binding is the plugin state of a plugin tool that a policy decided. It is nil for other tools.
	Binding *ToolBinding
}

// ToolBinding is the state that the target of a plugin tool can come from: the package, the plugin
// config and enabled state (Generation), and the Source config (SourceGeneration).
type ToolBinding struct {
	Plugin           string `json:"plugin"`
	Digest           string `json:"digest"`
	Generation       int64  `json:"generation"`
	SourceID         string `json:"sourceId"`
	SourceGeneration int64  `json:"sourceGeneration"`
}

// GatePin is the state that the gate allows a plugin tool call for. The tool compares it when it starts.
func GatePin(digest string, b ToolBinding) (string, error) {
	data, err := json.Marshal(struct {
		Digest  string      `json:"argsDigest"`
		Binding ToolBinding `json:"binding"`
	}{digest, b}, json.Deterministic(true))
	return string(data), err
}

// CheckTool runs every enabled toolBefore policy for the tool, in plugin name order. Any deny wins,
// and a failure, a timeout, an invalid result, or a full VM budget is a deny. Without a deny, any
// ask asks the Owner. A call without a policy is allowed. An error means the call must not run.
func (s *Service) CheckTool(ctx context.Context, c ToolCheck) (ToolDecision, error) {
	if s == nil {
		return ToolDecision{}, ErrUnavailable
	}
	policies, err := s.q.ListToolPolicies(ctx, c.Tool)
	if err != nil {
		return ToolDecision{}, err
	}
	if len(policies) == 0 {
		return ToolDecision{Decision: Allow}, nil
	}
	if !s.available() {
		return deny("Tool policies cannot run on this platform, so a call that a policy decides does not run."), nil
	}
	caller := "model"
	if c.Nested {
		caller = "code"
	}
	out := ToolDecision{Decision: Allow}
	var reasons []string
	for _, p := range policies {
		decision, err := s.runPolicy(ctx, p, policyRequest{Type: string(api.ToolBefore), Tool: c.Tool, Arguments: c.Arguments, BotID: c.BotID, Caller: caller})
		if err != nil {
			return ToolDecision{}, err
		}
		switch decision.Decision {
		case Deny:
			return decision, nil
		case Ask:
			out.Decision = Ask
			if decision.Reason != "" {
				reasons = append(reasons, decision.Reason)
			}
		}
	}
	out.Reason = strings.Join(reasons, " ")
	out.Binding, err = s.toolBinding(ctx, c)
	return out, err
}

func deny(reason string) ToolDecision {
	return ToolDecision{Decision: Deny, Reason: reason + " " + toolNotRun}
}

// runPolicy calls one policy. A plugin failure is a deny decision. The error is for a stop or a
// database failure.
func (s *Service) runPolicy(ctx context.Context, p sqlc.ListToolPoliciesRow, request policyRequest) (ToolDecision, error) {
	_, script, err := packageFiles(p.Package)
	if err != nil {
		return ToolDecision{}, err
	}
	if request.Config, err = decodeConfig(p.Config); err != nil {
		return ToolDecision{}, err
	}
	data, err := json.Marshal(request)
	if err != nil {
		return ToolDecision{}, err
	}
	result, err := s.execute(callContext(ctx, p.Name, nil, nil), script, callPolicy, data, policyTimeout)
	if ctx.Err() != nil {
		return ToolDecision{}, ctx.Err()
	}
	switch {
	case isBudgetError(err):
		return deny(fmt.Sprintf("All plugin VM slots are busy, so the tool policy %s could not decide. Try again later.", p.Name)), nil
	case err != nil:
		return deny(fmt.Sprintf("The tool policy %s failed: %v.", p.Name, err)), nil
	}
	var r policyResult
	if !validPolicyResult(result, &r) {
		return deny(fmt.Sprintf("The tool policy %s returned an invalid decision.", p.Name)), nil
	}
	reason := ""
	if r.Reason != nil {
		reason = strings.Join(strings.Fields(*r.Reason), " ")
	}
	if r.Decision == Deny {
		text := "The tool policy " + p.Name + " denied the call."
		if reason != "" {
			text += " " + reason
		}
		return deny(text), nil
	}
	return ToolDecision{Decision: r.Decision, Reason: reason}, nil
}

// validPolicyResult decodes a policy result. Anything else than a known decision and a short reason
// is invalid.
func validPolicyResult(result []byte, r *policyResult) bool {
	if len(result) > maxPolicyResult || json.Unmarshal(result, r, json.RejectUnknownMembers(true)) != nil {
		return false
	}
	return (r.Decision == Allow || r.Decision == Deny || r.Decision == Ask) && (r.Reason == nil || utf8.RuneCountInString(*r.Reason) <= maxPolicyReason)
}

// toolBinding returns the plugin state of a plugin tool of the Bot, or nil for another tool. A
// plugin tool is <plugin>_<tool> of a plugin that the Bot selected.
func (s *Service) toolBinding(ctx context.Context, c ToolCheck) (*ToolBinding, error) {
	plugin, tool, ok := strings.Cut(c.Tool, "_")
	if !ok || !pluginName.MatchString(plugin) {
		return nil, nil
	}
	row, err := s.q.GetInstalledPlugin(ctx, plugin)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return nil, err
	}
	declared := false
	for _, t := range tools(m) {
		declared = declared || t.Name == tool
	}
	if !declared {
		return nil, nil
	}
	// A plugin that the Bot did not select, or that is disabled, cannot run the tool. The binding
	// still names the plugin, so the tool refuses the call.
	b := &ToolBinding{Plugin: plugin, Digest: row.Digest, Generation: row.Generation}
	if state, err := s.q.GetPluginToolState(ctx, sqlc.GetPluginToolStateParams{BotID: c.BotID, PluginName: plugin}); err == nil {
		b.Digest, b.Generation = state.Digest, state.Generation
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	sourceID, _ := c.Arguments["sourceId"].(string)
	if _, err := uuid.Parse(sourceID); err == nil {
		source, err := s.q.GetSourceState(ctx, sourceID)
		switch {
		case err == nil && source.PluginSource.PluginName == plugin:
			b.SourceID, b.SourceGeneration = sourceID, source.PluginSource.Generation
		case err != nil && !errors.Is(err, sql.ErrNoRows):
			return nil, err
		}
	}
	return b, nil
}

// policyCovers reports whether an enabled policy decides calls of the tool.
func (s *Service) policyCovers(ctx context.Context, tool string) (bool, error) {
	policies, err := s.q.ListToolPolicies(ctx, tool)
	return len(policies) > 0, err
}
