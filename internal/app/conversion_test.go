package app_test

import (
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/channel/pairing"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserConvertedMainSurvivesRestart(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	// Given a Bot with a Main, a delivery in another Project and an uploaded file.
	var source apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Lab", "provider": "faux", "modelId": "shout"}, &source, 201)
	base := "/api/bots/" + source.ID
	var main sessionListItem
	d.must(t, "GET", base+"/sessions/main", nil, &main)
	path := fmt.Sprintf("%s/sessions/%d", base, main.ID)
	send := func(text string) int64 {
		watch := d.watchPath(t, path+"/events")
		d.must(t, "POST", path+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": text}, nil, 202)
		watch.until(t, "reply", answeredWith(text))
		last := watch.tr.items[len(watch.tr.items)-1]
		if !strings.HasPrefix(last.Text, "shout:") {
			t.Fatalf("lost source model for %q: %s", text, last.Model)
		}
		return last.EntryID
	}
	entry := send("before")
	var fork struct {
		SessionID int64 `json:"sessionId"`
	}
	d.must(t, "POST", path+"/fork", map[string]any{"entryId": entry}, &fork, 201)
	code, raw := d.uploadForBot(t, source.ID, "file", "sample.txt", []byte("synthetic attachment"))
	var file attachment
	if code != 201 || json.Unmarshal([]byte(raw), &file) != nil {
		t.Fatalf("upload %d %s", code, raw)
	}
	conn := taskResultDB(t, dir)
	q := sqlc.New(conn)
	var other bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Other"}, &other, 201)
	var task api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"projectId": other.ID, "title": "Inspect", "assigneeBotId": source.ID, "status": "in_progress"}, &task, 201)
	waitQuiet(t, conn)
	if task.ResponsibleSessionId == nil {
		t.Fatal("no delivery session")
	}
	delivery := *task.ResponsibleSessionId
	path = fmt.Sprintf("%s/sessions/%d", base, delivery)
	send("other-before")
	waitQuiet(t, conn)
	ctx := t.Context()
	before, err := q.GetSession(ctx, main.ID)
	if err != nil || !before.ExecutionID.Valid {
		t.Fatalf("before=%+v err=%v", before, err)
	}
	var automation api.Automation
	d.must(t, "POST", base+"/automations", map[string]any{"name": "Check", "prompt": "scheduled", "schedule": map[string]string{"kind": "daily", "time": "09:00"}, "timeZone": "UTC", "session": "reuse", "enabled": false}, &automation, 201)
	subscription := uuid.NewV7().String()
	writer := controlWriteDB(t, dir)
	if _, err := writer.ExecContext(ctx, "INSERT INTO plugins(name,enabled) VALUES ('fixture',1)"); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, "INSERT INTO event_subscriptions(id,plugin_name,name,enabled,config,bot_id,notify_bot_id) VALUES (?,'fixture','Feed',1,'{}','default',?)", subscription, source.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.ExecContext(ctx, "INSERT INTO sessions(id,bot_id,channel_key,title,created_at) VALUES ((SELECT last_id+1 FROM session_id_watermark WHERE id=1),?,?,'Feed',1)", source.ID, "event:"+subscription+":"+source.ID); err != nil {
		t.Fatal(err)
	}
	records := func() [3]int {
		t.Helper()
		var n [3]int
		err := conn.QueryRowContext(ctx, `SELECT count(DISTINCT r.record_type), count(DISTINCT r.id),count(d.seq)
 FROM exec_record_ids r LEFT JOIN exec_document_revisions d ON d.document_id=r.id
`).Scan(&n[0], &n[1], &n[2])
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	original := records()
	if original[0] != 5 || original[2] == 0 {
		t.Fatalf("incomplete execution fixture: %v", original)
	}
	// When the Owner confirms and replays a lost receipt after the identity is gone.
	var p bot.ConversionPreview
	d.must(t, "GET", base+"/conversion", nil, &p)
	request := "/api/project-conversions/" + uuid.NewV7().String()
	bodyIn := map[string]string{"sourceId": source.ID, "digest": p.Digest}
	var receipt api.ConversionReceipt
	d.must(t, "POST", request, bodyIn, &receipt, 202)
	eventually(t, "conversion", func() (bool, any) {
		d.must(t, "GET", request, nil, &receipt)
		return receipt.Phase == "complete", receipt.Phase
	})
	d.must(t, "GET", base, nil, nil, 404)
	d.must(t, "POST", request, bodyIn, &receipt, 202)
	if got := records(); got != original {
		t.Fatalf("execution records changed: %v -> %v", original, got)
	}
	// Both scopes accept work on the hot server. The third Bot keeps its own model.
	path = fmt.Sprintf("/api/bots/coordinator/sessions/%d", delivery)
	send("other-hot")
	path = fmt.Sprintf("/api/bots/coordinator/sessions/%d", fork.SessionID)
	send("fork-hot")
	unrelated := fmt.Sprintf("/api/bots/default/sessions/%d", d.mainSession(t))
	observed := d.watchPath(t, unrelated+"/events")
	d.must(t, "POST", unrelated+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "unrelated"}, nil, 202)
	observed.until(t, "unrelated Bot", answeredWith("echo: unrelated"))
	waitQuiet(t, conn)
	// Then the same Session resumes from its exact native conversation after restart.
	d.stop()
	d = startDex(t, dir, "")
	path = fmt.Sprintf("/api/bots/coordinator/sessions/%d", main.ID)
	status, body := d.call(t, "GET", path+"/history?before=9007199254740991", nil)
	if status != 200 || !strings.Contains(body, "shout: before") || strings.Contains(body, "fork-hot") || strings.Contains(body, "other-hot") {
		t.Fatalf("history %d %s", status, body)
	}
	send("after")
	mainPath := path
	path = fmt.Sprintf("/api/bots/coordinator/sessions/%d", delivery)
	status, body = d.call(t, "GET", path+"/history?before=9007199254740991", nil)
	if status != 200 || !strings.Contains(body, "other-before") || !strings.Contains(body, "other-hot") || strings.Contains(body, "shout: before") {
		t.Fatalf("other history %d %s", status, body)
	}
	send("other-after")
	path = mainPath
	var scopes int
	if err := conn.QueryRowContext(ctx, "SELECT count(DISTINCT r.project_id) FROM conversation_profiles r JOIN sessions s ON s.execution_id=r.conversation_id WHERE s.id IN (?,?)", main.ID, delivery).Scan(&scopes); err != nil || scopes != 2 {
		t.Fatalf("runtime count %d err=%v", scopes, err)
	}
	uploadPath := "/api/bots/coordinator/uploads/" + file.ID
	d.must(t, "GET", uploadPath, nil, nil, 404)
	status, body = d.call(t, "GET", fmt.Sprintf("%s?sessionId=%d", uploadPath, main.ID), nil)
	if status != 200 || body != "synthetic attachment" {
		t.Fatalf("attachment %d %s", status, body)
	}
	watch := d.watchPath(t, path+"/events")
	d.must(t, "POST", path+"/messages", map[string]any{"id": uuid.NewV7().String(), "text": "reuse", "attachments": []string{file.ID}}, nil, 202)
	watch.until(t, "attachment reply", answeredWith("reuse"))
	waitQuiet(t, conn)
	var event api.EventSubscriptionSession
	d.must(t, "GET", "/api/settings/events/"+subscription+"/session", nil, &event)
	if event.BotId != "coordinator" || event.SessionId == main.ID {
		t.Fatalf("event=%+v", event)
	}
	path = fmt.Sprintf("/api/bots/coordinator/sessions/%d", event.SessionId)
	send("tuning")
	var run api.AutomationRun
	runPath := "/api/bots/coordinator/automations/" + automation.ID + "/run"
	d.must(t, "POST", runPath, nil, &run, 202)
	waitQuiet(t, conn)
	scheduled, err := q.GetSession(ctx, run.SessionID)
	if err != nil || scheduled.ProjectID.String != receipt.ProjectId || scheduled.BotID != "coordinator" {
		t.Fatalf("scheduled=%+v err=%v", scheduled, err)
	}
	var repeated api.AutomationRun
	d.must(t, "POST", runPath, nil, &repeated, 202)
	waitQuiet(t, conn)
	if repeated.SessionID != run.SessionID {
		t.Fatalf("lost reuse: %+v %+v", run, repeated)
	}
	after, err := q.GetSession(ctx, main.ID)
	if err != nil || after.ExecutionID != before.ExecutionID || after.BotID != "coordinator" {
		t.Fatalf("after=%+v err=%v", after, err)
	}
}

