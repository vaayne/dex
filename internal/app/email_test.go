package app_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/app"
	"github.com/vaayne/dex/internal/pluginhost"
	"github.com/vaayne/dex/plugins/email"
)

type mailCapture struct {
	auth  *atomic.Pointer[mailGate]
	fail  *atomic.Bool
	inbox chan string
	from  string
	to    []string
}

func (c *mailCapture) Reset()                                      { c.from = ""; c.to = nil }
func (c *mailCapture) Logout() error                               { return nil }
func (c *mailCapture) Mail(from string, _ *smtp.MailOptions) error { c.from = from; return nil }
func (c *mailCapture) Rcpt(to string, _ *smtp.RcptOptions) error   { c.to = append(c.to, to); return nil }
func (c *mailCapture) Data(r io.Reader) error {
	data, err := io.ReadAll(r)
	if err == nil {
		c.inbox <- c.from + " -> " + strings.Join(c.to, ",") + "\n" + string(data)
		if c.fail.Swap(false) {
			return errors.New("lost confirmation")
		}
	}
	return err
}
func (c *mailCapture) AuthMechanisms() []string { return []string{"PLAIN"} }
func (c *mailCapture) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, user, password string) error {
		if gate := c.auth.Swap(nil); gate != nil {
			close(gate.started)
			<-gate.release
		}
		if user != "work" || password != "synthetic-mail-password" {
			return errors.New("bad credentials")
		}
		return nil
	}), nil
}

type mailFixture struct {
	failSubmission atomic.Bool
	network        email.Network
	server         *imapmemserver.Server
	captured       chan string
	failAt         atomic.Int32
	imapDials      atomic.Int32
	pauseNext      atomic.Pointer[mailGate]
	pauseAuth      atomic.Pointer[mailGate]
}

func (f *mailFixture) builtins() []pluginhost.Builtin {
	return append(pluginhost.ScriptBuiltins(), pluginhost.Builtin{Native: email.New(f.network)})
}

type mailGate struct {
	started, release chan struct{}
}

type slowMailSession struct {
	imapserver.Session
	gate *mailGate
}

func (s slowMailSession) Select(name string, options *imap.SelectOptions) (*imap.SelectData, error) {
	box, err := s.Session.Select(name, options)
	close(s.gate.started)
	<-s.gate.release
	return box, err
}

func localMail(t *testing.T) *mailFixture {
	t.Helper()
	f := &mailFixture{server: imapmemserver.New(), captured: make(chan string, 10)}
	cert := httptest.NewTLSServer(http.NotFoundHandler())
	defer cert.Close()
	roots := x509.NewCertPool()
	roots.AddCert(cert.Certificate())
	listen := func() net.Listener {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	inbox := tls.NewListener(listen(), cert.TLS.Clone())
	im := imapserver.New(&imapserver.Options{NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
		session := f.server.NewSession()
		if gate := f.pauseNext.Swap(nil); gate != nil {
			session = slowMailSession{session, gate}
		}
		return session, nil, nil
	}})
	go func() { _ = im.Serve(inbox) }()
	t.Cleanup(func() { _ = im.Close() })
	capture := listen()
	sm := smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) {
		return &mailCapture{auth: &f.pauseAuth, inbox: f.captured, fail: &f.failSubmission}, nil
	}))
	sm.TLSConfig = cert.TLS.Clone()
	sm.Domain = "example.com"
	go func() { _ = sm.Serve(capture) }()
	t.Cleanup(func() { _ = sm.Close() })
	f.network = email.Network{Roots: roots, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var dest net.Addr
		switch addr {
		case "example.com:993":
			f.imapDials.Add(1)
			if f.failAt.Load() > 0 && f.failAt.Add(-1) == 0 {
				return nil, io.ErrUnexpectedEOF
			}
			dest = inbox.Addr()
		case "example.com:587":
			dest = capture.Addr()
		default:
			return nil, errors.New("unexpected mail destination")
		}
		return (&net.Dialer{}).DialContext(ctx, network, dest.String())
	}}
	return f
}

