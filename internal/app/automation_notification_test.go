package app_test

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUserAutomationDeliversToPairedWechatOwner(t *testing.T) {
	t.Parallel()
	// Given a paired WeChat owner with a recent context token.
	f := newFakeWechat(t)
	d := startWechat(t, f, t.TempDir())
	connectWechat(t, d)
	f.batch("cursor", wxText(1, "owner", "hello"))
	if got := wxSentText(f.next(t)); got != "echo: hello" {
		t.Fatalf("initial reply=%q", got)
	}
	d.setModel(t, "tool")
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	if len(targets.Targets) != 1 {
		t.Fatalf("targets=%+v", targets)
	}
	body := map[string]any{"name": "WeChat check", "prompt": `automation_report {"outcome":"changed","summary":"wechat notification"}`, "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID}}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	// When the routine settles, the owner receives its result with the context.
	run := d.runNow(t, routine["id"].(string))
	settledRoutine(t, d, routine["id"].(string), run.ID)
	got := f.next(t)
	if got.Msg.To != "owner" || got.Msg.Context != "context1" || !strings.HasPrefix(wxSentText(got), "WeChat check: changed\n") {
		t.Fatalf("delivery=%+v", got)
	}
}

func TestUserAutomationDeliversToPairedFeishuOwner(t *testing.T) {
	t.Parallel()
	// Given a Feishu bot paired to its private owner.
	f := newFakeFeishu(t)
	d := startFeishu(t, f, t.TempDir())
	pairFeishu(t, d, f)
	d.setModel(t, "tool")
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	if len(targets.Targets) != 1 {
		t.Fatalf("targets=%+v", targets)
	}
	body := map[string]any{"name": "Feishu check", "prompt": `automation_report {"outcome":"changed","summary":"feishu notification"}`, "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID}}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	// When the routine settles, the platform receives its result.
	run := d.runNow(t, routine["id"].(string))
	settledRoutine(t, d, routine["id"].(string), run.ID)
	f.waitReply(t, "Feishu check: changed")
}

func TestUserAutomationNotificationRetriesAfterRestart(t *testing.T) {
	t.Parallel()
	// Given a routine whose remote Telegram send fails temporarily.
	f := newFakeTelegram(t)
	f.failSend.Store(true)
	data := t.TempDir()
	d := startTelegram(t, f, data, 42)
	d.setModel(t, "tool")
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	body := map[string]any{"name": "Retry", "prompt": `automation_report {"outcome":"changed","summary":"retry result"}`, "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID}}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	run := d.runNow(t, routine["id"].(string))
	settledRoutine(t, d, routine["id"].(string), run.ID)
	select {
	case <-f.attempted:
	case <-time.After(15 * time.Second):
		t.Fatal("no delivery attempt")
	}
	// When Dex restarts and the platform accepts sends.
	d.stop()
	f.failSend.Store(false)
	startDex(t, data, f.srv.URL)
	// Then the saved pending result is delivered to the original destination.
	got := f.next(t)
	if got.ChatID != 42 || !strings.HasPrefix(got.Text, "Retry: changed\n") {
		t.Fatalf("delivery=%+v", got)
	}
}

func TestUserAutomationDeliversToAuthorizedTelegramOwner(t *testing.T) {
	t.Parallel()
	// Given a connected Telegram bot and an authorized owner.
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.setModel(t, "tool")
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	if len(targets.Targets) != 1 {
		t.Fatalf("targets: %+v", targets)
	}
	body := map[string]any{"name": "Check", "prompt": `automation_report {"outcome":"changed","summary":"fixture notification"}`, "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID}}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)
	// When the routine finishes.
	run := d.runNow(t, routine["id"].(string))
	settledRoutine(t, d, routine["id"].(string), run.ID)
	// Then its actual platform destination receives the result.
	got := f.next(t)
	if got.ChatID != 42 || got.RichHTML == "" || !strings.HasPrefix(got.Text, "Check: changed\n") {
		t.Fatalf("delivery: %+v", got)
	}
}

func TestUserCanSetAutomationNotificationRoute(t *testing.T) {
	t.Parallel()
	// Given a user creating a routine with an explicit default-channel route.
	d := startDex(t, t.TempDir(), "")
	body := map[string]any{"name": "Check", "prompt": "check", "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]any{"mode": "default"}}
	// When the user saves it via the existing routine API.
	var created map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &created, http.StatusCreated)
	// Then the selected route is returned and persists on read.
	var fetched map[string]any
	d.must(t, http.MethodGet, "/api/bots/default/automations/"+created["id"].(string), nil, &fetched)
	for _, v := range []map[string]any{created, fetched} {
		notification, ok := v["notification"].(map[string]any)
		if !ok || notification["mode"] != "default" {
			t.Fatalf("notification route missing: %+v", v)
		}
	}
	// Older clients omit the field on update; they must not erase the route.
	delete(body, "notification")
	var updated map[string]any
	d.must(t, http.MethodPut, "/api/bots/default/automations/"+created["id"].(string), body, &updated)
	if updated["notification"].(map[string]any)["mode"] != "default" {
		t.Fatalf("omitted route changed: %+v", updated)
	}
	body["notification"] = map[string]any{"mode": "target", "targetId": "not-owned"}
	if status, _ := d.call(t, http.MethodPut, "/api/bots/default/automations/"+created["id"].(string), body); status != http.StatusBadRequest {
		t.Fatalf("unknown target accepted: %d", status)
	}
}

func TestUserReceivesTheWholeAutomationAnswerInParts(t *testing.T) {
	t.Parallel()
	// Given a Telegram owner and an Automation whose final answer is longer than one Telegram message.
	answer := strings.Repeat("全文。\n\n", 501) + "正文结束"
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		call := func(name, arguments string) {
			args, _ := json.Marshal(arguments)
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"`+name+`_1","type":"function","function":{"name":"`+name+`","arguments":`+string(args)+`}}]},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
		}
		switch requests.Add(1) {
		case 1:
			call("tool_search", `{"query":"automation_report"}`)
		case 2:
			call("automation_report", `{"outcome":"changed","summary":"short summary"}`)
		default:
			content, _ := json.Marshal(answer)
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":`+string(content)+`},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}
	}))
	t.Cleanup(provider.Close)
	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.must(t, http.MethodPut, "/api/settings/providers/routine", map[string]any{"api": "openai-completions", "baseUrl": provider.URL + "/v1", "models": []string{"routine"}}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "routine", "modelId": "routine", "thinkingLevel": "off"}, nil)
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	body := map[string]any{"name": "Long", "prompt": "Report", "schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true, "notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID}}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)

	// When the run reports a change and ends with its answer.
	run := d.runNow(t, routine["id"].(string))
	settledRoutine(t, d, routine["id"].(string), run.ID)

	// Then Telegram receives the whole answer in order, split into parts, and not the summary.
	first, second := f.next(t), f.next(t)
	got := strings.Join(strings.Fields(first.Text+second.Text), "")
	if want := strings.Join(strings.Fields("Long: changed\n"+answer), ""); got != want {
		t.Fatalf("received %d and %d bytes, want the whole answer of %d bytes", len(first.Text), len(second.Text), len(answer))
	}
}