func TestUserKeepsChannelAfterConversion(t *testing.T) {
	t.Parallel()
	// Given a dedicated synthetic Telegram account paired to an ordinary Bot.
	f := newFakeTelegram(t)
	dir := t.TempDir()
	d := startDex(t, dir, f.srv.URL)
	d.setModel(t, "echo")
	var source apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Lab", "provider": "faux", "modelId": "shout"}, &source, 201)
	base := "/api/bots/" + source.ID
	d.must(t, "PUT", d.channel(t, source.ID, "telegram")+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	send := func(id int64, text string) {
		t.Helper()
		f.message(id, 42, 7, text)
		if got := f.next(t); got.ChatID != 7 || got.Text != "shout: "+text {
			t.Fatalf("channel response %+v", got)
		}
	}
	send(1, "before")
	var p bot.ConversionPreview
	d.must(t, "GET", base+"/conversion", nil, &p)
	// When conversion deletes the source identity, the listener keeps its cursor.
	request := "/api/project-conversions/" + uuid.NewV7().String()
	var receipt api.ConversionReceipt
	d.must(t, "POST", request, map[string]string{"sourceId": source.ID, "digest": p.Digest}, &receipt, 202)
	eventually(t, "channel conversion", func() (bool, any) {
		d.must(t, "GET", request, nil, &receipt)
		return receipt.Phase == "complete", receipt.Phase
	})
	send(2, "hot")
	d.stop()
	d = startDex(t, dir, f.srv.URL)
	send(3, "restart")
	// Then every reply belongs to the old Main and no replacement exists.
	conn := taskResultDB(t, dir)
	var count int
	if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM sessions WHERE bot_id=?", source.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("orphaned sessions %d %v", count, err)
	}
	if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM submissions WHERE session_id=? AND source='user'", p.MainSessionID).Scan(&count); err != nil || count != 3 {
		t.Fatalf("Main messages %d %v", count, err)
	}
}

func TestUserConvertsRunningMain(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tg := newFakeTelegram(t)
	d := startDexWith(t, app.Config{DataDir: dir, TelegramAPIURL: tg.srv.URL, Version: "test"})
	d.setModel(t, "echo")
	var source apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Lab", "provider": "faux", "modelId": "bash"}, &source, 201)
	base := "/api/bots/" + source.ID
	var main sessionListItem
	d.must(t, "GET", base+"/sessions/main", nil, &main)
	channel := d.channel(t, source.ID, "telegram")
	d.must(t, "PUT", channel+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	post := func(text string) string {
		id := uuid.NewV7().String()
		d.must(t, "POST", fmt.Sprintf("%s/sessions/%d/messages", base, main.ID), map[string]string{"text": text, "id": id}, nil, 202)
		return id
	}
	// Given an admitted Main command that cannot finish before the receipt.
	var p bot.ConversionPreview
	d.must(t, "GET", base+"/conversion", nil, &p)
	request := "/api/project-conversions/" + uuid.NewV7().String()
	// The command itself requests conversion. It cannot reach the gate if
	// confirmation waits for the initiating turn to finish.
	command := fmt.Sprintf(`curl --noproxy '*' -fsS -H 'Content-Type: application/json' -d '{"sourceId":"%s","digest":"%s"}' '%s' && { %s; }`, source.ID, p.Digest, d.srv.URL+request, taskGate(t, dir, "drain"))
	post(command)
	waitTaskFile(t, filepath.Join(dir, "drain.pid"))
	var receipt api.ConversionReceipt
	d.must(t, "GET", request, nil, &receipt)
	if receipt.Phase != "draining" {
		t.Fatalf("premature transfer: %s", receipt.Phase)
	}
	// When a second message arrives during drain, the command stays queued.
	marker := filepath.Join(dir, "queued.output")
	id := post(fmt.Sprintf("echo queued >> '%s'", marker))
	conn := taskResultDB(t, dir)
	q := sqlc.New(conn)
	sub, err := q.GetSubmission(t.Context(), id)
	if err != nil || sub.AdmittedAt.Valid || sub.Status != "pending" {
		t.Fatalf("held=%+v err=%v", sub, err)
	}
	// A Channel input shares the same fence as the Owner's web input.
	tg.message(30, 42, 42, "echo channel-drained")
	eventually(t, "two held inputs", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM conversion_inputs i JOIN submissions s ON s.id=i.submission_id WHERE s.session_id=? AND s.admitted_at IS NULL", main.ID)
		return n == 2, n
	})
	releaseResultGate(t, dir, "drain")
	// Then the same durable input runs once under the original Session.
	eventually(t, "converted", func() (bool, any) {
		d.must(t, "GET", request, nil, &receipt)
		return receipt.Phase == "complete", receipt.Phase
	})
	waitTaskChannelText(t, tg, "channel-drained")
	waitQuiet(t, conn)
	if got := waitTaskFile(t, marker); strings.TrimSpace(got) != "queued" {
		t.Fatalf("duplicate execution %q", got)
	}
	sub, err = q.GetSubmission(t.Context(), id)
	if err != nil || sub.Status != "done" || sub.SessionID != main.ID {
		t.Fatalf("released=%+v err=%v", sub, err)
	}
}

