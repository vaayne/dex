package app_test

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUserReceivesOversizedTelegramReplyInOrder(t *testing.T) {
	t.Parallel()
	e := newMainEntry(t, "telegram")
	answer := strings.Repeat("全文。\n\n", 501) + "正文结束"
	e.send(answer)
	conn := controlWriteDB(t, e.dir)
	eventually(t, "two confirmed Telegram parts", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND status='sent' AND json_array_length(remote_ids)=2")
		return n == 1, n
	})
	got := e.sends()
	if len(got) != 2 || strings.Join(strings.Fields(got[0].Text+got[1].Text), "") != strings.Join(strings.Fields("echo: "+answer), "") {
		t.Fatalf("expected the complete answer in two parts, got %d", len(got))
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

func TestUserReceivesMaximumAutomationSummaryInChannel(t *testing.T) {
	t.Parallel()
	e := newMainEntry(t, "telegram")
	e.send("establish route")
	e.wait(t, "echo: establish route")
	d := e.d
	d.setModel(t, "tool")
	var targets struct {
		Targets []struct {
			ID string `json:"id"`
		} `json:"targets"`
	}
	d.must(t, http.MethodGet, "/api/bots/default/notification-targets", nil, &targets)
	if len(targets.Targets) != 1 {
		t.Fatalf("notification targets: %+v", targets)
	}
	summary := strings.Repeat("甲", 999) + "尾"
	var routine map[string]any
	d.must(t, http.MethodPost, "/api/bots/default/automations", map[string]any{
		"name": "核验", "prompt": "automation_report " + taskJSON(t, map[string]any{"outcome": "changed", "summary": summary}),
		"schedule": map[string]any{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "new", "enabled": true,
		"notification": map[string]any{"mode": "target", "targetId": targets.Targets[0].ID},
	}, &routine, http.StatusCreated)
	id := routine["id"].(string)
	settledRoutine(t, d, id, d.runNow(t, id).ID)
	eventually(t, "maximum Automation summary delivered in one message", func() (bool, any) {
		sends := e.sends()
		return len(sends) == 2 && sends[1].Text == "核验: changed\n\n"+summary, len(sends)
	})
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
			eventually(t, "WeChat notice marked sent", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='proactive' AND status='sent'")
				return n == 1, n
			})
		})
	}
}
