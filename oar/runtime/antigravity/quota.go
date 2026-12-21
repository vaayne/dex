package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/vaayne/dex/oar/contract"
	"github.com/vaayne/dex/oar/internal/jsonx"
)

// QuotaWindow is one account usage window.
type QuotaWindow struct {
	Label      string
	ID         string
	UsedRatio  float64
	ResetsAt   string
	DurationMs int64
	Scope      string
}

// Quota is the account usage report read from Agy's own answer.
type Quota struct {
	Kind             string
	Reason           string
	Plan             string
	RateLimited      bool
	Windows          []QuotaWindow
	HasCredits       bool
	CreditsAvailable bool
	CreditsBalance   string
}

func usedRatioFromRemaining(remaining float64) float64 {
	if math.IsNaN(remaining) || math.IsInf(remaining, 0) || remaining >= 1 {
		return 0
	}
	if remaining <= 0 {
		return 1
	}
	raw := 1 - remaining
	return math.Min(0.999999, round6(raw))
}

func round6(value float64) float64 {
	return math.Round(value*1_000_000) / 1_000_000
}

func bucketLabel(raw string) string {
	cleaned := strings.TrimSpace(raw)
	lower := strings.ToLower(cleaned)
	if strings.HasSuffix(lower, "remaining") {
		cleaned = strings.TrimSpace(cleaned[:len(cleaned)-len("remaining")])
	}
	if cleaned == "" {
		return "Limit"
	}
	return cleaned
}

func windowMs(window string) int64 {
	switch window {
	case "5h":
		return 5 * 60 * 60 * 1000
	case "weekly":
		return 7 * 24 * 60 * 60 * 1000
	}
	return 0
}

type quotaReading struct {
	windows             []QuotaWindow
	everyGroupExhausted bool
}

func readUsage(payload map[string]any) (quotaReading, error) {
	const usageName = "Antigravity account usage"
	if asString(payload["status"]) != "SUCCESS" {
		return quotaReading{}, fmt.Errorf("%s: agy did not answer SUCCESS", usageName)
	}
	command, _ := payload["command"].(map[string]any)
	if asString(command["name"]) != "usage" {
		return quotaReading{}, fmt.Errorf("%s: agy did not answer the usage command", usageName)
	}
	data, _ := command["data"].(map[string]any)
	groups, _ := data["groups"].([]any)
	windows := make([]QuotaWindow, 0)
	exhaustedGroups := 0
	for _, rawGroup := range groups {
		group, _ := rawGroup.(map[string]any)
		groupName := strings.TrimSpace(asString(group["name"]))
		groupExhausted := false
		buckets, _ := group["buckets"].([]any)
		for _, rawBucket := range buckets {
			bucket, _ := rawBucket.(map[string]any)
			remaining, ok := asNumber(bucket["remaining_fraction"])
			if !ok || remaining < 0 || remaining > 1 {
				continue
			}
			name := bucketLabel(asString(bucket["name"]))
			label := name
			if groupName != "" {
				label = groupName + " · " + name
			}
			window := QuotaWindow{
				Label: label, ID: asString(bucket["id"]),
				UsedRatio:  usedRatioFromRemaining(remaining),
				DurationMs: windowMs(asString(bucket["window"])),
				Scope:      groupName,
			}
			if reset := asString(bucket["reset_time"]); reset != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, reset); err == nil {
					window.ResetsAt = parsed.UTC().Format(time.RFC3339)
				}
			}
			if remaining <= 0 {
				groupExhausted = true
			}
			windows = append(windows, window)
		}
		if groupExhausted {
			exhaustedGroups++
		}
	}
	if len(windows) == 0 {
		return quotaReading{}, fmt.Errorf("%s: agy reported no usable quota buckets", usageName)
	}
	return quotaReading{
		windows:             windows,
		everyGroupExhausted: len(groups) > 0 && exhaustedGroups == len(groups),
	}, nil
}

func projectCredits(payload map[string]any) (float64, bool) {
	if asString(payload["status"]) != "SUCCESS" {
		return 0, false
	}
	command, _ := payload["command"].(map[string]any)
	if asString(command["name"]) != "credits" {
		return 0, false
	}
	data, _ := command["data"].(map[string]any)
	return asNumber(data["remaining_credits"])
}