func TestUserConvertsPairedChannels(t *testing.T) {
	t.Parallel()
	tg, fs, wx := newFakeTelegram(t), newFakeFeishu(t), newFakeWechat(t)
	cfg := app.Config{DataDir: t.TempDir(), TelegramAPIURL: tg.srv.URL, FeishuAPIURL: fs.server.URL, WechatAPIURL: wx.srv.URL, WechatCDNURL: wx.srv.URL + "/c2c", WechatHTTPClient: wx.srv.Client(), Version: "test"}
	d := startDexWith(t, cfg)
	d.setModel(t, "echo")
	host := d.createCoder(t)
	base := "/api/bots/" + host.ID
	paths := map[string]string{}
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		paths[platform] = d.channel(t, host.ID, platform)
	}
	d.must(t, "PUT", paths["telegram"]+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
	var setup struct {
		PairingCode string `json:"pairingCode"`
	}
	d.must(t, "PUT", paths["feishu"]+"/feishu", map[string]string{"appId": "app", "appSecret": "fixture", "brand": "feishu"}, &setup)
	fs.text(t, "pair", "owner", "p2p", "/pair "+setup.PairingCode)
	fs.waitReply(t, "Paired.")
	var login wechatLogin
	d.must(t, "POST", paths["wechat"]+"/wechat/login", nil, &login)
	d.must(t, "POST", paths["wechat"]+"/wechat/login/"+login.ID+"/poll", map[string]string{}, &login)
	var empty api.ChannelBinding
	d.must(t, "POST", "/api/channels", map[string]any{"platform": "telegram", "target": api.ChannelTarget{Type: "bot", Id: host.ID}}, &empty, 201)
	paths["unpaired"] = "/api/channels/" + empty.Id
	var targets pairing.NotificationTargets
	d.must(t, "GET", base+"/notification-targets", nil, &targets)
	if len(targets.Targets) != 3 {
		t.Fatalf("target count: %d", len(targets.Targets))
	}
	var primary string
	for _, target := range targets.Targets {
		if target.Peer == "telegram:42" {
			primary = target.ID
		}
	}
	if primary == "" {
		t.Fatal("missing Telegram pairing")
	}
	d.must(t, "PUT", base+"/notification-targets", map[string]string{"targetId": primary}, nil)
	before := map[string]api.ChannelBinding{}
	for k, path := range paths {
		var view api.ChannelResource
		d.must(t, "GET", path, nil, &view)
		before[k] = view.Binding
	}
	var p bot.ConversionPreview
	d.must(t, "GET", base+"/conversion", nil, &p)
	request := "/api/project-conversions/" + uuid.NewV7().String()
	var receipt api.ConversionReceipt
	d.must(t, "POST", request, map[string]string{"sourceId": host.ID, "digest": p.Digest}, &receipt, 202)
	eventually(t, "bound project", func() (bool, any) {
		d.must(t, "GET", request, nil, &receipt)
		return receipt.Phase == "complete", receipt.Phase
	})
	verify := func() {
		t.Helper()
		for k, path := range paths {
			var view api.ChannelResource
			d.must(t, "GET", path, nil, &view)
			want := before[k]
			want.Target = api.ChannelTarget{Type: "project", Id: receipt.ProjectId}
			if view.Binding != want || k == "unpaired" && view.Telegram.Enabled {
				t.Fatalf("binding %s: %+v want %+v", k, view.Binding, want)
			}
		}
	}
	verify()
	conn := controlWriteDB(t, cfg.DataDir)
	if n := count(t, conn, "SELECT count(*) FROM channels WHERE target_session_id=?", p.MainSessionID); n != 4 {
		t.Fatalf("Main bindings: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM execution_profiles WHERE id=? AND primary_notification_target=?", host.ID, primary); n != 1 {
		t.Fatal("lost primary")
	}
	// All platforms explicitly request a retry. Each durable reply must
	// survive a restart and retain the channel and target Session.
	tg.mu.Lock()
	tg.failures["sendRichMessage"] = []platformFailure{{Code: 429, Retry: 5}}
	tg.mu.Unlock()
	fs.mu.Lock()
	fs.retryMessageOnce = "fs-retry"
	fs.mu.Unlock()
	wx.mu.Lock()
	wx.retryMessageOnce = "wx-retry"
	wx.mu.Unlock()
	tg.message(10, 42, 42, "tg-retry")
	fs.text(t, "fs-retry", "owner", "p2p", "fs-retry")
	wx.batch("wx-retry", wxText(10, "owner", "wx-retry"))
	eventually(t, "three pending retries", func() (bool, any) {
		n := count(t, conn, "SELECT count(DISTINCT channel_id) FROM outbox_messages WHERE session_id=? AND kind='reply' AND status='pending' AND retry_at>0", p.MainSessionID)
		return n == 3, n
	})
	d.stop()
	// A crash can also interrupt a fourth delivery after the platform
	// accepted it but before the receipt commit. It must not be sent again.
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO outbox_messages(id,event_id,bot_id,channel_id,session_id,kind,peer,channel_context,body,created_at)
 SELECT 'unknown','unknown',bot_id,channel_id,session_id,'proactive',peer,channel_context,'unknown',created_at
 FROM outbox_messages WHERE channel='telegram' AND kind='reply' LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	if n, err := sqlc.New(conn).ClaimConversionSend(t.Context(), "unknown"); err != nil || n != 1 {
		t.Fatalf("claim %d %v", n, err)
	}
	if _, err := conn.ExecContext(t.Context(), "UPDATE outbox_messages SET retry_at=1 WHERE status='pending' AND session_id=?", p.MainSessionID); err != nil {
		t.Fatal(err)
	}
	d = startDexWith(t, cfg)
	verify()
	if count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id='unknown' AND status='failed'") != 1 {
		t.Fatal("unconfirmed send replayed")
	}
	waitTaskChannelText(t, tg, "echo: tg-retry")
	fs.waitReply(t, "echo: fs-retry")
	if got := wxSentText(wx.next(t)); got != "echo: wx-retry" {
		t.Fatal(got)
	}
	eventually(t, "all replies confirmed", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE session_id=? AND kind='reply' AND status='sent'", p.MainSessionID)
		return n == 3, n
	})
	// Even the SDK must not repeat a create after the platform drops the response.
	fs.mu.Lock()
	fs.dropReplyOnce = "fs-unknown"
	fs.mu.Unlock()
	fs.text(t, "fs-unknown", "owner", "p2p", "fs-unknown")
	eventually(t, "Feishu delivery outcome", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE session_id=? AND kind='reply' AND status IN ('failed','sent')", p.MainSessionID)
		return n == 4, n
	})
	fs.mu.Lock()
	attempts := 0
	for _, send := range fs.sends {
		if strings.Contains(send.Content, "fs-unknown") {
			attempts++
		}
	}
	fs.mu.Unlock()
	if attempts != 1 || count(t, conn, "SELECT count(*) FROM outbox_messages WHERE session_id=? AND kind='reply' AND status='failed'", p.MainSessionID) != 1 {
		t.Fatalf("unconfirmed Feishu attempts: %d", attempts)
	}
	// Switching away invalidates old delivery receipts. A duplicate update
	// must not become an input on the next Main.
	main := d.mainSession(t)
	switchChannel(t, d, paths["telegram"], main, 204)
	if count(t, conn, "SELECT count(*) FROM execution_profiles WHERE id=? AND primary_notification_target IS NOT NULL", host.ID) != 0 {
		t.Fatal("stale primary after switch")
	}
	tg.message(10, 42, 42, "tg-retry")
	tg.message(11, 42, 42, "new-main")
	waitTaskChannelText(t, tg, "echo: new-main")
	if n := count(t, conn, "SELECT count(*) FROM submissions WHERE session_id=? AND source='user'", main); n != 1 {
		t.Fatalf("misdirected input: %d", n)
	}
	if n := count(t, conn, "SELECT count(*) FROM submissions WHERE session_id=? AND source='user'", p.MainSessionID); n != 4 {
		t.Fatalf("converted inputs: %d", n)
	}
}