func TestUserAutomationNotifyUserExposesToolAndAttachesHTML(t *testing.T) {
	t.Parallel()
	// Given a Telegram owner and a dedicated Automation with an authorized target and a workspace HTML file.
	var sawNotifyTool atomic.Bool
	var sawUnauthorizedDenial atomic.Bool
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Tools []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &req); err == nil {
			for _, tool := range req.Tools {
				if tool.Function.Name == "notify_user" {
					sawNotifyTool.Store(true)
					break
				}
			}
		}
		if strings.Contains(string(raw), "notification channel is not paired") {
			sawUnauthorizedDenial.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		call := func(name, arguments string) {
			args, _ := json.Marshal(arguments)
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"`+name+`_1","type":"function","function":{"name":"`+name+`","arguments":`+string(args)+`}}]},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
		}
		switch requests.Add(1) {
		case 1:
			call("artifact_publish", `{"path":"report.html"}`)
		case 2:
			match := regexp.MustCompile(`\\"id\\":\\"([^\\"]+)\\"`).FindSubmatch(raw)
			if match == nil {
				http.Error(w, "missing artifact id", http.StatusBadRequest)
				return
			}
			call("notify_user", `{"content":"Daily report attached","artifactId":"`+string(match[1])+`","version":1,"final":false}`)
		case 3:
			call("notify_user", `{"content":"Blocked","channel":"telegram:99999","final":false}`)
		case 4:
			call("automation_report", `{"outcome":"unchanged","summary":"report delivered"}`)
		default:
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}
	}))
	t.Cleanup(provider.Close)

	data := t.TempDir()
	f := newFakeTelegram(t)
	d := startTelegram(t, f, data, 42)
	telegramSource(t, data, "report.html", []byte("<html><body>ok</body></html>"))
	d.must(t, http.MethodPut, "/api/settings/providers/routine", map[string]any{"api": "openai-completions", "baseUrl": provider.URL + "/v1", "models": []string{"routine"}}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "routine", "modelId": "routine", "thinkingLevel": "off"}, nil)
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	body := map[string]any{
		"name": "HTML report", "prompt": "Publish and send report",
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
		"session": "new", "enabled": true,
		"notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID},
	}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)

	// When the Automation runs.
	run := d.runNow(t, routine["id"].(string))
	gotRun := settledRoutine(t, d, routine["id"].(string), run.ID)
	if gotRun.Outcome != "unchanged" {
		t.Fatalf("run = %+v, want unchanged", gotRun)
	}

	// Then notify_user is present in the run tool snapshot, the HTML artifact is delivered to Telegram,
	// and the unauthorized channel target is rejected.
	if !sawNotifyTool.Load() {
		t.Fatal("automation run tool snapshot did not include notify_user")
	}
	if !sawUnauthorizedDenial.Load() {
		t.Fatal("unauthorized channel target was not rejected")
	}
	text := f.next(t)
	if text.ChatID != 42 || !strings.Contains(text.Text, "Daily report attached") {
		t.Fatalf("telegram text = %+v, want Daily report attached for chat 42", text)
	}
	media := nextTelegramMedia(t, f.mediaSent)
	if media.Chat != "42" || media.Name != "report.html" || media.Body != "<html><body>ok</body></html>" {
		t.Fatalf("telegram attachment = %+v", media)
	}
	if n := count(t, sessionDB(t, d), `SELECT count(*) FROM outbox_messages WHERE peer = 'telegram:99999'`); n != 0 {
		t.Fatalf("unauthorized peer received %d outbox messages", n)
	}
}

