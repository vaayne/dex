package app_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUserReceivesOversizedTelegramReplyInOrder(t *testing.T) {
	t.Parallel()
	// Given a paired bot and an answer longer than a platform message.
	f := newFakeTelegram(t)
	dir := t.TempDir()
	d := startTelegram(t, f, dir, 42)
	answer := strings.Repeat("stream ", 5000) + "END OF ANSWER"
	encoded := taskJSON(t, answer)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, `data: {"id":"fixture","choices":[{"index":0,"delta":{"role":"assistant","content":%s},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n", encoded)
	}))
	t.Cleanup(model.Close)
	d.must(t, http.MethodPut, "/api/settings/providers/fixture", map[string]any{"api": "openai-completions", "baseUrl": model.URL + "/v1", "models": []string{"fixture"}}, nil)
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{"name": "Dex", "provider": "fixture", "modelId": "fixture", "thinkingLevel": "off"}, nil)
	w := d.watch(t, d.mainSession(t))
	// When the owner sends a message and the model returns the large answer.
	f.message(1, 42, 7, "Show the full answer")
	// Then typing has no text, and the final answer arrives in two complete messages.
	if typing := f.nextEvent(t, "sendChatAction"); typing.Text != "" {
		t.Fatalf("typing contains text: %q", typing.Text)
	}
	w.until(t, "full answer in Web", func(tr *transcript) bool {
		for _, item := range tr.items {
			if item.Kind == "assistant" && strings.Contains(item.Text, "END OF ANSWER") {
				return true
			}
		}
		return false
	})

	var received strings.Builder
	for range 2 {
		got := f.next(t)
		checkRichPayload(t, got)
		received.WriteString(got.Text)
	}
	if got := strings.ReplaceAll(received.String(), " ", ""); got != strings.ReplaceAll(answer, " ", "") {
		t.Fatalf("expected the entire answer in order, received %d bytes", len(got))
	}
	conn := controlWriteDB(t, dir)
	eventually(t, "two confirmed Telegram parts", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND status='sent' AND json_array_length(remote_ids)=2")
		return n == 1, n
	})
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.requests) != 2 || f.requests[0].Method != "sendRichMessage" || f.requests[1].Method != "sendRichMessage" {
		t.Fatalf("expected two Rich Messages, received %d body requests", len(f.requests))
	}
}

func TestUserReceivesOnlyTheFinalFeishuCard(t *testing.T) {
	t.Parallel()
	// Given a paired Feishu conversation and a run paused in a local tool.
	f := newFakeFeishu(t)
	dir := t.TempDir()
	d := startFeishu(t, f, dir)
	pairFeishu(t, d, f)
	d.setModel(t, "bash")
	f.mu.Lock()
	before := len(f.messages)
	f.mu.Unlock()
	f.text(t, "final-only", "owner", "p2p", taskGate(t, dir, "feishu-card")+"; printf final-only")
	waitTaskFile(t, filepath.Join(dir, "feishu-card.pid"))
	// When the owner waits for the run, no temporary body appears.
	f.mu.Lock()
	pending := len(f.messages) - before
	f.mu.Unlock()
	if pending != 0 {
		t.Fatalf("received %d messages before settlement", pending)
	}
	releaseResultGate(t, dir, "feishu-card")
	// Then the platform receives one final card and no edits.
	f.waitReply(t, "final-only")
	f.mu.Lock()
	defer f.mu.Unlock()
	if got := len(f.messages) - before; got != 1 || f.methods[len(f.methods)-1] != "POST" {
		t.Fatalf("expected one new card, received %d messages via %v", got, f.methods)
	}
}

func TestUserReceivesLongChineseTelegramReplyInFull(t *testing.T) {
	t.Parallel()
	// Given a paired bot and an answer over 4,000 bytes that fits one message.
	f := newFakeTelegram(t)
	startTelegram(t, f, t.TempDir(), 42)
	answer := strings.Repeat("归档通知。", 350) + "正文结束"
	// When the owner asks for the answer.
	f.message(1, 42, 7, answer)
	// Then the response contains the complete answer without a Web reference.
	if got := f.next(t); !strings.Contains(got.Text, answer) || strings.Contains(got.Text, "Full answer in Web.") {
		t.Fatalf("expected the full Chinese reply, got %d bytes (Web reference: %v)", len(got.Text), strings.Contains(got.Text, "Full answer in Web."))
	}
}

const archiveLayoutFixture = `**Dex 有两种可恢复的归档：Session 归档是把会话收起来，Bot 归档是停用整个 Bot。两者都不删除数据，但恢复也不会撤销归档时的全部副作用。** 另有一处历史 Telegram 群聊迁移，属于一次性封存，不是日常自动归档。

**1. Session：工作可以继续，问题却会被关闭。**

普通独立聊天和子会话可以归档；Main、普通只读渠道和专用 Automation 会话不可以。

- 停止后台活动
- 关闭问题

2. 恢复 Bot
3. 检查 ` + "`status`" + ` 和[恢复说明](https://example.test/restore)

| 操作 | 结果 |
| --- | --- |
| 恢复 | 会话可用 |`

func TestUserReadsOneFormattedArchiveNoticeFromEveryEntry(t *testing.T) {
	t.Parallel()
	if utf8.RuneCountInString(archiveLayoutFixture) > 1000 {
		t.Fatal("fixture exceeds the Automation summary limit")
	}
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			// Given a paired bot and the same report in all three delivery paths.
			dir := t.TempDir()
			var d *dex
			var reply func(string)
			var next func(string) string
			switch platform {
			case "telegram":
				f := newFakeTelegram(t)
				d = startTelegram(t, f, dir, 42)
				reply = func(s string) { f.message(1, 42, 7, s) }
				next = func(_ string) string { got := f.next(t); checkRichPayload(t, got); return got.RichHTML }
			case "feishu":
				f := newFakeFeishu(t)
				d = startFeishu(t, f, dir)
				pairFeishu(t, d, f)
				reply = func(s string) { f.text(t, "formatted-archive", "owner", "p2p", s) }
				consumed := 0
				next = func(marker string) string {
					var found string
					eventually(t, "one Feishu archive card", func() (bool, any) {
						f.mu.Lock()
						defer f.mu.Unlock()
						for ; consumed < len(f.messages); consumed++ {
							if m := f.messages[consumed]; strings.Contains(m, marker) && strings.Contains(m, "恢复说明") {
								found = m
								consumed++
								return true, consumed
							}
						}
						return false, consumed
					})
					return found
				}
			case "wechat":
				f := newFakeWechat(t)
				d = startWechat(t, f, dir)
				connectWechat(t, d)
				reply = func(s string) { f.batch("formatted-archive", wxText(1, "owner", s)) }
				next = func(_ string) string { return wxSentText(f.next(t)) }
			}
			// When the owner receives a reply, a notify_user notice, and an Automation result.
			reply(archiveLayoutFixture)
			gotReply := next("echo: ")
			main := d.mainSession(t)
			d.setModel(t, "tool")
			d.send(t, main, "notify_user "+taskJSON(t, map[string]any{"content": archiveLayoutFixture, "channel": platform}))
			gotNotice := next("Dex 有两种")
			var targets struct {
				Targets []struct {
					ID string `json:"id"`
				} `json:"targets"`
			}
			d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
			if len(targets.Targets) != 1 {
				t.Fatalf("targets=%+v", targets)
			}
			var routine map[string]any
			d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
				"name": "归档核验", "prompt": "automation_report " + taskJSON(t, map[string]string{"outcome": "changed", "summary": archiveLayoutFixture}),
				"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true,
				"notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID},
			}, &routine, http.StatusCreated)
			id := routine["id"].(string)
			run := d.runNow(t, id)
			settledRoutine(t, d, id, run.ID)
			gotAutomation := next("归档核验: changed")
			// Then each path shows whole content and the platform layout; storage remains original.
			for kind, got := range map[string]string{"reply": gotReply, "proactive": gotNotice, "automation": gotAutomation} {
				for _, text := range []string{"Dex 有两种", "恢复说明", "https://example.test/restore", "status", "会话可用"} {
					if strings.Count(got, text) != 1 {
						t.Fatalf("%s lost or duplicated %q: %q", kind, text, got)
					}
				}
				if strings.Contains(got, "Full answer in Web.") {
					t.Fatalf("%s was truncated: %q", kind, got)
				}
				switch platform {
				case "telegram":
					for _, tag := range []string{"<h3>1. Session", "<ul>", `<ol start="2">`, "<code>status</code>", "<table>"} {
						if !strings.Contains(got, tag) {
							t.Fatalf("%s missing %s: %q", kind, tag, got)
						}
					}
				case "feishu":
					for _, tag := range []string{`"schema":"2.0"`, "### 1. Session", "| 操作 | 结果 |"} {
						if !strings.Contains(got, tag) {
							t.Fatalf("%s missing %s: %q", kind, tag, got)
						}
					}
				case "wechat":
					if !strings.Contains(got, "\n\n### 1. Session") || !strings.Contains(got, "\n\n| 操作 | 结果 |") {
						t.Fatalf("%s missing block spacing: %q", kind, got)
					}
				}
			}
			var body string
			conn := controlWriteDB(t, dir)
			if err := conn.QueryRowContext(t.Context(), "SELECT body FROM outbox_messages WHERE kind='automation'").Scan(&body); err != nil {
				t.Fatal(err)
			}
			if body != "归档核验: changed\n"+archiveLayoutFixture {
				t.Fatalf("stored Automation body changed: %q", body)
			}
			switch platform {
			case "telegram":
				if !strings.Contains(gotAutomation, "<p>归档核验: changed</p>\n\n<p><b>Dex") {
					t.Fatal(gotAutomation)
				}
			case "feishu":
				if !strings.Contains(gotAutomation, `"content":"归档核验: changed"},{"tag":"markdown","content":"**Dex`) {
					t.Fatal(gotAutomation)
				}
			case "wechat":
				if !strings.HasPrefix(gotAutomation, "归档核验: changed\n\n**Dex") {
					t.Fatal(gotAutomation)
				}
			}
			eventually(t, "three single durable deliveries", func() (bool, any) {
				total := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE instr(body,'Dex 有两种')>0 AND status='sent'")
				return total == 3, total
			})
		})
	}
}