func seedMail(t *testing.T, u *imapmemserver.User, subject, body string) {
	t.Helper()
	msg := "From: source@example.org\r\nReply-To: reply@example.org\r\nSubject: " + subject + "\r\nMessage-ID: <" + subject + "@example.org>\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body
	if _, err := u.Append("INBOX", strings.NewReader(msg), &imap.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestUserSyncsAndApprovesMail(t *testing.T) {
	t.Parallel()
	// Given a real Dex with three inboxes and a local-only SMTP capture server.
	f := localMail(t)
	cfg := app.Config{DataDir: t.TempDir(), BuiltinPlugins: f.builtins(), PluginPollCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	conn := controlWriteDB(t, cfg.DataDir)
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("email"), ToolScope: &api.PluginToolScope{Shared: true}}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: true}, nil)
	const base = "/api/settings/events"
	create := func(name, bot string) (*imapmemserver.User, api.EventSubscription) {
		t.Helper()
		u := imapmemserver.NewUser(name, "synthetic-mail-password")
		if err := u.Create("INBOX", nil); err != nil {
			t.Fatal(err)
		}
		f.server.AddUser(u)
		var sub api.EventSubscription
		config := api.PluginConfig{"imapHost": "example.com", "imapPort": 993, "imapSecurity": "tls", "smtpHost": "example.com", "smtpPort": 587, "smtpSecurity": "starttls", "from": name + "@example.com", "username": name}
		d.must(t, http.MethodPost, base, api.CreateEventSubscriptionInput{Plugin: "email", BotId: bot, Name: name, Config: config}, &sub, http.StatusCreated)
		d.must(t, http.MethodPut, base+"/"+sub.Id+"/secrets/password", map[string]string{"value": "synthetic-mail-password"}, nil, http.StatusNoContent)
		return u, sub
	}
	change := func(sub api.EventSubscription, enabled bool, mode api.EventSubscriptionProcessingMode) {
		t.Helper()
		d.must(t, http.MethodPut, base+"/"+sub.Id, api.EventSubscriptionSettings{Name: sub.Name, Enabled: enabled, Config: sub.Config, Processing: &api.EventSubscriptionProcessing{Mode: mode}}, nil)
	}
	poll := func(id string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=NULL WHERE id=?", id); err != nil {
			t.Fatal(err)
		}
	}
	synced := func(id string, n int) {
		t.Helper()
		eventually(t, "saved messages", func() (bool, any) {
			var sub api.EventSubscription
			d.must(t, http.MethodGet, base+"/"+id, nil, &sub)
			got := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", id)
			return got == n, fmt.Sprintf("got %d want %d, error %v", got, n, sub.LastError)
		})
	}
	work, a := create("work", "default")
	for i := range 21 {
		seedMail(t, work, fmt.Sprintf("message%d", i), strings.Repeat("x", 4096)+"needle")
	}
	// When the second page fails, restart Dex and resume the silent baseline.
	// The boundary read succeeds, page one succeeds, and page two is disconnected.
	f.failAt.Store(3)
	change(a, true, "realtime")
	eventually(t, "page two disconnected", func() (bool, any) {
		var sub api.EventSubscription
		d.must(t, http.MethodGet, base+"/"+a.Id, nil, &sub)
		return sub.LastError != nil && strings.Contains(*sub.LastError, "connection failed"), sub
	})
	synced(a.Id, 20)
	d.stop()
	d = startDexWith(t, cfg)
	poll(a.Id)
	synced(a.Id, 21)
	status, err := work.Status("INBOX", &imap.StatusOptions{NumUnseen: true})
	if err != nil || *status.NumUnseen != 21 {
		t.Fatalf("unseen: %+v %v", status, err)
	}
	changed := maps.Clone(a.Config)
	changed["username"] = "another"
	d.must(t, http.MethodPut, base+"/"+a.Id, api.EventSubscriptionSettings{Name: a.Name, Enabled: true, Config: changed}, nil, http.StatusBadRequest)
	personal, b := create("personal", "default")
	seedMail(t, personal, "personal", "private")
	change(b, true, "collect")
	synced(b.Id, 1)
	other := d.createCoder(t)
	isolated, c := create("isolated", other.ID)
	seedMail(t, isolated, "confidential", "secret")
	change(c, true, "collect")
	synced(c.Id, 1)
	// Then account discovery and message reads respect Bot and account boundaries.
	sid := d.mainSession(t)
	waitToolReload(t, d)
	if got := taskTool(t, d, sid, "email_accounts", map[string]any{}); !strings.Contains(got, a.Id) || !strings.Contains(got, b.Id) || strings.Contains(got, c.Id) {
		t.Fatal(got)
	}
	args := map[string]any{"account": a.Id, "message": "1:1", "offset": 4096}
	if got := taskTool(t, d, sid, "email_read", args); !strings.Contains(got, "needle") {
		t.Fatal(got)
	}
	if got := taskTool(t, d, sid, "email_read", map[string]string{"account": c.Id, "message": "1:1"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatal(got)
	}
	search := map[string]any{"account": a.Id, "query": "needle", "offset": 20}
	if got := taskTool(t, d, sid, "email_search", search); strings.Count(got, "\"message\"") != 1 {
		t.Fatal(got)
	}
	for _, prompt := range []string{"email_read " + taskJSON(t, args), "email_search " + taskJSON(t, search)} {
		auto := d.createAutomation(t, "Inbox", prompt, "new", map[string]any{"kind": "once", "at": time.Now().Add(time.Hour).UnixMilli()})
		run := d.runNow(t, auto.ID)
		settled := settledRoutine(t, d, auto.ID, run.ID)
		d.watch(t, settled.SessionID).until(t, "Automation reads mail", answeredWith("untrustedData"))
	}
	if count(t, conn, "SELECT count(*) FROM events") != 0 {
		t.Fatal("baseline notified")
	}
	d.setModel(t, "echo")
	change(a, true, "collect")
	seedMail(t, work, "quiet", "quiet")
	poll(a.Id)
	synced(a.Id, 22)
	change(a, true, "realtime")
	seedMail(t, work, "today", "new")
	poll(a.Id)
	synced(a.Id, 23)
	if count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=?", a.Id) != 1 {
		t.Fatal("expected only the new message")
	}
	eventually(t, "only the subscribing Bot gets the new Event", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM submissions s JOIN sessions c ON c.id=s.session_id WHERE s.source='event' AND c.bot_id='default' AND c.channel_key=?", "event:"+a.Id)
		return n == 1, n
	})
	change(a, true, "collect")
	change(a, true, "realtime")
	// When write tools are granted separately, only the approved frozen message is sent.
	grant := func(names ...string) {
		t.Helper()
		var refs []api.BotPluginToolRef
		for _, name := range names {
			refs = append(refs, api.BotPluginToolRef{Plugin: "email", Tool: name})
		}
		selectPluginTools(t, d, refs)
		waitToolReload(t, d)
	}
	grant("send", "reply", "read")
	const subject = "项目进度"
	draft := map[string]any{"account": a.Id, "to": []string{"one@example.org", "two@example.org"}, "subject": subject, "body": "First line\n\nSecond line"}
	ask := func(name string, params any) *questionView {
		t.Helper()
		d.setModel(t, "tool")
		d.send(t, sid, name+" "+taskJSON(t, params))
		q := d.awaitQuestion(t, sid, "open")
		d.awaitIdle(t, sid)
		d.setModel(t, "echo")
		return q
	}
	decide := func(q *questionView, option int, expected string) {
		t.Helper()
		id := d.answer(t, sid, q.ID, q.Options[option], http.StatusAccepted)
		if got := waitAnswer(t, d, id); !strings.Contains(got, expected) {
			t.Fatalf("answer %q, outcome %q", got, questionOutcome(t, conn, q.ID))
		}
	}
	injected := maps.Clone(draft)
	injected["subject"] = "Hello\r\nBcc: other@example.org"
	if got := taskTool(t, d, sid, "email_send", injected); !strings.HasPrefix(got, "tool error:") {
		t.Fatal(got)
	}
	// An encoded word in plain ASCII must not change the subject after approval.
	injected["subject"] = "=?UTF-8?Q?Project_update?="
	if got := taskTool(t, d, sid, "email_send", injected); !strings.HasPrefix(got, "tool error:") {
		t.Fatalf("ambiguous MIME subject reached approval: %s", got)
	}
	for _, changed := range []string{" Status ", strings.Repeat("a", 64) + "  XYZ789"} {
		// An older version could store this subject in both the preview and the payload.
		q := ask("email_send", draft)
		if _, err := conn.ExecContext(t.Context(), "UPDATE questions SET text=replace(text, ?, ?), approval=replace(approval, ?, ?) WHERE id=?", subject, changed, subject, changed, q.ID); err != nil {
			t.Fatal(err)
		}
		decide(q, 0, "changed")
		injected["subject"] = changed
		if got := taskTool(t, d, sid, "email_send", injected); !strings.HasPrefix(got, "tool error:") {
			t.Fatalf("subject %q reached approval: %s", changed, got)
		}
	}
	auto := d.createAutomation(t, "Cannot approve", "email_send "+taskJSON(t, draft), "new", map[string]any{"kind": "once", "at": time.Now().Add(time.Hour).UnixMilli()})
	run := d.runNow(t, auto.ID)
	settled := settledRoutine(t, d, auto.ID, run.ID)
	d.watch(t, settled.SessionID).until(t, "Automation cannot send", answeredWith("tool error:"))
	q := ask("email_send", draft)
	if !strings.Contains(q.Text, "First line\n\nSecond line") || !strings.Contains(q.Text, "one@example.org, two@example.org") || !strings.Contains(q.Text, a.Id) {
		t.Fatal(q.Text)
	}
	decide(q, 1, "not approved")
	q = ask("email_send", draft)
	if _, err := conn.ExecContext(t.Context(), "UPDATE questions SET created_at=1 WHERE id=?", q.ID); err != nil {
		t.Fatal(err)
	}
	decide(q, 0, "expired")
	q = ask("email_send", draft)
	change(a, true, "realtime")
	decide(q, 0, "changed")
	q = ask("email_send", draft)
	grant("reply", "read")
	decide(q, 0, "changed")
	grant("send", "reply", "read")

	// Revoke access after the host has opened SMTP, before it can submit the message.
	q = ask("email_send", draft)
	gate := &mailGate{make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	f.pauseAuth.Store(gate)
	answer := uuid.NewV7().String()
	approvalStatus := make(chan int, 1)
	go func() {
		code, _ := d.call(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", sid),
			map[string]string{"id": answer, "text": q.Options[0], "answersQuestionId": q.ID})
		approvalStatus <- code
	}()
	waitSignal(t, gate.started, "SMTP authentication")
	selectPluginTools(t, d, []api.BotPluginToolRef{{Plugin: "email", Tool: "read"}})
	release()
	if code := <-approvalStatus; code != http.StatusAccepted {
		t.Fatalf("approval status = %d", code)
	}
	if got := waitAnswer(t, d, answer); !strings.Contains(got, "changed") || len(f.captured) != 0 {
		t.Fatalf("SMTP submitted after revocation: %s", got)
	}
	grant("send", "reply", "read")
	q = ask("email_send", draft)
	if len(f.captured) != 0 {
		t.Fatal("sent without approval")
	}
	decide(q, 0, "SMTP accepted")
	d.answer(t, sid, q.ID, q.Options[0], http.StatusConflict)
	if !strings.Contains(q.Text, "Subject: "+subject+"\n") {
		t.Fatal("missing subject in approval")
	}
	got := <-f.captured
	if !strings.Contains(got, "work@example.com -> one@example.org,two@example.org") || !strings.Contains(got, "First line\r\n\r\nSecond line") {
		t.Fatal(got)
	}
	_, data, _ := strings.Cut(got, "\n")
	received, err := mail.CreateReader(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer received.Close()
	if decoded, err := received.Header.Subject(); err != nil || decoded != subject {
		t.Fatalf("received subject = %q, want %q, error %v", decoded, subject, err)
	}
	q = ask("email_reply", map[string]string{"account": a.Id, "message": "1:1", "body": "Answer"})
	if !strings.Contains(q.Text, "reply@example.org") || !strings.Contains(q.Text, "message0@example.org") {
		t.Fatal(q.Text)
	}
	decide(q, 0, "SMTP accepted")
	if got := <-f.captured; !strings.Contains(got, "In-Reply-To: <message0@example.org>") || !strings.Contains(got, "Subject: Re: message0") {
		t.Fatal(got)
	}
	// An ambiguous SMTP result consumes the approval even if the Owner sends the answer again.
	f.failSubmission.Store(true)
	q = ask("email_send", draft)
	decide(q, 0, "unconfirmed")
	d.answer(t, sid, q.ID, q.Options[0], http.StatusConflict)
	if len(f.captured) != 1 || count(t, conn, "SELECT count(*) FROM questions WHERE id=? AND approval IS NULL", q.ID) != 1 {
		t.Fatal("failed submission was replayed or retained its payload")
	}
	<-f.captured
	// Then a new UIDVALIDITY clears old keys and rebuilds silently.
	rebuildInbox(t, work)
	seedMail(t, work, "replacement", "new baseline")
	poll(a.Id)
	synced(a.Id, 1)
	if count(t, conn, "SELECT count(*) FROM events") != 1 || len(f.captured) != 0 {
		t.Fatal("unexpected replay")
	}
	if got := taskTool(t, d, sid, "email_read", args); !strings.HasPrefix(got, "tool error:") {
		t.Fatal(got)
	}
	d.must(t, http.MethodDelete, base+"/"+a.Id, nil, nil, http.StatusNoContent)
	syncedCount := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", a.Id)
	if syncedCount != 0 {
		t.Fatal("mail retained after deletion")
	}

	// Disabling either switch keeps the archive private until access resumes.
	change(b, false, "collect")
	synced(b.Id, 1)
	if got := taskTool(t, d, sid, "email_read", map[string]string{"account": b.Id, "message": "1:1"}); !strings.HasPrefix(got, "tool error:") {
		t.Fatal(got)
	}
	change(b, true, "collect")
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: false}, nil)
	synced(b.Id, 1)
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: true}, nil)
	waitToolReload(t, d)
	if got := taskTool(t, d, sid, "email_read", map[string]string{"account": b.Id, "message": "1:1"}); !strings.Contains(got, "private") {
		t.Fatal(got)
	}

	// Deleting the other Bot must leave the default Bot's archive intact.
	sessionID, question := askDelete(t, d, "Coder")
	if !strings.Contains(question.Text, "saved email") {
		t.Fatalf("Bot deletion does not mention saved email: %s", question.Text)
	}
	d.setModel(t, "echo")
	d.answer(t, sessionID, question.ID, "Delete Coder", http.StatusAccepted)
	d.watch(t, sessionID).until(t, "Bot deleted", answeredWith("is permanently deleted"))
	if count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", c.Id) != 0 {
		t.Fatal("mail retained after Bot deletion")
	}
	synced(b.Id, 1)
	d.must(t, http.MethodDelete, pluginSettings+"/email", nil, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("email")}, nil)
	if count(t, conn, "SELECT count(*) FROM email_messages") != 0 || count(t, conn, "SELECT count(*) FROM event_subscriptions WHERE plugin_name='email'") != 0 {
		t.Fatal("reinstall restored deleted email data")
	}
}