func TestUserConversionLimitsHotProjectGrants(t *testing.T) {
	t.Parallel()
	// Given one private profile with an existing Project and a shared MCP server.
	s := startBots(t)
	d := s.d
	d.setModel(t, "spawn")
	saveVault(t, d, "default", "dex", "BEFORE_GRANT", "synthetic")
	logDir := t.TempDir()
	seedMCP(t, s.dir, "", map[string]any{"probe": httpServer(t, logDir)})
	var other bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Existing"}, &other, 201)
	parent := botSession{bots: s, bot: "coordinator", id: other.MainSessionID}
	child := parent.newChild(map[string]any{"bot": "Coder", "title": "Probe", "provider": "faux", "modelId": "tool", "message": crossMarkerCall})
	waitResults(t, s.conn, parent.id, 1)
	existing := child.conversation(t)
	base := "/api/bots/" + s.b.ID
	var main sessionListItem
	d.must(t, "GET", base+"/sessions/main", nil, &main)
	d.must(t, "PUT", fmt.Sprintf("%s/sessions/%d/settings", base, main.ID), map[string]string{"provider": "faux", "modelId": "tool", "thinkingLevel": "off"}, nil)
	var preview bot.ConversionPreview
	d.must(t, "GET", base+"/conversion", nil, &preview)
	path := "/api/project-conversions/" + uuid.NewV7().String()
	var receipt api.ConversionReceipt
	d.must(t, "POST", path, map[string]string{"sourceId": s.b.ID, "digest": preview.Digest}, &receipt, 202)
	eventually(t, "conversion", func() (bool, any) {
		d.must(t, "GET", path, nil, &receipt)
		return receipt.Phase == "complete", receipt.Phase
	})
	d.must(t, "GET", base+"/vault", nil, nil, 404)
	d.must(t, "GET", base+"/sessions/main", nil, nil, 404)
	call := func(id int64, cmd string) string {
		t.Helper()
		// Reload replaces the native stream. Observe the same durable receipt across reconnects.
		c := botSession{bots: s, bot: "coordinator", id: id}
		key := c.send(cmd)
		waitSettled(t, s.conn, key)
		row, err := sqlc.New(s.conn).GetSubmission(t.Context(), key)
		if err != nil || row.Status != "done" {
			t.Fatalf("input %s: %s %v", key, row.Status, err)
		}
		return row.Answer.String
	}
	const probe = `bash {"command":"if test -n \"$BEFORE_GRANT\"; then printf prior; fi; if test -n \"$AFTER_GRANT\"; then printf later; fi; printf checked","vault":true}`
	const appendNote = `mcp__probe__append {"text":"probe"}`
	for _, id := range []int64{main.ID, existing} {
		if got := call(id, crossMarkerCall); got != "tool: from-b" {
			t.Fatalf("session %d inherited another Bot's Vault: %q", id, got)
		}
		if got := call(id, probe); got != "tool: priorchecked" {
			t.Fatalf("session %d prior grants: %q", id, got)
		}
		if got := call(id, appendNote); !strings.Contains(got, "appended") {
			t.Fatalf("session %d MCP: %q", id, got)
		}
	}
	// When the Owner changes global grants on the running app, the other
	// Project must lose revoked grants and never acquire a later one.
	saveVault(t, d, "default", "dex", "AFTER_GRANT", "synthetic-later")
	d.must(t, "DELETE", "/api/bots/default/vault?scope=dex&name=BEFORE_GRANT", nil, nil)
	d.must(t, "DELETE", "/api/integrations/mcp/probe", nil, nil)
	if got := call(main.ID, probe); got != "tool: laterchecked" {
		t.Fatalf("new Project after reload: %q", got)
	}
	if got := call(existing, probe); got != "tool: checked" {
		t.Fatalf("old Project after reload: %q", got)
	}
	before := readNotes(t, logDir)
	for _, id := range []int64{main.ID, existing} {
		if got := call(id, appendNote); strings.Contains(got, "appended") {
			t.Fatalf("session %d used revoked tool", id)
		}
	}
	if readNotes(t, logDir) != before {
		t.Fatal("revoked MCP server was called")
	}
}

func convertSource(t *testing.T, d *dex, source string) bot.ConversionPreview {
	t.Helper()
	var p bot.ConversionPreview
	d.must(t, "GET", "/api/bots/"+source+"/conversion", nil, &p)
	path := "/api/project-conversions/" + uuid.NewV7().String()
	var receipt api.ConversionReceipt
	d.must(t, "POST", path, map[string]string{"sourceId": source, "digest": p.Digest}, &receipt, 202)
	eventually(t, "conversion complete", func() (bool, any) {
		d.must(t, "GET", path, nil, &receipt)
		return receipt.Phase == "complete", receipt.Phase
	})
	return p
}