func TestUserWeChatReceivesEveryPartOfLongNotice(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, body, visible string
		parts               int
	}{
		{"at limit", strings.Repeat("甲", 2000), strings.Repeat("甲", 2000), 1},
		{"one over limit", strings.Repeat("甲", 2000) + "尾", strings.Repeat("甲", 2000) + "尾", 2},
		{"spec remains a summary", "```spec\n{\"LEAK\":0}\n```", "Interactive UI", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given a paired channel with a valid context token.
			f := newFakeWechat(t)
			dir := t.TempDir()
			d := startWechat(t, f, dir)
			connectWechat(t, d)
			f.batch("layout-test", wxText(1, "owner", "establish context"))
			f.next(t)
			// When a native turn sends the notice.
			d.setModel(t, "tool")
			d.send(t, d.mainSession(t), "notify_user "+taskJSON(t, map[string]any{"content": tc.body, "channel": "wechat"}))
			// Then every part respects the limit and the notice is complete at the exact boundary.
			var body strings.Builder
			for range tc.parts {
				got := wxSentText(f.next(t))
				if n := utf8.RuneCountInString(got); n == 0 || n > 2000 {
					t.Fatalf("unexpected WeChat part size: %d runes", n)
				}
				body.WriteString(got)
			}
			if got := body.String(); !strings.Contains(got, tc.visible) || strings.Contains(got, "Full answer in Web.") || strings.Contains(got, "LEAK") {
				t.Fatalf("notice lost visible content or exposed a summary-only block: %q", got)
			}
			conn := controlWriteDB(t, dir)
			eventually(t, "WeChat notice marked sent with expected part count", func() (bool, any) {
				n := count(t, conn, `SELECT count(*) FROM outbox_messages WHERE kind='proactive' AND status='sent'
					AND coalesce(json_extract(rendered_message, '$.multipart'), 1)=?`, tc.parts)
				return n == 1, n
			})
		})
	}
}

func TestUserReceivesLongChineseFeishuReplyInFull(t *testing.T) {
	t.Parallel()
	// Given a paired bot and a Chinese answer over 4,000 bytes.
	f := newFakeFeishu(t)
	d := startFeishu(t, f, t.TempDir())
	pairFeishu(t, d, f)
	answer := "独立归档回执：" + strings.Repeat("归档通知。", 350) + "正文结束"
	// When the owner asks for the answer, the whole document fits one card.
	f.text(t, "full-archive", "owner", "p2p", answer)
	f.waitReply(t, "独立归档回执：")
	// Then the card contains the entire answer instead of a Web extract.
	f.mu.Lock()
	defer f.mu.Unlock()
	got := f.sends[len(f.sends)-1]
	if !strings.Contains(got.Content, answer) || strings.Contains(got.Content, "Full answer in Web.") || got.Kind != "interactive" || got.Bytes > 29000 {
		t.Fatalf("unexpected Feishu card, size=%d", got.Bytes)
	}
}