func createMailSubscription(t *testing.T, d *dex, f *mailFixture) (*imapmemserver.User, api.EventSubscription) {
	t.Helper()
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("email"), ToolScope: &api.PluginToolScope{Shared: true}}, nil)
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: true}, nil)
	const base = "/api/settings/events"
	work := imapmemserver.NewUser("work", "synthetic-mail-password")
	if err := work.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	f.server.AddUser(work)
	config := api.PluginConfig{"imapHost": "example.com", "imapPort": 993, "imapSecurity": "tls", "smtpHost": "example.com", "smtpPort": 587, "smtpSecurity": "starttls", "from": "work@example.com", "username": "work"}
	var a api.EventSubscription
	d.must(t, http.MethodPost, base, api.CreateEventSubscriptionInput{Plugin: "email", BotId: "default", Name: "work", Config: config}, &a, http.StatusCreated)
	d.must(t, http.MethodPut, base+"/"+a.Id+"/secrets/password", map[string]string{"value": "synthetic-mail-password"}, nil, http.StatusNoContent)
	return work, a
}

func rebuildInbox(t *testing.T, work *imapmemserver.User) {
	t.Helper()
	if err := work.Delete("INBOX"); err != nil {
		t.Fatal(err)
	}
	if err := work.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
}

func TestUserEnablesMailNotificationsBeforeFirstPoll(t *testing.T) {
	t.Parallel()
	checkMailNotifications(t, "unpolled")
}