func spawnSource(t *testing.T, s *bots) botSession {
	t.Helper()
	var a apiBot
	s.d.must(t, "POST", "/api/bots", map[string]string{"name": "Lab", "provider": "faux", "modelId": "spawn"}, &a, 201)
	var main sessionListItem
	s.d.must(t, "GET", "/api/bots/"+a.ID+"/sessions/main", nil, &main)
	return botSession{bots: s, bot: a.ID, id: main.ID}
}

func TestUserConvertedDescendantAutomation(t *testing.T) {
	t.Parallel()
	// Given a second Bot's routine bound to a child of the source Main.
	s := startBots(t)
	parent := spawnSource(t, s)
	child := parent.newChild(map[string]any{"bot": "Coder", "title": "Worker", "message": "hello", "provider": "faux", "modelId": "echo"}).conversation(t)
	waitResults(t, s.conn, parent.id, 1)
	base := "/api/bots/" + s.b.ID + "/automations"
	var routine api.Automation
	s.d.must(t, "POST", base, boundRoutine(child, "bound check"), &routine, 201)
	run := func() {
		t.Helper()
		// A bound routine does not grant the parent's channel access to a different Bot.
		q := sqlc.New(s.conn)
		main, err := q.GetSession(t.Context(), parent.id)
		if err != nil {
			t.Fatal(err)
		}
		children, err := q.ListChannelChildren(t.Context(), sqlc.ListChannelChildrenParams{
			BotID: main.BotID, ParentID: sql.NullInt64{Int64: main.ID, Valid: true},
		})
		if err != nil || len(children) != 0 {
			t.Fatalf("cross-Bot channel children = %d, err = %v", len(children), err)
		}
		var r api.AutomationRun
		s.d.must(t, "POST", base+"/"+routine.ID+"/run", nil, &r, 202)
		if r.SessionID != child || s.conversation(child).bot != s.b.ID {
			t.Fatalf("redirected bound run %+v", r)
		}
		if state := waitSettled(t, s.conn, r.ID); !strings.Contains(state, "echo: bound check") {
			t.Fatalf("bound result %s", state)
		}
		waitQuiet(t, s.conn)
	}
	run()
	// When the Owner converts the parent, the binding follows the child.
	convertSource(t, s.d, parent.bot)
	run()
	// Then a restart retains the binding and the original executor.
	s.d.stop()
	s.d = startDex(t, s.dir, "")
	run()
}

func TestUserConvertedChildModels(t *testing.T) {
	t.Parallel()
	// Given a spawn Bot and an echo Coordinator.
	s := startBots(t)
	parent := spawnSource(t, s)
	workdir := t.TempDir()
	s.d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/workdir", parent.bot, parent.id), map[string]string{"cwd": workdir}, nil)
	convertSource(t, s.d, parent.bot)
	parent.bot = "coordinator"
	// Conversion saves the original Main's workdir as the Project default for all children.
	// Only same-Bot children inherit the Main's model unless explicitly overridden.
	for i, tc := range []struct {
		name, bot, model string
		args             map[string]any
	}{
		{"inherit", "coordinator", "spawn", map[string]any{}},
		{"explicit", "coordinator", "shout", map[string]any{"provider": "faux", "modelId": "shout"}},
		{"cross", s.b.ID, "section", map[string]any{"bot": "Coder"}},
	} {
		tc.args["title"] = tc.name
		tc.args["message"] = "hello"
		child := parent.newChild(tc.args).conversation(t)
		waitResults(t, s.conn, parent.id, i+1)
		if got := s.conversation(child); got.cwd != workdir {
			t.Errorf("%s child cwd %q, want %q", tc.name, got.cwd, workdir)
		}
		if got := s.conversation(child); got.bot != tc.bot || got.model != tc.model {
			t.Errorf("%s child got %s/%s want %s/%s", tc.name, got.bot, got.model, tc.bot, tc.model)
		}
	}
}

func TestUserConvertedTelegramUnknownDelivery(t *testing.T) {
	t.Parallel()
	for name, failure := range map[string]platformFailure{"lost": {Disconnect: true}, "empty": {ShortResult: true}, "gateway": {HTTPStatus: 502}, "invalid": {HTTPStatus: 200}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a converted Main with an active Telegram destination.
			tg := newFakeTelegram(t)
			cfg := app.Config{DataDir: t.TempDir(), TelegramAPIURL: tg.srv.URL, Version: "test"}
			d := startDexWith(t, cfg)
			d.setModel(t, "echo")
			source := d.createCoder(t)
			path := d.channel(t, source.ID, "telegram")
			d.must(t, "PUT", path+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
			p := convertSource(t, d, source.ID)
			tg.message(1, 42, 42, "route")
			waitTaskChannelText(t, tg, "echo: route")
			conn := controlWriteDB(t, cfg.DataDir)
			eventually(t, "initial receipt committed", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND status='sent'")
				return n == 1, n
			})
			eventually(t, "route confirmed", func() (bool, any) {
				n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE kind='reply' AND status='sent'")
				return n == 1, n
			})
			// When Telegram receives part two without confirming it, the first receipt remains durable.
			tg.mu.Lock()
			tg.failures["sendRichMessage"] = []platformFailure{{}, failure}
			tg.mu.Unlock()
			enqueueChannelNotice(t, conn, p.MainSessionID, "telegram:42", "ambiguous", strings.Repeat("x", 34000))
			var status string
			eventually(t, "delivery decision", func() (bool, any) {
				var attempts, confirmed int
				err := conn.QueryRowContext(t.Context(), "SELECT status,attempts,json_array_length(remote_ids) FROM outbox_messages WHERE id='ambiguous'").Scan(&status, &attempts, &confirmed)
				return err == nil && confirmed == 1 && (attempts > 0 || status == "failed"), fmt.Sprint(status, attempts, confirmed, err)
			})
			if status != "failed" {
				t.Fatalf("unknown second part scheduled for retry: %s", status)
			}
			d.stop()
			// Then restart and a later successful reply must not send either part again.
			startDexWith(t, cfg)
			tg.message(2, 42, 42, "barrier")
			waitTaskChannelText(t, tg, "echo: barrier")
			tg.mu.Lock()
			defer tg.mu.Unlock()
			n := 0
			for _, req := range tg.requests {
				if req.Method == "sendRichMessage" && strings.Contains(req.RichHTML, "xxxxxxxx") {
					n++
				}
			}
			if n != 2 {
				t.Fatalf("multipart attempts %d", n)
			}
		})
	}
}