func TestUserAutomationNotifyUserFallsBackToTextWithoutArtifact(t *testing.T) {
	t.Parallel()
	// Given a Telegram owner and a dedicated Automation that sends a plain-text notification without an artifact.
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		call := func(name, arguments string) {
			args, _ := json.Marshal(arguments)
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"`+name+`_1","type":"function","function":{"name":"`+name+`","arguments":`+string(args)+`}}]},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
		}
		switch requests.Add(1) {
		case 1:
			call("notify_user", `{"content":"Plain text alert","final":false}`)
		case 2:
			call("automation_report", `{"outcome":"unchanged","summary":"alert sent"}`)
		default:
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}
	}))
	t.Cleanup(provider.Close)

	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.must(t, http.MethodPut, "/api/settings/providers/routine", map[string]any{"api": "openai-completions", "baseUrl": provider.URL + "/v1", "models": []string{"routine"}}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "routine", "modelId": "routine", "thinkingLevel": "off"}, nil)
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	body := map[string]any{
		"name": "Text alert", "prompt": "Send plain text alert",
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
		"session": "new", "enabled": true,
		"notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID},
	}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)

	// When the Automation runs.
	run := d.runNow(t, routine["id"].(string))
	gotRun := settledRoutine(t, d, routine["id"].(string), run.ID)
	if gotRun.Outcome != "unchanged" {
		t.Fatalf("run = %+v, want unchanged", gotRun)
	}

	// Then Telegram receives the text message with no attachment.
	text := f.next(t)
	if text.ChatID != 42 || !strings.Contains(text.Text, "Plain text alert") {
		t.Fatalf("telegram text = %+v, want Plain text alert for chat 42", text)
	}
	if n := count(t, sessionDB(t, d), `SELECT count(*) FROM outbox_files`); n != 0 {
		t.Fatalf("plain-text notification queued %d file attachments", n)
	}
}

func TestUserAutomationNotifyUserDeniedWhenNotificationsOff(t *testing.T) {
	t.Parallel()
	// Given a Telegram owner and a dedicated Automation with notifications disabled.
	var sawDenial atomic.Bool
	var requests atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "this session cannot notify the user") {
			sawDenial.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		call := func(name, arguments string) {
			args, _ := json.Marshal(arguments)
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"`+name+`_1","type":"function","function":{"name":"`+name+`","arguments":`+string(args)+`}}]},"finish_reason":null}]}`+"\n\n"+
				`data: {"id":"fixture","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`+"\n\ndata: [DONE]\n\n")
		}
		switch requests.Add(1) {
		case 1:
			call("notify_user", `{"content":"Should not send","channel":"telegram","final":false}`)
		case 2:
			call("automation_report", `{"outcome":"unchanged","summary":"checked"}`)
		default:
			_, _ = fmt.Fprint(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
		}
	}))
	t.Cleanup(provider.Close)

	f := newFakeTelegram(t)
	d := startTelegram(t, f, t.TempDir(), 42)
	d.must(t, http.MethodPut, "/api/settings/providers/routine", map[string]any{"api": "openai-completions", "baseUrl": provider.URL + "/v1", "models": []string{"routine"}}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "routine", "modelId": "routine", "thinkingLevel": "off"}, nil)
	body := map[string]any{
		"name": "Silent check", "prompt": "Try to notify",
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC",
		"session": "new", "enabled": true,
		"notification": map[string]any{"mode": "none"},
	}
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", body, &routine, http.StatusCreated)

	// When the Automation runs.
	run := d.runNow(t, routine["id"].(string))
	gotRun := settledRoutine(t, d, routine["id"].(string), run.ID)
	if gotRun.Outcome != "unchanged" {
		t.Fatalf("run = %+v, want unchanged", gotRun)
	}

	// Then notify_user is denied and no outbound message is queued.
	if !sawDenial.Load() {
		t.Fatal("notify_user was not denied when automation notifications are off")
	}
	if n := count(t, sessionDB(t, d), `SELECT count(*) FROM outbox_messages WHERE kind IN ('proactive', 'file', 'automation')`); n != 0 {
		t.Fatalf("notifications-off automation queued %d outbound messages", n)
	}
}