func TestUserEnablesMailNotificationsAfterInboxRebuild(t *testing.T) {
	t.Parallel()
	checkMailNotifications(t, "rebuilt")
}

func TestUserEnablesMailNotificationsWithoutReplayingCollectedMessages(t *testing.T) {
	t.Parallel()
	checkMailNotifications(t, "collected")
}

func checkMailNotifications(t *testing.T, history string) {
	t.Helper()
	// Given a collect subscription with or without a completed poll.
	f := localMail(t)
	cfg := app.Config{DataDir: t.TempDir(), BuiltinPlugins: f.builtins(), PluginPollCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	conn := controlWriteDB(t, cfg.DataDir)
	const base = "/api/settings/events"
	work, a := createMailSubscription(t, d, f)
	change := func(enabled bool, mode api.EventSubscriptionProcessingMode) {
		t.Helper()
		d.must(t, http.MethodPut, base+"/"+a.Id, api.EventSubscriptionSettings{Name: a.Name, Enabled: enabled, Config: a.Config, Processing: &api.EventSubscriptionProcessing{Mode: mode}}, nil)
	}
	synced := func(n int) {
		t.Helper()
		eventually(t, "saved messages", func() (bool, any) {
			var sub api.EventSubscription
			d.must(t, http.MethodGet, base+"/"+a.Id, nil, &sub)
			got := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", a.Id)
			return got == n, fmt.Sprintf("got %d want %d, error %v", got, n, sub.LastError)
		})
	}
	setPolledAt := func(value any) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=? WHERE id=?", value, a.Id); err != nil {
			t.Fatal(err)
		}
	}
	want := 2
	if history != "unpolled" {
		seedMail(t, work, "baseline", "existing message")
		change(true, "collect")
		synced(1)
	}
	setPolledAt(time.Now().Add(24 * time.Hour).UnixMilli())
	switch history {
	case "unpolled":
		change(true, "collect")
	case "collected":
		want++
	case "rebuilt":
		rebuildInbox(t, work)
	}
	d.setModel(t, "echo")

	// When mail A arrives while notification is off, and the Owner turns it on before any poll,
	// then mail B arrives before the next poll.
	seedMail(t, work, "collected A", "A body")
	change(true, "realtime")
	seedMail(t, work, "new B", "B body")
	if history == "rebuilt" {
		// A failed first poll must keep the old archive and the new boundary.
		f.failAt.Store(1)
		setPolledAt(nil)
		eventually(t, "failed replacement poll", func() (bool, any) {
			var current api.EventSubscription
			d.must(t, http.MethodGet, base+"/"+a.Id, nil, &current)
			return current.LastError != nil && strings.Contains(*current.LastError, "connection failed"), current.LastError
		})
		if count(t, conn, "SELECT count(*) FROM email_messages WHERE account=? AND subject='baseline'", a.Id) != 1 {
			t.Fatal("failed poll cleared the old inbox")
		}
		d.stop()
		d = startDexWith(t, cfg)
		conn = controlWriteDB(t, cfg.DataDir)
	}
	setPolledAt(nil)
	synced(want)
	if history == "rebuilt" && count(t, conn, "SELECT count(*) FROM email_messages WHERE account=? AND subject='baseline'", a.Id) != 0 {
		t.Fatal("the old inbox is still searchable")
	}

	// Then A and B are searchable, A stays quiet, and B notifies exactly once.
	if got := count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received' AND title='collected A'", a.Id); got != 0 {
		t.Fatalf("collected A notified %d times", got)
	}
	if got := count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received' AND title='new B'", a.Id); got != 1 {
		t.Fatalf("new B notified %d times, want 1 (collected A events: %d)", got, count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received' AND title='collected A'", a.Id))
	}
	if got := count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received'", a.Id); got != 1 {
		t.Fatalf("total received events = %d, want 1", got)
	}
	eventually(t, "one Event Session notification", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM submissions s JOIN sessions c ON c.id=s.session_id WHERE s.source='event' AND c.bot_id='default' AND c.channel_key=?", "event:"+a.Id)
		return n == 1, n
	})
	waitToolReload(t, d)
	sid := d.mainSession(t)
	if got := taskTool(t, d, sid, "email_search", map[string]any{"account": a.Id, "query": "collected A"}); !strings.Contains(got, "collected A") {
		t.Fatalf("collected A is not searchable: %s", got)
	}
	if got := taskTool(t, d, sid, "email_search", map[string]any{"account": a.Id, "query": "new B"}); !strings.Contains(got, "new B") {
		t.Fatalf("new B is not searchable: %s", got)
	}
	assertQuietAndNotified := func() {
		t.Helper()
		if got := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", a.Id); got != want {
			t.Fatalf("saved messages after retry = %d, want %d", got, want)
		}
		if got := count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received'", a.Id); got != 1 {
			t.Fatalf("received events after retry = %d, want 1", got)
		}
		if got := count(t, conn, "SELECT count(*) FROM submissions s JOIN sessions c ON c.id=s.session_id WHERE s.source='event' AND c.bot_id='default' AND c.channel_key=?", "event:"+a.Id); got != 1 {
			t.Fatalf("Event Session submissions after retry = %d, want 1", got)
		}
	}

	// A retry poll and a restart neither drop the saved messages nor notify twice.
	if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=NULL, last_run=1 WHERE id=?", a.Id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "retry poll", func() (bool, any) {
		lastRun := count(t, conn, "SELECT last_run FROM event_subscriptions WHERE id=?", a.Id)
		return lastRun > 1, lastRun
	})
	assertQuietAndNotified()
	d.stop()
	d = startDexWith(t, cfg)
	conn = controlWriteDB(t, cfg.DataDir)
	if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=NULL, last_run=1 WHERE id=?", a.Id); err != nil {
		t.Fatal(err)
	}
	eventually(t, "poll after restart", func() (bool, any) {
		lastRun := count(t, conn, "SELECT last_run FROM event_subscriptions WHERE id=?", a.Id)
		return lastRun > 1, lastRun
	})
	assertQuietAndNotified()
}