func TestUserConvertedCompactReceipts(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	// Given two Bots and the Coordinator with independent compaction receipts.
	var project bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "Native"}, &project, 201)
	bodies := map[int64]map[string]string{}
	seed := func(botID string, id int64) {
		t.Helper()
		path := fmt.Sprintf("/api/bots/%s/sessions/%d", botID, id)
		w := d.watchPath(t, path+"/events")
		d.must(t, "POST", path+"/messages", map[string]string{"text": "short", "id": uuid.NewV7().String()}, nil, 202)
		w.until(t, "reply", answeredWith("short"))
		waitQuiet(t, taskResultDB(t, dir))
		body := map[string]string{"id": uuid.NewV7().String(), "instructions": botID}
		bodies[id] = body
		d.must(t, "POST", path+"/compact", body, nil, 202)
		w.until(t, "compact receipt", compaction("nothing"))
	}
	seed("coordinator", project.MainSessionID)
	for _, name := range []string{"Alpha", "Beta"} {
		var b apiBot
		d.must(t, "POST", "/api/bots", map[string]string{"name": name, "provider": "faux", "modelId": "echo"}, &b, 201)
		var main sessionListItem
		d.must(t, "GET", "/api/bots/"+b.ID+"/sessions/main", nil, &main)
		seed(b.ID, main.ID)
		convertSource(t, d, b.ID)
	}
	// When the server reopens, each replay must find only its original receipt.
	d.stop()
	d = startDex(t, dir, "")
	for id, body := range bodies {
		path := fmt.Sprintf("/api/bots/coordinator/sessions/%d/compact", id)
		d.must(t, "POST", path, body, nil, 202)
		d.must(t, "POST", path, map[string]string{"id": body["id"], "instructions": "changed"}, nil, 409)
	}
	// Then no replay appended a receipt under a different namespace.
	if n := count(t, taskResultDB(t, dir), "SELECT count(*) FROM exec_documents WHERE kind='dex.compact.receipt'"); n != 3 {
		t.Fatalf("receipts %d", n)
	}
}

func TestUserConvertedCLIProjectGrants(t *testing.T) {
	t.Parallel()
	// Given a CLI profile used by a child in P2 before its Main becomes a Project.
	s := startBots(t)
	d := s.d
	d.setModel(t, "spawn")
	registerCLIProvider(t, d)
	var speech, decisions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/decisions":
			decisions.Add(1)
			fmt.Fprint(w, `{"answers":[{"name":"billing","type":"predicate","probability":0.93}],"usage":{"input_tokens":7,"output_tokens":2}}`)
		case "/audio/speech":
			speech.Add(1)
			fmt.Fprint(w, "RIFF\x26\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x40\x1f\x00\x00\x80\x3e\x00\x00\x02\x00\x10\x00data\x02\x00\x00\x00\x01\x00")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	d.must(t, "PUT", "/api/settings/providers/desk", map[string]string{"directoryId": "openai", "name": "desk", "api": "openai-responses", "baseUrl": server.URL, "apiKey": "fixture"}, nil)
	d.must(t, "PUT", "/api/settings/tool-models", map[string]string{"slot": "decision", "provider": "desk", "modelId": "gpt-6-luna"}, nil, 204)
	d.applied(t)
	var p2 bot.Project
	d.must(t, "POST", "/api/projects", map[string]string{"name": "P2"}, &p2, 201)
	parent := botSession{bots: s, bot: "coordinator", id: p2.MainSessionID}
	child := parent.newChild(map[string]any{"bot": "Coder", "title": "Worker", "message": "hello", "provider": "faux", "modelId": "echo"}).conversation(t)
	waitResults(t, s.conn, parent.id, 1)
	var main sessionListItem
	d.must(t, "GET", "/api/bots/"+s.b.ID+"/sessions/main", nil, &main)
	convertSource(t, d, s.b.ID)
	project, err := sqlc.New(s.conn).ConvertedProject(t.Context(), s.b.ID)
	if err != nil {
		t.Fatal(err)
	}
	d.must(t, "PATCH", "/api/projects/"+project.ID, map[string]string{"instructions": "CLI-replacement"}, nil)
	// When a global speech grant is added, only the new Project can use it.
	d.must(t, "PUT", "/api/settings/tool-models", map[string]string{"slot": "synthesis", "provider": "desk", "modelId": "gpt-4o-mini-tts"}, nil, 204)
	d.applied(t)
	for _, id := range []int64{main.ID, child} {
		dir := t.TempDir()
		release := holdCLIMCP(t, dir)
		path := fmt.Sprintf("/api/bots/coordinator/sessions/%d", id)
		d.must(t, "PUT", path+"/settings", map[string]string{"provider": cliProviderID, "modelId": "default"}, nil)
		d.must(t, "PUT", path+"/workdir", map[string]string{"cwd": dir}, nil)
		turn := (botSession{bots: s, bot: "coordinator", id: id}).send("probe")
		client := connectCLIMCP(t, awaitCLIMCP(t, dir))
		prompt := cliSystemPrompt(t, dir)
		want, absent := "CLI-replacement", "Instruction marker of Coder"
		if id == child {
			want, absent = absent, want
		}
		if strings.Count(prompt, want) != 1 || strings.Contains(prompt, absent) {
			t.Fatal("CLI project instructions crossed profiles")
		}
		// Then both grants still permit the original decision model.
		var args map[string]any
		if err := json.Unmarshal([]byte(`{"state":{"ticket":"charge"},"questions":{"billing":{"type":"bool","instructions":"Billing?","criteria":{"true":"Payment","false":"Other"}}}}`), &args); err != nil {
			t.Fatal(err)
		}
		if got := requireCLIToolText(t, client, "decide", args); !strings.Contains(got, "0.93") {
			t.Fatal(got)
		}
		result := callCLITool(t, client, "audio_synthesize", map[string]any{"text": "hello", "voice": "alloy"})
		if result.IsError != (id == child) {
			t.Fatalf("session %d speech: %s", id, cliMCPText(t, result))
		}
		finishCLIMCP(t, release, d, turn)
	}
	if decisions.Load() != 2 || speech.Load() != 1 {
		t.Fatalf("decision %d speech %d", decisions.Load(), speech.Load())
	}
}