func antigravityAccountUsage(ctx context.Context, install Installation, env []string, timeout time.Duration) (Quota, error) {
	if timeout <= 0 || timeout == defaultCommandTimeout {
		timeout = defaultUsageTimeout
	}
	if !antigravityUsesDefaultState(env) {
		return Quota{Kind: "unsupported", Reason: "unsupported_auth_storage"}, nil
	}
	if !isAcceptedStableVersion(install.Version) {
		reason := fmt.Sprintf("Antigravity requires a stable agy CLI %s or newer with native ACP; this installation reports %s", minVersion, install.Version)
		return Quota{Kind: "unsupported", Reason: "version_unsupported"}, errors.New(reason)
	}
	status := antigravityAuthStatus(ctx, install, env, timeout)
	switch status.Kind {
	case "logged_out":
		return Quota{Kind: "reauth_required", Reason: "not_authenticated"}, nil
	case "unknown":
		if status.Code == "version_unsupported" {
			return Quota{Kind: "unsupported", Reason: "version_unsupported"}, errors.New(status.Detail)
		}
		return Quota{}, errors.New("antigravity account usage: agy models did not confirm a login")
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	usageResult := runExecutable(runCtx, install.Command, "", antigravityEnvironment(env), "-p", "/usage", "--output-format", "json")
	if usageResult.Err != nil && context.Cause(runCtx) != nil {
		return Quota{}, context.Cause(runCtx)
	}
	var usage map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(usageResult.Stdout)), &usage); err != nil {
		if usageResult.ExitCode != 0 {
			return Quota{}, fmt.Errorf("antigravity account usage: agy -p /usage failed (exit %d)", usageResult.ExitCode)
		}
		return Quota{}, errors.New("antigravity account usage: agy -p /usage printed no JSON")
	}
	reading, err := readUsage(usage)
	if err != nil {
		return Quota{}, err
	}
	quota := Quota{Kind: "available", Windows: reading.windows, RateLimited: false}
	if !reading.everyGroupExhausted {
		return quota, nil
	}
	creditsCtx, creditsCancel := context.WithTimeout(ctx, timeout)
	defer creditsCancel()
	creditsResult := runExecutable(creditsCtx, install.Command, "", antigravityEnvironment(env), "-p", "/credits", "--output-format", "json")
	var creditsPayload map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(creditsResult.Stdout)), &creditsPayload) == nil {
		if credits, ok := projectCredits(creditsPayload); ok {
			quota.HasCredits = true
			quota.CreditsAvailable = credits > 0
			quota.CreditsBalance = formatNumber(credits)
			quota.RateLimited = !quota.CreditsAvailable
		}
	}
	return quota, nil
}

func formatNumber(value float64) string {
	if value == math.Trunc(value) {
		return fmt.Sprintf("%.0f", value)
	}
	return fmt.Sprintf("%g", value)
}

func asString(value any) string {
	s, _ := value.(string)
	return s
}

func asNumber(value any) (float64, bool) {
	switch n := value.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		v, err := n.Float64()
		return v, err == nil
	}
	return 0, false
}

var quotaNoticePattern = regexp.MustCompile(`Individual quota reached\. Please upgrade your subscription to increase your limits\. Resets in (?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?\.`)

func quotaOutcome(reason string, receivedAt time.Time, standalone bool) *contract.TurnOutcome {
	match := quotaNoticePattern.FindStringSubmatch(reason)
	if match == nil || match[1] == "" && match[2] == "" && match[3] == "" {
		return nil
	}
	if standalone && reason != "\n⚠ "+match[0]+"\n" {
		return nil
	}
	var hours, minutes, seconds int
	if match[1] != "" {
		_, _ = fmt.Sscanf(match[1], "%d", &hours)
	}
	if match[2] != "" {
		_, _ = fmt.Sscanf(match[2], "%d", &minutes)
	}
	if match[3] != "" {
		_, _ = fmt.Sscanf(match[3], "%d", &seconds)
	}
	total := time.Duration(hours)*time.Hour + time.Duration(minutes)*time.Minute + time.Duration(seconds)*time.Second
	return &contract.TurnOutcome{
		Kind: "failed", Failure: contract.FailureQuota, Reason: reason,
		ResetsAt: receivedAt.Add(total).UTC().Format(time.RFC3339),
	}
}

func antigravityQuotaError(err error, receivedAt time.Time) *contract.TurnOutcome {
	rpc, ok := errors.AsType[*acpRPCError](err)
	if !ok {
		return nil
	}
	reason := rpc.Message
	if len(rpc.Data) > 0 {
		var data string
		if json.Unmarshal(rpc.Data, &data) == nil && data != "" {
			reason += ": " + data
		}
	}
	return quotaOutcome(reason, receivedAt, false)
}

func antigravityQuotaNotice(response map[string]any, seen []promptUpdate, receivedAt time.Time) *contract.TurnOutcome {
	if asString(response["stopReason"]) != "end_turn" {
		return nil
	}
	priorTool := false
	text := ""
	noticeAt := time.Time{}
	blocked := false
	reset := func(tool bool) {
		priorTool = tool
		text = ""
		noticeAt = time.Time{}
		blocked = false
	}
	for _, entry := range seen {
		update := entry.Update
		kind := asString(update["sessionUpdate"])
		switch kind {
		case "tool_call", "tool_call_update":
			reset(true)
			continue
		case "session/prompt":
			reset(false)
			continue
		case "session_info_update", "config_option_update", "available_commands_update", "current_mode_update":
			continue
		case "usage_update":
			if text != "" {
				blocked = true
			}
			continue
		case "agent_message_chunk":
			content := jsonx.Map(update["content"])
			chunk := jsonx.String(content["text"])
			if chunk == "" || len(text)+len(chunk) > 256 {
				blocked = true
				continue
			}
			text += chunk
			noticeAt = time.UnixMilli(entry.ReceivedAt)
		default:
			blocked = true
		}
	}
	if blocked || !priorTool && response["usage"] != nil || text == "" {
		return nil
	}
	if noticeAt.IsZero() {
		noticeAt = receivedAt
	}
	return quotaOutcome(text, noticeAt, true)
}