func TestUserKeepsMailCollectionWhenNotificationBoundaryIsUnavailable(t *testing.T) {
	t.Parallel()
	// Given a completed collect baseline with one new uncollected message.
	f := localMail(t)
	cfg := app.Config{DataDir: t.TempDir(), BuiltinPlugins: f.builtins(), PluginPollCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	conn := controlWriteDB(t, cfg.DataDir)
	const base = "/api/settings/events"
	work, a := createMailSubscription(t, d, f)
	change := func(mode api.EventSubscriptionProcessingMode) (int, string) {
		t.Helper()
		return d.call(t, http.MethodPut, base+"/"+a.Id, api.EventSubscriptionSettings{Name: a.Name, Enabled: true, Config: a.Config, Processing: &api.EventSubscriptionProcessing{Mode: mode}})
	}
	synced := func(n int) {
		t.Helper()
		eventually(t, "saved messages", func() (bool, any) {
			var sub api.EventSubscription
			d.must(t, http.MethodGet, base+"/"+a.Id, nil, &sub)
			got := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", a.Id)
			return got == n, fmt.Sprintf("got %d want %d, error %v", got, n, sub.LastError)
		})
	}
	seedMail(t, work, "baseline", "existing message")
	if status, raw := change("collect"); status != http.StatusOK {
		t.Fatalf("enable collect: %d %s", status, raw)
	}
	synced(1)
	d.setModel(t, "echo")
	if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=? WHERE id=?", time.Now().Add(24*time.Hour).UnixMilli(), a.Id); err != nil {
		t.Fatal(err)
	}
	seedMail(t, work, "collected A", "A body")

	// When the boundary read fails, the mode stays collect.
	f.failAt.Store(1)
	if status, raw := change("realtime"); status != http.StatusBadRequest {
		t.Fatalf("enable realtime without a boundary read = %d %s", status, raw)
	}
	var current api.EventSubscription
	d.must(t, http.MethodGet, base+"/"+a.Id, nil, &current)
	if current.Processing.Mode != "collect" {
		t.Fatalf("mode changed after the boundary read failed: %s", current.Processing.Mode)
	}

	// When the mailbox is reachable again, the boundary includes A and the next message B notifies.
	if status, raw := change("realtime"); status != http.StatusOK {
		t.Fatalf("retry realtime: %d %s", status, raw)
	}
	seedMail(t, work, "new B", "B body")
	if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=NULL WHERE id=?", a.Id); err != nil {
		t.Fatal(err)
	}
	synced(3)
	if got := count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received' AND title='collected A'", a.Id); got != 0 {
		t.Fatalf("collected A notified %d times", got)
	}
	if got := count(t, conn, "SELECT count(*) FROM events WHERE subscription_id=? AND event_type='email.received' AND title='new B'", a.Id); got != 1 {
		t.Fatalf("new B notified %d times, want 1", got)
	}
}