func TestUserDelegationAcrossConversions(t *testing.T) {
	t.Parallel()
	for _, executorFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("executor-first-%t", executorFirst), func(t *testing.T) {
			t.Parallel()
			// Given a projectless parent with a child and bound routine on another Bot.
			s := startBots(t)
			parent := spawnSource(t, s)
			outsider := s.session("default")
			child := parent.newChild(map[string]any{"bot": "Coder", "title": "Worker", "message": "first", "provider": "faux", "modelId": "tool"})
			id := child.conversation(t)
			waitResults(t, s.conn, parent.id, 1)
			var routine api.Automation
			s.d.must(t, "POST", "/api/bots/"+s.b.ID+"/automations", boundRoutine(id, crossMarkerCall), &routine, 201)
			var report api.Automation
			s.d.must(t, "POST", "/api/bots/"+s.b.ID+"/automations", boundRoutine(id, `session_report {"content":"private progress","final":false}`), &report, 201)
			order := []string{parent.bot, s.b.ID}
			if executorFirst {
				order[0], order[1] = order[1], order[0]
			}
			executor := s.b.ID
			// When either side converts, only the parent can continue the original delegation.
			for i, source := range order {
				convertSource(t, s.d, source)
				if source == parent.bot {
					parent.bot = "coordinator"
				} else {
					executor = "coordinator"
				}
				if got := outsider.call("session_send", map[string]any{"id": child.ID, "message": "intrude"}); !strings.HasPrefix(got, "spawn error") {
					t.Fatalf("outsider: %s", got)
				}
				parent.operate("session_send", map[string]any{"id": child.ID, "message": crossMarkerCall})
				rows := waitResults(t, s.conn, parent.id, i+2)
				if got := resultBody(t, rows[i+1].content)["answer"]; got != "tool: from-b" {
					t.Fatalf("executor: %v", got)
				}
				// Then the child follows its parent scope, never the executor's private Project.
				q := sqlc.New(s.conn)
				a, err := q.GetSession(t.Context(), parent.id)
				if err != nil {
					t.Fatal(err)
				}
				b, err := q.GetSession(t.Context(), id)
				if err != nil || b.ProjectID != a.ProjectID || b.BotID != executor {
					t.Fatalf("scope: %v %v %v", a.ProjectID, b.ProjectID, err)
				}
				children, err := q.ListChannelChildren(t.Context(), sqlc.ListChannelChildrenParams{BotID: a.BotID, ParentID: b.ParentID})
				if err != nil || len(children) != 0 {
					t.Fatalf("channel exposed cross-Bot child: %d %v", len(children), err)
				}
				if executor == "coordinator" {
					private, err := q.ConvertedProject(t.Context(), s.b.ID)
					if err != nil {
						t.Fatal(err)
					}
					writeFile(t, filepath.Join(s.dir, "memory", "agents", "project-"+private.ID, "MEMORY.md"), "executor-private-marker")
					key := (botSession{bots: s, bot: executor, id: id}).send(`memory_read {"scope":"project","path":"MEMORY.md"}`)
					if state := waitSettled(t, s.conn, key); !strings.HasPrefix(state, "done/") || strings.Contains(state, "executor-private-marker") {
						t.Fatalf("delegation read executor Project memory: %s", state)
					}
				}
				var run api.AutomationRun
				s.d.must(t, "POST", "/api/bots/"+executor+"/automations/"+routine.ID+"/run", nil, &run, 202)
				if run.SessionID != id || !strings.Contains(waitSettled(t, s.conn, run.ID), "tool: from-b") {
					t.Fatalf("bound executor: %+v", run)
				}
				if executor == "coordinator" {
					s.d.must(t, "POST", "/api/bots/"+executor+"/automations/"+report.ID+"/run", nil, &run, 202)
					state := waitSettled(t, s.conn, run.ID)
					if _, err := q.GetSubmission(t.Context(), "report:automation:"+run.ID); !errors.Is(err, sql.ErrNoRows) {
						t.Fatalf("delegated report escaped to Main: %s %v", state, err)
					}
				}
				waitQuiet(t, s.conn)
			}
		})
	}
}