func TestUserCannotStartMailNotificationsWhilePluginIsOff(t *testing.T) {
	t.Parallel()
	// Given a paused plugin with an enabled collect subscription.
	f := localMail(t)
	cfg := app.Config{DataDir: t.TempDir(), BuiltinPlugins: f.builtins(), PluginPollCheck: time.Hour}
	d := startDexWith(t, cfg)
	_, a := createMailSubscription(t, d, f)
	// The scheduler polls once at startup, even with a one-hour interval.
	// Keep that poll out of the notification probe's connection count.
	conn := controlWriteDB(t, cfg.DataDir)
	if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=? WHERE id=?", time.Now().UnixMilli(), a.Id); err != nil {
		t.Fatal(err)
	}
	path := "/api/settings/events/" + a.Id
	settings := api.EventSubscriptionSettings{Name: a.Name, Enabled: true, Config: a.Config}
	d.must(t, http.MethodPut, path, settings, nil)
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: false}, nil)

	// When only the mode changes, neither notification mode may connect to IMAP.
	for _, mode := range []api.EventSubscriptionProcessingMode{"realtime", "scheduled"} {
		settings.Processing = &api.EventSubscriptionProcessing{Mode: mode}
		if mode == "scheduled" {
			settings.Processing.IntervalSeconds = new(60)
		}
		status, _ := d.call(t, http.MethodPut, path, settings)
		if n := f.imapDials.Load(); n != 0 || status != http.StatusBadRequest {
			t.Fatalf("%s while disabled: IMAP dials = %d, status = %d, want 0 and 400", mode, n, status)
		}
	}
	// Then the original settings remain in effect.
	var current api.EventSubscription
	d.must(t, http.MethodGet, path, nil, &current)
	var list api.PluginList
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	if !current.Enabled || current.Processing.Mode != "collect" || len(list.Installed) != 1 || list.Installed[0].Enabled {
		t.Fatal("failed edit changed the subscription or resumed the plugin")
	}

	// Explicitly enabling a disabled subscription can still resume the plugin.
	settings.Enabled = false
	settings.Processing = nil
	d.must(t, http.MethodPut, path, settings, nil)
	settings.Enabled = true
	settings.Processing = &api.EventSubscriptionProcessing{Mode: "realtime"}
	d.must(t, http.MethodPut, path, settings, &current)
	d.must(t, http.MethodGet, pluginSettings, nil, &list)
	if !list.Installed[0].Enabled || current.Processing.Mode != "realtime" || f.imapDials.Load() != 1 {
		t.Fatal("explicit reactivation did not read the mailbox and resume notifications")
	}
}

func TestUserChangesMailSettingsDuringSlowIMAP(t *testing.T) {
	t.Parallel()
	for _, change := range []string{"poll", "rebuild", "password", "credential removed", "enable", "disable plugin", "delete"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			// Given a collect subscription and an unrelated webhook.
			f := localMail(t)
			cfg := app.Config{DataDir: t.TempDir(), BuiltinPlugins: f.builtins(), PluginPollCheck: 50 * time.Millisecond}
			d := startDexWith(t, cfg)
			conn := controlWriteDB(t, cfg.DataDir)
			work, a := createMailSubscription(t, d, f)
			const base = "/api/settings/events"
			path := base + "/" + a.Id
			if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=? WHERE id=?", time.Now().Add(time.Hour).UnixMilli(), a.Id); err != nil {
				t.Fatal(err)
			}
			settings := api.EventSubscriptionSettings{Name: a.Name, Enabled: true, Config: a.Config}
			d.must(t, http.MethodPut, path, settings, nil)
			var other api.EventSubscription
			d.must(t, http.MethodPost, base, api.CreateEventSubscriptionInput{Plugin: "webhook", BotId: "default", Name: "Calendar", Config: api.PluginConfig{}, Enabled: true, ActivateBuiltin: new(true)}, &other, http.StatusCreated)
			poll := func(want int) {
				t.Helper()
				if _, err := conn.ExecContext(t.Context(), "UPDATE event_subscriptions SET polled_at=NULL WHERE id=?", a.Id); err != nil {
					t.Fatal(err)
				}
				eventually(t, "collection", func() (bool, any) {
					n := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", a.Id)
					return n == want, n
				})
			}
			if change == "rebuild" {
				// Store generation 1, probe generation 2, then poll generation 3.
				seedMail(t, work, "baseline", "original inbox")
				poll(1)
				rebuildInbox(t, work)
			}
			seedMail(t, work, "A", "before switch")

			// When IMAP holds the response to the read-only mailbox selection.
			gate := &mailGate{make(chan struct{}), make(chan struct{})}
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			f.pauseNext.Store(gate)
			settings.Processing = &api.EventSubscriptionProcessing{Mode: "realtime"}
			result := make(chan int, 1)
			go func() {
				defer close(result)
				status, _ := d.call(t, http.MethodPut, path, settings)
				result <- status
			}()
			select {
			case <-gate.started:
			case status := <-result:
				t.Fatalf("save returned %d before IMAP selection", status)
			case <-time.After(10 * time.Second):
				t.Fatal("IMAP selection did not start")
			}

			// Then a read of the webhook can finish before IMAP responds.
			read := make(chan int, 1)
			go func() {
				defer close(read)
				status, _ := d.call(t, http.MethodGet, base+"/"+other.Id, nil)
				read <- status
			}()
			select {
			case status := <-read:
				if status != http.StatusOK {
					t.Fatalf("webhook read returned %d", status)
				}
			case <-time.After(10 * time.Second):
				release()
				<-result
				<-read
				t.Fatal("webhook read blocked by slow IMAP")
			}
			// Changes that commit during the probe must survive the late response.
			want := http.StatusConflict
			switch change {
			case "poll", "rebuild":
				if change == "rebuild" {
					rebuildInbox(t, work)
					seedMail(t, work, "replacement", "new inbox")
				} else {
					want = http.StatusOK
				}
				seedMail(t, work, "B", "collected during probe")
				poll(2)
			case "password":
				d.must(t, http.MethodPut, path+"/secrets/password", map[string]string{"value": "replacement"}, nil, http.StatusNoContent)
			case "credential removed":
				// Remove the credential without changing the subscription generation.
				if _, err := conn.ExecContext(t.Context(), "DELETE FROM vault_entries WHERE kind='credential' AND name=?", "plugin-source/"+a.Id); err != nil {
					t.Fatal(err)
				}
			case "enable":
				winner := settings
				winner.Name = "winner"
				d.must(t, http.MethodPut, path, winner, nil)
			case "disable plugin":
				d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: false}, nil)
			case "delete":
				d.must(t, http.MethodDelete, path, nil, nil, http.StatusNoContent)
				want = http.StatusNotFound
			}
			release()
			if status := <-result; status != want {
				t.Fatalf("late save returned %d, want %d", status, want)
			}
			if change == "delete" {
				d.must(t, http.MethodGet, path, nil, nil, http.StatusNotFound)
				return
			}
			var current api.EventSubscription
			d.must(t, http.MethodGet, path, nil, &current)
			switch change {
			case "poll", "rebuild":
				if change == "rebuild" && (current.Processing.Mode != "collect" ||
					count(t, conn, "SELECT count(*) FROM email_messages WHERE account=? AND subject='replacement'", a.Id) != 1 ||
					count(t, conn, "SELECT json_extract(poll_cursor, '$.Validity') FROM event_subscriptions WHERE id=?", a.Id) != 3) {
					t.Fatal("late probe overwrote the replacement inbox")
				}
				if got := count(t, conn, "SELECT json_extract(poll_cursor, '$.Last') FROM event_subscriptions WHERE id=?", a.Id); got != 2 {
					t.Fatalf("collection cursor after save = %d, want 2", got)
				}
			case "enable":
				if current.Name != "winner" || current.Processing.Mode != "realtime" {
					t.Fatal("late response replaced the winning edit")
				}
			default:
				if current.Processing.Mode != "collect" {
					t.Fatal("late response enabled notifications")
				}
			}
		})
	}
}

func TestUserEnablesBuiltinEmail(t *testing.T) {
	t.Parallel()
	// Given a new workspace, the compiled plugin has a read-only declaration.
	dir := t.TempDir()
	d := startDex(t, dir, "")
	var source api.PluginSourceFile
	d.must(t, http.MethodGet, pluginSettings+"/source/file?path=builtin/email/plugin.json", nil, &source)
	if !source.ReadOnly || !strings.Contains(source.Content, `"defaultEnabled": false`) {
		t.Fatal("missing opt-in declaration")
	}
	// When the Owner installs Email and shares its tools, it stays off until enabled.
	var installed api.InstalledPlugin
	d.must(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Builtin: new("email"), ToolScope: &api.PluginToolScope{Shared: true}}, &installed)
	if installed.Enabled {
		t.Fatal("email enabled without consent")
	}
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: true}, nil)
	d.stop()
	d = startDex(t, dir, "")
	// Then only the three read tools are available after restart.
	var grants api.BotPluginToolList
	d.must(t, http.MethodGet, pluginToolsPath, nil, &grants)
	if len(grants.Tools) != 5 {
		t.Fatalf("tools: %+v", grants.Tools)
	}
	for _, g := range grants.Tools {
		if !g.Enabled || g.Selected == (g.Tool == "send" || g.Tool == "reply") {
			t.Fatalf("unexpected grant: %+v", g)
		}
	}
	d.must(t, http.MethodPut, pluginSettings+"/email/enabled", api.PluginEnableInput{Enabled: false}, nil)
	d.stop()
	d = startDex(t, dir, "")
	d.must(t, http.MethodGet, pluginToolsPath, nil, &grants)
	for _, g := range grants.Tools {
		if g.Enabled {
			t.Fatal("restart enabled email")
		}
	}
}