func TestUserRecoversConflictingConversion(t *testing.T) {
	t.Parallel()
	// Given a persisted request whose native owner points at missing history.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	d.setModel(t, "echo")
	src := d.createCoder(t)
	var p bot.ConversionPreview
	d.must(t, "GET", "/api/bots/"+src.ID+"/conversion", nil, &p)
	d.stop()
	conn := controlWriteDB(t, dir)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	request := uuid.NewV7().String()
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO conversation_owners VALUES (9000000,?,0)`, src.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `INSERT INTO project_conversions(request_id,source_id,preview_digest,current_preview,project_id,project_name,created_at) VALUES(?,?,?,?,?,?,0)`, request, src.ID, p.Digest, string(raw), uuid.NewV7().String(), p.ProjectName); err != nil {
		t.Fatal(err)
	}
	// When the worker sees the conflict on startup, the other Bot remains usable.
	d = startDex(t, dir, "")
	id := d.newSessionWithMessage(t, "still here")
	d.watch(t, id).until(t, "unrelated reply", answeredWith("echo: still here"))
	eventually(t, "conflicting conversion released", func() (bool, any) {
		var r api.ConversionReceipt
		d.must(t, "GET", "/api/project-conversions/"+request, nil, &r)
		return r.Phase == "expired", r.Phase
	})
	// Then a new preview and confirmation work once the synthetic fault is removed.
	if _, err := conn.ExecContext(t.Context(), "DELETE FROM conversation_owners WHERE conversation_id=9000000"); err != nil {
		t.Fatal(err)
	}
	convertSource(t, d, src.ID)
}

func TestUserTelegramSendAcrossConfirmation(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"lost", "receipt", "limited"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			// Given a send that reached Telegram before confirmation.
			tg := newFakeTelegram(t)
			cfg := app.Config{DataDir: t.TempDir(), TelegramAPIURL: tg.srv.URL, Version: "test"}
			d := startDexWith(t, cfg)
			d.setModel(t, "echo")
			src := d.createCoder(t)
			path := d.channel(t, src.ID, "telegram")
			d.must(t, "PUT", path+"/telegram", map[string]any{"token": fakeToken, "allowedUsers": []int64{42}}, nil)
			tg.message(1, 42, 42, "route")
			waitTaskChannelText(t, tg, "echo: route")
			conn := controlWriteDB(t, cfg.DataDir)
			var main sessionListItem
			d.must(t, "GET", "/api/bots/"+src.ID+"/sessions/main", nil, &main)
			entered, gate := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			defer release()
			f := platformFailure{Entered: entered, Gate: gate}
			switch kind {
			case "lost":
				f.Disconnect = true
			case "limited":
				f.Code = 429
				f.Retry = 1
			case "receipt":
				if _, err := conn.ExecContext(t.Context(), `CREATE TRIGGER lose_receipt BEFORE UPDATE OF status ON outbox_messages WHEN NEW.id='window' AND NEW.status='sent' BEGIN SELECT RAISE(ABORT,'receipt interrupted'); END`); err != nil {
					t.Fatal(err)
				}
			}
			tg.mu.Lock()
			tg.failures["sendRichMessage"] = []platformFailure{f}
			tg.mu.Unlock()
			enqueueChannelNotice(t, conn, main.ID, "telegram:42", "window", "window-probe")
			select {
			case <-entered:
			case <-time.After(15 * time.Second):
				t.Fatal("no send")
			}
			// When conversion overlaps the remote effect, recovery must keep an uncertain part fenced.
			convertSource(t, d, src.ID)
			release()
			if kind == "receipt" {
				waitTaskChannelText(t, tg, "window-probe")
			} else {
				eventually(t, "delivery decision", func() (bool, any) {
					n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id='window' AND (status='failed' OR attempts>0)")
					return n == 1, n
				})
			}
			d.stop()
			if _, err := conn.ExecContext(t.Context(), "DROP TRIGGER IF EXISTS lose_receipt; UPDATE outbox_messages SET retry_at=1 WHERE id='window' AND status='pending'"); err != nil {
				t.Fatal(err)
			}
			startDexWith(t, cfg)
			// Then only a definitive refusal permits a retry.
			if kind == "limited" {
				waitTaskChannelText(t, tg, "window-probe")
			} else if count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id='window' AND status='failed'") != 1 {
				t.Fatal("uncertain send replayable after recovery")
			}
			tg.message(2, 42, 42, "barrier")
			waitTaskChannelText(t, tg, "echo: barrier")
			tg.mu.Lock()
			defer tg.mu.Unlock()
			n := 0
			for _, r := range tg.requests {
				if r.Method == "sendRichMessage" && strings.Contains(r.RichHTML, "window-probe") {
					n++
				}
			}
			want := 1
			if kind == "limited" {
				want = 2
			}
			if n != want {
				t.Fatalf("attempts=%d want %d", n, want)
			}
		})
	}
}

func TestUserConvertedInstructions(t *testing.T) {
	t.Parallel()
	s := startBots(t)
	d := s.d
	const initial = "Fixture-A\n  Fixture-B"
	var source apiBot
	d.must(t, "POST", "/api/bots", map[string]string{"name": "Lab", "provider": "faux", "modelId": "section", "instructions": initial}, &source, 201)
	var main sessionListItem
	d.must(t, "GET", "/api/bots/"+source.ID+"/sessions/main", nil, &main)
	dir := t.TempDir()
	d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/workdir", source.ID, main.ID), map[string]string{"cwd": dir}, nil)
	convertSource(t, d, source.ID)
	row, err := sqlc.New(s.conn).ConvertedProject(t.Context(), source.ID)
	if err != nil {
		t.Fatal(err)
	}
	var p bot.Project
	path := "/api/projects/" + row.ID
	d.must(t, "GET", path, nil, &p)
	if p.Instructions != initial {
		t.Errorf("project instructions length %d, want %d", len(p.Instructions), len(initial))
	}
	if p.Workdir == nil || p.Workdir.RunnerID != "local" || p.Workdir.Path != dir {
		t.Error("missing Main location")
	}
	check := func(id int64, want string) {
		t.Helper()
		got := taskTurnForBot(t, d, "coordinator", id, "instructions")
		if strings.Count(got, "Fixture-") != strings.Count(want, "Fixture-") || !strings.Contains(got, want) || strings.Count(got, "Project "+p.Name+" ("+p.ID+")") != 1 {
			t.Fatalf("session %d fixture markers=%d project IDs=%d section=%t", id, strings.Count(got, "Fixture-"), strings.Count(got, p.ID), strings.HasPrefix(got, "section:"))
		}
	}
	check(main.ID, initial)
	parent := botSession{bots: s, bot: "coordinator", id: main.ID}
	w := parent.watch()
	w.until(t, "Main answer", answeredWith("Fixture-A"))
	var fork struct {
		SessionID int64 `json:"sessionId"`
	}
	d.must(t, "POST", fmt.Sprintf("/api/bots/coordinator/sessions/%d/fork", main.ID), map[string]any{"entryId": w.tr.items[len(w.tr.items)-1].EntryID}, &fork, 201)
	const edited = "Fixture-edited"
	d.must(t, "PATCH", path, map[string]string{"instructions": edited}, nil)
	check(main.ID, edited)
	check(fork.SessionID, edited)
	settings := func(id int64, botID, model string) {
		d.must(t, "PUT", fmt.Sprintf("/api/bots/%s/sessions/%d/settings", botID, id), map[string]string{"provider": "faux", "modelId": model, "thinkingLevel": "off"}, nil)
	}
	settings(main.ID, "coordinator", "spawn")
	for i, executor := range []string{"", s.b.ID} {
		args := map[string]any{"title": "probe", "message": "instructions", "provider": "faux", "modelId": "section"}
		if executor != "" {
			args["bot"] = executor
		}
		parent.newChild(args)
		rows := waitResults(t, s.conn, main.ID, i+1)
		got, _ := resultBody(t, rows[i].content)["answer"].(string)
		if strings.Count(got, edited) != 1 || strings.Contains(got, "Fixture-A") || strings.Contains(got, "Instruction marker of Coder") != (executor != "") {
			t.Fatalf("incorrect child instructions for %q", executor)
		}
	}
	// Observe the initial Task wake directly. User messages in this Session have a Task prefix.
	requests := registerCLITestAPI(t, d, nil)
	d.must(t, "PUT", "/api/bots/"+s.b.ID, map[string]string{"name": "Coder", "provider": "cli-test-api", "modelId": "test-api", "instructions": "Instruction marker of Coder"}, nil)
	var task api.TaskSummary
	d.must(t, "POST", "/api/tasks", map[string]string{"projectId": p.ID, "title": "Inspect", "assigneeBotId": s.b.ID, "status": "in_progress"}, &task, 201)
	system, _, _ := dexSkillRequest(t, requests)
	if strings.Count(system, edited) != 1 || strings.Contains(system, "Fixture-A") || strings.Count(system, "Instruction marker of Coder") != 1 {
		t.Fatal("incorrect first Task instructions")
	}
	waitQuiet(t, s.conn)
	delivery := *task.ResponsibleSessionId
	settings(delivery, s.b.ID, "tool")
	if got := taskTurnForBot(t, d, s.b.ID, delivery, `bash {"command":"pwd"}`); got != "tool: "+dir {
		t.Fatal("task missed inherited Main workdir")
	}
	settings(main.ID, "coordinator", "section")
	d.must(t, "PATCH", path, map[string]string{"instructions": ""}, nil)
	check(main.ID, "")
	d.stop()
	d = startDex(t, s.dir, "")
	check(main.ID, "")
}