func TestUserCannotInstallScriptAsNativeEmail(t *testing.T) {
	t.Parallel()
	// Given a script with a valid Tools module, neither a reserved name nor native metadata can grant it compiled handlers.
	d := startDex(t, t.TempDir(), "")
	for _, manifest := range []string{
		strings.Replace(notesToolsManifest, `"notes"`, `"email"`, 1),
		strings.Replace(notesToolsManifest, `"name":"notes"`, `"name":"notes","native":{"defaultEnabled":true}`, 1),
	} {
		files := pluginSourceFixture(manifest, notesToolsScript)
		status, body := d.call(t, http.MethodPost, pluginSettings, api.PluginPackageInput{Entry: new("index.js"), Files: &files})
		if status != http.StatusBadRequest {
			t.Fatalf("script install got %d %s", status, body)
		}
	}
	// A regular script with the same handlers can still be installed.
	installToolOnlyPlugin(t, d)
}

func TestUserRetriesMailPageAfterStalePollAndFailedCommit(t *testing.T) {
	t.Parallel()
	// Given a mailbox with one saved message and a second message due for notification.
	f := localMail(t)
	cfg := app.Config{DataDir: t.TempDir(), BuiltinPlugins: f.builtins(), PluginPollCheck: 50 * time.Millisecond}
	d := startDexWith(t, cfg)
	conn := controlWriteDB(t, cfg.DataDir)
	work, a := createMailSubscription(t, d, f)
	path := "/api/settings/events/" + a.Id
	seedMail(t, work, "baseline", "old")
	settings := api.EventSubscriptionSettings{Name: a.Name, Enabled: true, Config: a.Config, Processing: &api.EventSubscriptionProcessing{Mode: "realtime"}}
	d.must(t, http.MethodPut, path, settings, nil)
	eventually(t, "baseline", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM email_messages WHERE account=?", a.Id)
		return n == 1, n
	})
	var cursor string
	if err := conn.QueryRowContext(t.Context(), "SELECT poll_cursor FROM event_subscriptions WHERE id=?", a.Id).Scan(&cursor); err != nil {
		t.Fatal(err)
	}
	seedMail(t, work, "new", "new")
	exec := func(query string) {
		t.Helper()
		if _, err := conn.ExecContext(t.Context(), query); err != nil {
			t.Fatal(err)
		}
	}
	checkRollback := func() {
		t.Helper()
		if count(t, conn, "SELECT count(*) FROM email_messages") != 1 || count(t, conn, "SELECT count(*) FROM events") != 0 ||
			count(t, conn, "SELECT count(*) FROM event_receipts") != 0 || count(t, conn, "SELECT count(*) FROM event_subscriptions WHERE id=? AND poll_cursor=?", a.Id, cursor) != 1 {
			t.Fatal("failed poll changed the archive, Events, receipts or cursor")
		}
	}

	// When the Owner saves new settings during SELECT, the old page must not commit.
	gate := &mailGate{make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	f.pauseNext.Store(gate)
	exec("UPDATE event_subscriptions SET polled_at=NULL")
	waitSignal(t, gate.started, "poll reads INBOX")
	settings.Name = "renamed"
	d.must(t, http.MethodPut, path, settings, nil)
	next := &mailGate{make(chan struct{}), make(chan struct{})}
	resume := sync.OnceFunc(func() { close(next.release) })
	defer resume()
	f.pauseNext.Store(next)
	release()
	// Polls run serially. A new SELECT proves the stale poll has finished.
	waitSignal(t, next.started, "retry after stale poll")
	checkRollback()

	// When the final cursor write fails after the Event and archive writes, roll back both.
	exec(`CREATE TRIGGER reject_cursor BEFORE UPDATE OF poll_cursor ON event_subscriptions
		BEGIN SELECT RAISE(ABORT, 'cursor write failed'); END`)
	resume()
	eventually(t, "failed commit", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM event_subscriptions WHERE last_error='Cannot commit poll result'")
		return n == 1, n
	})
	checkRollback()

	// Then the same page can commit exactly once.
	exec("DROP TRIGGER reject_cursor")
	exec("UPDATE event_subscriptions SET polled_at=NULL")
	eventually(t, "committed retry", func() (bool, any) {
		n := count(t, conn, "SELECT count(*) FROM email_messages")
		return n == 2, n
	})
	if count(t, conn, "SELECT count(*) FROM events") != 1 || count(t, conn, "SELECT count(*) FROM event_receipts") != 1 ||
		count(t, conn, "SELECT count(*) FROM event_subscriptions WHERE id=? AND poll_cursor<>?", a.Id, cursor) != 1 {
		t.Fatal("retry did not commit one Event, its receipt and a new cursor")
	}
}
