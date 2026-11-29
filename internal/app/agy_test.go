package app_test

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"uuid"

	"github.com/recally-io/dex/internal/app"
)

type agyFixture struct {
	dir, home, bin, cwd string
	loginPath           bool
	timeout             time.Duration
}

func newAgyFixture(t *testing.T) agyFixture {
	t.Helper()
	f := agyFixture{dir: t.TempDir(), home: t.TempDir(), bin: t.TempDir(), cwd: t.TempDir()}
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(program, filepath.Join(f.bin, "agy")); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f agyFixture) config(token string) app.Config {
	path := f.bin + string(os.PathListSeparator) + os.Getenv("PATH")
	cfg := app.Config{DataDir: f.dir, Home: f.home, FakeModel: true, AgyTimeout: f.timeout, Token: token, ToolEnv: map[string]string{
		"HOME": f.home, "LANG": "C", "PATH": path, "DEX_TEST_AGY_SECRET": "fixture-secret",
	}}
	if f.loginPath {
		// The base PATH has no executable. The login PATH is the only way to find agy.
		cfg.ToolEnv["PATH"] = f.home
		cfg.LoginEnv = func(_ context.Context, base map[string]string) (map[string]string, error) {
			base["PATH"] = strings.Join([]string{".", "", "relative", f.cwd, path}, string(os.PathListSeparator))
			base["LANG"] = "PRIVATE-LOGIN-LANG"
			base["DEX_TEST_LOGIN_SECRET"] = "PRIVATE-LOGIN-SECRET"
			return base, nil
		}
	}
	return cfg
}

func (f agyFixture) start(t *testing.T, token string) *dex {
	t.Helper()
	a, err := app.Start(t.Context(), f.config(token))
	if err != nil {
		t.Fatal(err)
	}
	d := &dex{app: a, srv: httptest.NewServer(a.Handler())}
	t.Cleanup(d.stop)
	return d
}

func (f agyFixture) spawn(t *testing.T, d *dex, parent int64, text string) string {
	t.Helper()
	return callSessionTool(t, d, parent, "session_new", map[string]any{"runtime": "agy", "title": "Local CLI", "message": text, "cwd": f.cwd})
}

func TestUserDispatchesAgyFromWebWithoutADexModel(t *testing.T) {
	t.Parallel()
	// Given an empty separate Web session and an explicit local project.
	f := newAgyFixture(t)
	const token = "fixture-owner-token-for-agy-012345"
	d := f.start(t, token)
	d.must(t, http.MethodPost, "/api/bots/default/sessions/1/messages", map[string]any{"id": uuid.NewV7().String(), "text": "forged", "agyDispatch": map[string]string{"cwd": f.cwd}}, nil, http.StatusUnauthorized)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.srv.Client().Jar = jar
	d.must(t, http.MethodPost, "/api/session", map[string]string{"token": token}, nil, http.StatusNoContent)
	parent := d.newSession(t).ID
	path := fmt.Sprintf("/api/bots/default/sessions/%d", parent)
	d.must(t, http.MethodPut, path+"/project", map[string]string{"cwd": f.cwd}, nil)
	var project struct {
		Cwd string `json:"cwd"`
	}
	d.must(t, http.MethodGet, path, nil, &project)
	request := map[string]any{"id": uuid.NewV7().String(), "text": "hold", "agyDispatch": map[string]string{"cwd": project.Cwd}}

	d.must(t, http.MethodPost, path+"/messages", request, nil, http.StatusForbidden)
	// When the owner opts in and explicitly dispatches, the same request has one child.
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, path+"/messages", map[string]any{"id": uuid.NewV7().String(), "text": "wrong project", "agyDispatch": map[string]string{"cwd": t.TempDir()}}, nil, http.StatusBadRequest)
	var accepted struct {
		ChildSessionID int64 `json:"childSessionId"`
	}
	d.must(t, http.MethodPost, path+"/messages", request, &accepted, http.StatusAccepted)
	if accepted.ChildSessionID == 0 {
		t.Fatal("the Web dispatch did not return its child")
	}
	child := accepted.ChildSessionID
	waitTaskFile(t, filepath.Join(f.cwd, "hold.entered"))
	d.must(t, http.MethodPost, path+"/messages", request, &accepted, http.StatusAccepted)
	if accepted.ChildSessionID != child {
		t.Fatal("a transport retry selected a different child")
	}
	request["text"] = "changed prompt"
	d.must(t, http.MethodPost, path+"/messages", request, nil, http.StatusConflict)
	request["text"] = "hold"
	request["mode"] = "steer"
	d.must(t, http.MethodPost, path+"/messages", request, nil, http.StatusConflict)
	delete(request, "mode")
	d.must(t, http.MethodPost, path+"/messages", map[string]any{"id": request["id"], "text": "hold"}, nil, http.StatusConflict)
	other := d.newSession(t).ID
	d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", other), request, nil, http.StatusConflict)
	for _, id := range []int64{d.mainSession(t), child} {
		fresh := map[string]any{"id": uuid.NewV7().String(), "text": "denied", "agyDispatch": map[string]any{"cwd": project.Cwd, "parentId": parent, "sourceRequestId": request["id"]}}
		d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", id), fresh, nil, http.StatusForbidden)
	}
	otherPath := fmt.Sprintf("/api/bots/default/sessions/%d", other)
	fresh := map[string]any{"id": uuid.NewV7().String(), "text": "denied", "agyDispatch": request["agyDispatch"]}
	d.must(t, http.MethodPost, otherPath+"/messages", fresh, nil, http.StatusBadRequest)
	var remote apiRunner
	d.must(t, http.MethodPost, "/api/settings/runners", map[string]any{
		"name": "not local", "kind": "ssh", "config": map[string]any{"host": "fixture.invalid", "user": "dev"},
	}, &remote, http.StatusCreated)
	d.must(t, http.MethodPut, otherPath+"/runner", map[string]string{"runnerId": remote.ID}, nil)
	d.must(t, http.MethodPost, otherPath+"/messages", fresh, nil, http.StatusForbidden)
	d.must(t, http.MethodPut, otherPath+"/runner", map[string]string{"runnerId": "local"}, nil)
	d.archive(t, http.MethodPut, other, http.StatusOK)
	d.must(t, http.MethodPost, otherPath+"/messages", fresh, nil, http.StatusForbidden)
	follow := d.send(t, child, "queued Web follow-up")
	if err := os.WriteFile(filepath.Join(f.cwd, "hold.release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// Then native history links to the child even though the parent has no model.
	parentWatch := d.watch(t, parent)
	parentWatch.until(t, "child result without a Dex model", func(tr *transcript) bool {
		return slices.ContainsFunc(tr.items, func(it item) bool { return it.Kind == "session_result" && it.ChildSessionID == child })
	})
	conn := taskResultDB(t, f.dir)
	waitResultSubmission(t, conn, follow, "done")
	if got := agyTranscript(t, f.cwd); got != "new\nhold\nload\nqueued Web follow-up\n" {
		t.Fatalf("Web dispatch ran more than once or lost the child binding: %q", got)
	}
	waitResults(t, conn, parent, 1)
	if status, history := d.call(t, http.MethodGet, path+"/history?before=9223372036854775807", nil); status != http.StatusOK || !strings.Contains(history, `"kind":"session_result"`) || strings.Contains(history, `"kind":"assistant"`) {
		t.Fatalf("parent should have a result and no model answer: %d %s", status, history)
	}

	// A native child or a Web fork cannot become the parent of a direct dispatch.
	native := newParent(t, d)
	var entry int64
	d.watch(t, native).until(t, "finished native answer", func(tr *transcript) bool {
		for _, item := range tr.items {
			if item.Kind == "assistant" && !tr.running {
				entry = item.EntryID
				return entry > 0
			}
		}
		return false
	})
	fork := d.fork(t, native, entry, false)
	nativeChild := spawnChild(t, d, native, "Native child", "native answer", "echo")
	for _, id := range []int64{fork.ID, nativeChild.conversation(t)} {
		d.must(t, http.MethodPost, fmt.Sprintf("/api/bots/default/sessions/%d/messages", id), fresh, nil, http.StatusForbidden)
	}
}

func TestUserRunsLocalAgyChild(t *testing.T) {
	t.Parallel()
	f := newAgyFixture(t)
	f.loginPath = true
	d := f.start(t, "")
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
		"name": "Default", "provider": "faux", "modelId": "echo", "thinkingLevel": "off", "instructions": "PRIVATE-DEX-INSTRUCTIONS",
	}, nil)
	parent := newParent(t, d)
	// Given an owner who has not enabled agy, the explicit runtime must fail closed.
	if got := f.spawn(t, d, parent, "not authorized"); !strings.Contains(got, "disabled") {
		t.Fatalf("agy without opt-in: %s", got)
	}
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	var setting struct {
		Enabled bool `json:"enabled"`
	}
	d.must(t, http.MethodGet, "/api/settings/local-agy", nil, &setting)
	if !setting.Enabled {
		t.Fatal("owner choice was not saved")
	}
	conn := taskResultDB(t, f.dir)

	// When the parent dispatches and the owner follows up during that run, each runs in order.
	var child childRef
	toolJSON(t, f.spawn(t, d, parent, "hold"), &child)
	id := child.conversation(t)
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	w := d.watch(t, id)
	eventually(t, "agy starts with the cached login PATH", func() (bool, any) {
		_, err := os.Stat(filepath.Join(f.cwd, "hold.entered"))
		if err != nil {
			if turns := childTurns(t, conn, id); len(turns) > 0 && turns[0].status == "unanswered" {
				t.Fatalf("agy did not start: %s", turns[0].reason)
			}
		}
		return err == nil, err
	})
	var ref childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_send", map[string]any{"id": child.ID, "message": "parent next"}), &ref)
	d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "owner next", "mode": "steer"}, nil, http.StatusAccepted)
	d.send(t, id, "owner last")
	w.until(t, "queued parent input", func(tr *transcript) bool {
		return tr.running && slices.ContainsFunc(tr.items, func(it item) bool { return it.Queued && it.Text == "parent next" })
	})
	if err := os.WriteFile(filepath.Join(f.cwd, "hold.release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.until(t, "last owner reply", answeredWith("confirmed: owner last"))
	turns := waitDoneChildTurns(t, conn, id, 4)
	for i, text := range []string{"hold", "parent next", "owner next", "owner last"} {
		if turns[i].answer != "confirmed: "+text {
			t.Fatalf("turn %d: %+v", i, turns[i])
		}
	}
	results := waitResults(t, conn, parent, 2)
	for i, text := range []string{"hold", "parent next"} {
		turn := turns[i].id
		if !slices.ContainsFunc(results, func(r resultRow) bool {
			result := resultBody(t, r.content)
			return r.id == "result:"+turn && result["turn"] == turn && result["answer"] == "confirmed: "+text
		}) {
			t.Fatalf("missing parent result for %q", text)
		}
	}
	if got := agyTranscript(t, f.cwd); got != "new\nhold\nload\nparent next\nload\nowner next\nload\nowner last\n" {
		t.Fatalf("agy calls: %q", got)
	}

	// Then existing history shows only confirmed visible text, including after Dex restarts.
	d.stop()
	d = f.start(t, "")
	_, history := d.call(t, http.MethodGet, path+"/history?before=9223372036854775807", nil)
	for _, text := range []string{"confirmed: hold", "confirmed: parent next", "confirmed: owner last"} {
		if !strings.Contains(history, text) {
			t.Fatalf("missing %q in history: %s", text, history)
		}
	}
	if strings.Contains(history, "PRIVATE") {
		t.Fatalf("non-visible ACP data in history: %s", history)
	}
	d.watch(t, id).until(t, "reopened history", answeredWith("confirmed: owner last"))
	d.send(t, id, "reopened")
	waitDoneChildTurns(t, conn, id, 5)

	// Failures never use the bot fallback. Losing the retained ID does not create a replacement.
	d.must(t, http.MethodPut, "/api/bots/default", map[string]string{
		"name": "Default", "provider": "faux", "modelId": "spawn", "thinkingLevel": "off", "fallbackProvider": "faux", "fallbackModelId": "echo",
	}, nil)
	lost := d.send(t, id, "disconnect")
	d.watch(t, id).until(t, "visible unknown outcome", func(tr *transcript) bool {
		return !tr.running && strings.Contains(fmt.Sprint(tr.items), "outcome is unknown")
	})
	if got := waitResultSubmission(t, conn, lost, "unanswered"); !strings.Contains(got.reason, "outcome is unknown") || got.answer != "" {
		t.Fatalf("unconfirmed outcome: %+v", got)
	}
	if err := os.Remove(filepath.Join(f.cwd, "agy.state")); err != nil {
		t.Fatal(err)
	}
	missing := d.send(t, id, "do not send")
	if got := waitResultSubmission(t, conn, missing, "unanswered"); !strings.Contains(got.reason, "original session") {
		t.Fatalf("missing original: %+v", got)
	}
	if got := agyTranscript(t, f.cwd); !strings.HasSuffix(got, "load\nreopened\nload\ndisconnect\nload\n") || strings.Count(got, "new\n") != 1 {
		t.Fatalf("agy calls after restart and failures: %q", got)
	}
	_, history = d.call(t, http.MethodGet, path+"/history?before=9223372036854775807", nil)
	if strings.Contains(history, "PRIVATE") || !strings.Contains(history, "outcome is unknown") || !strings.Contains(history, "original session") {
		t.Fatalf("history after failure: %s", history)
	}
	waitResults(t, conn, parent, 2)

	// Moving the Dex home cannot select a new agy configuration or session.
	before := agyTranscript(t, f.cwd)
	d.stop()
	f.home = t.TempDir()
	d = f.start(t, "")
	moved := d.send(t, id, "do not run on the new home")
	if got := waitResultSubmission(t, conn, moved, "unanswered"); !strings.Contains(got.reason, "original local agy host, home, or project") {
		t.Fatalf("moved binding: %+v", got)
	}
	if agyTranscript(t, f.cwd) != before {
		t.Fatal("the moved binding reached agy")
	}

	// The native operations that would change the binding are refused.
	for _, req := range []struct {
		method, route string
		body          any
	}{
		{"PUT", "/project", map[string]string{"cwd": t.TempDir()}},
		{"PUT", "/runner", map[string]string{"runnerId": ""}},
		{"PUT", "/settings", map[string]string{"provider": "faux", "modelId": "echo"}},
		{"POST", "/clear", map[string]string{"id": uuid.NewV7().String()}},
		{"POST", "/continue", map[string]string{"id": uuid.NewV7().String()}},
		{"POST", "/compact", nil},
		{"POST", "/fork", map[string]int{"entryId": 1}},
	} {
		d.must(t, req.method, path+req.route, req.body, nil, http.StatusForbidden)
	}
}

func TestUserRecoversAgyWithoutReplayingAnInFlightPrompt(t *testing.T) {
	t.Parallel()
	// Given a retained child with a parent prompt in flight and a Web message behind it.
	f := newAgyFixture(t)
	d := f.start(t, "")
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	parent := newParent(t, d)
	var child childRef
	toolJSON(t, f.spawn(t, d, parent, "first"), &child)
	id := child.conversation(t)
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	conn := taskResultDB(t, f.dir)
	waitResults(t, conn, parent, 1)
	var ref childRef
	toolJSON(t, callSessionTool(t, d, parent, "session_send", map[string]any{"id": child.ID, "message": "hold-restart"}), &ref)
	waitTaskFile(t, filepath.Join(f.cwd, "hold-restart.entered"))
	queued := d.send(t, id, "after restart")

	// When Dex restarts, it reports the unknown parent outcome and runs the queued Web message.
	d.stop()
	d = f.start(t, "")
	results := waitResults(t, conn, parent, 2)
	if failure := resultBody(t, results[1].content); failure["outcome"] != "failed" || !strings.Contains(fmt.Sprint(failure["reason"]), "outcome is unknown") {
		t.Fatalf("interrupted parent result: %+v", failure)
	}
	waitResultSubmission(t, conn, queued, "done")
	if got := agyTranscript(t, f.cwd); got != "new\nfirst\nload\nhold-restart\nload\nafter restart\n" {
		t.Fatalf("calls after restart: %q", got)
	}

	// Then Stop ends a new in-flight turn and withdraws its queued input without replacing agy.
	stopped := d.send(t, id, "hold-stop")
	waitTaskFile(t, filepath.Join(f.cwd, "hold-stop.entered"))
	withdrawn := d.send(t, id, "do not run after stop")
	d.must(t, http.MethodPost, path+"/abort", nil, nil)
	for _, id := range []string{stopped, withdrawn} {
		if got := waitResultSubmission(t, conn, id, "unanswered"); got.reason != "stopped" {
			t.Fatalf("stopped input: %+v", got)
		}
	}
	next := d.send(t, id, "after stop")
	waitResultSubmission(t, conn, next, "done")
	if got := agyTranscript(t, f.cwd); !strings.HasSuffix(got, "load\nhold-stop\nload\nafter stop\n") || strings.Count(got, "new\n") != 1 {
		t.Fatalf("calls after Stop: %q", got)
	}
	waitResults(t, conn, parent, 2)
}

func TestUserKeepsConfirmedAgyAnswerAcrossShutdown(t *testing.T) {
	t.Parallel()
	// Given a warm agy child, let the fake send end_turn and wait for Dex to close stdin.
	f := newAgyFixture(t)
	d := f.start(t, "")
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	parent := newParent(t, d)
	var child childRef
	toolJSON(t, f.spawn(t, d, parent, "first"), &child)
	id := child.conversation(t)
	conn := taskResultDB(t, f.dir)
	waitResults(t, conn, parent, 1)
	request := d.send(t, id, "confirm-then-close")
	waitTaskFile(t, filepath.Join(f.cwd, "confirm-then-close.eof"))

	// When Dex closes during the EOF grace, the confirmed output remains on disk.
	d.stop()
	var answer, failure sql.NullString
	if err := conn.QueryRowContext(t.Context(), `SELECT answer, failure FROM agy_attempts WHERE submission_id = ?`, request).Scan(&answer, &failure); err != nil {
		t.Fatal(err)
	}
	const confirmed = "confirmed: confirm-then-close"
	if !answer.Valid || answer.String != confirmed || failure.Valid {
		t.Fatalf("Dex lost the confirmed agy answer after stdin EOF: answer=%+v failure=%+v", answer, failure)
	}

	// Then recovery projects the saved answer or reports the projection cutoff, without replay.
	d = f.start(t, "")
	eventually(t, "confirmed agy input settles after restart", func() (bool, any) {
		got := resultSubmission(t, conn, request)
		if got.status == "pending" {
			return false, got
		}
		if (got.status != "done" || got.answer != confirmed) && (got.status != "unanswered" || !strings.Contains(got.reason, "could not project the confirmed agy answer")) {
			t.Fatalf("recovery lost the confirmed outcome: %+v", got)
		}
		return true, got
	})
	next := d.send(t, id, "after confirmed shutdown")
	waitResultSubmission(t, conn, next, "done")
	if got := agyTranscript(t, f.cwd); got != "new\nfirst\nload\nconfirm-then-close\nload\nafter confirmed shutdown\n" {
		t.Fatalf("agy calls after a confirmed shutdown: %q", got)
	}
	waitResults(t, conn, parent, 1)
}

func TestUserSeesAgyDeadlineWithoutPromptReplay(t *testing.T) {
	t.Parallel()
	// Given a warm agy child, hold the next prompt at the external ACP boundary.
	f := newAgyFixture(t)
	f.timeout = 2 * time.Second
	d := f.start(t, "")
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	parent := newParent(t, d)
	var child childRef
	toolJSON(t, f.spawn(t, d, parent, "first"), &child)
	id := child.conversation(t)
	conn := taskResultDB(t, f.dir)
	waitResults(t, conn, parent, 1)
	request := d.send(t, id, "hold-timeout")
	waitTaskFile(t, filepath.Join(f.cwd, "hold-timeout.entered"))

	// When the local deadline expires, history shows both the timeout and the unknown outcome.
	if got := waitResultSubmission(t, conn, request, "unanswered"); !strings.Contains(got.reason, "local time limit") || !strings.Contains(got.reason, "outcome is unknown") {
		t.Fatalf("agy deadline was not distinguished from a transport failure: %+v", got)
	}
	path := fmt.Sprintf("/api/bots/default/sessions/%d/history?before=9223372036854775807", id)
	if status, history := d.call(t, http.MethodGet, path, nil); status != http.StatusOK || !strings.Contains(history, "local time limit") {
		t.Fatalf("timeout not visible in history: %d %s", status, history)
	}

	// Then a new message loads the same session, without sending the timed out prompt again.
	next := d.send(t, id, "after timeout")
	waitResultSubmission(t, conn, next, "done")
	if got := agyTranscript(t, f.cwd); got != "new\nfirst\nload\nhold-timeout\nload\nafter timeout\n" {
		t.Fatalf("agy calls after the local timeout: %q", got)
	}
}

func TestUserDoesNotOverlapAgyAfterHostCrash(t *testing.T) {
	t.Parallel()
	// Given a running agy process with one more prompt in the queue.
	f := newAgyFixture(t)
	d, crash := f.startProcess(t)
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	parent := newParent(t, d)
	var child childRef
	toolJSON(t, f.spawn(t, d, parent, "first"), &child)
	id := child.conversation(t)
	conn := taskResultDB(t, f.dir)
	waitResults(t, conn, parent, 1)
	active := d.send(t, id, "hold-crash")
	releasePath := filepath.Join(f.cwd, "hold-crash.release")
	t.Cleanup(func() { _ = os.WriteFile(releasePath, nil, 0o600) })
	oldGroup, err := strconv.Atoi(waitTaskFile(t, filepath.Join(f.cwd, "hold-crash.entered")))
	if err != nil || oldGroup <= 0 {
		t.Fatalf("invalid fixture process group: %v", err)
	}
	queued := d.send(t, id, "must not overlap")

	// When Dex is killed, the fake CLI remains alive and ignores stdin while it works.
	crash()
	d = f.start(t, "")
	// Then recovery does not replay the active prompt or launch another CLI while it is alive.
	if got := waitResultSubmission(t, conn, active, "unanswered"); !strings.Contains(got.reason, "outcome is unknown") {
		t.Fatalf("crashed input: %+v", got)
	}
	if got := waitResultSubmission(t, conn, queued, "unanswered"); !strings.Contains(got.reason, "previous agy process has not exited") {
		t.Fatalf("queued input after crash: %+v", got)
	}
	if got := agyTranscript(t, f.cwd); got != "new\nfirst\nload\nhold-crash\n" {
		t.Fatalf("calls after abrupt restart: %q", got)
	}
	if err := os.WriteFile(releasePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitTaskFile(t, filepath.Join(f.cwd, "hold-crash.finished"))
	eventually(t, "old agy process group exits", func() (bool, any) {
		err := syscall.Kill(-oldGroup, 0)
		return errors.Is(err, syscall.ESRCH), err
	})
	// A new direct user message now loads the original session.
	continued := d.send(t, id, "after old group exited")
	if got := waitResultSubmission(t, conn, continued, "done"); got.answer != "confirmed: after old group exited" {
		t.Fatalf("continued answer: %+v", got)
	}
	if got := agyTranscript(t, f.cwd); got != "new\nfirst\nload\nhold-crash\nload\nafter old group exited\n" {
		t.Fatalf("calls after the old group exited: %q", got)
	}
	waitResults(t, conn, parent, 1)
}

func (f agyFixture) startProcess(t *testing.T) (*dex, func()) {
	t.Helper()
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(f.dir, "fixture-address")
	cmd := exec.CommandContext(t.Context(), program, "agy-test-host", f.dir, f.home, f.bin, ready)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(kill)
	target, err := url.Parse(strings.TrimSpace(waitTaskFile(t, ready)))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(httputil.NewSingleHostReverseProxy(target))
	crash := sync.OnceFunc(func() { srv.CloseClientConnections(); kill(); srv.Close() })
	t.Cleanup(crash)
	return &dex{srv: srv}, crash
}

func serveAgyFixture(args []string) error {
	f := agyFixture{dir: args[0], home: args[1], bin: args[2]}
	a, err := app.Start(context.Background(), f.config(""))
	if err != nil {
		return err
	}
	defer a.Close()
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.WriteFile(args[3], []byte("http://"+listener.Addr().String()), 0o600); err != nil {
		return err
	}
	server := &http.Server{Handler: a.Handler(), ReadHeaderTimeout: 5 * time.Second}
	return server.Serve(listener)
}

func TestUserLimitsAgyToOptedInDirectWebInput(t *testing.T) {
	t.Parallel()
	// Given a token-protected Dex host, only the signed-in owner can opt in.
	f := newAgyFixture(t)
	const token = "test-owner-token-for-agy-0123456789"
	d := f.start(t, token)
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusUnauthorized)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.srv.Client().Jar = jar
	d.must(t, http.MethodPost, "/api/session", map[string]string{"token": token}, nil, http.StatusNoContent)
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": true}, nil, http.StatusNoContent)
	parent := newParent(t, d)

	// When a Routine runs in the parent, its input cannot use agy even with the setting enabled.
	d.setModel(t, "direct")
	arg := map[string]any{"runtime": "agy", "title": "Denied", "message": "deferred", "cwd": f.cwd}
	var routine automationInfo
	d.must(t, http.MethodPost, routinesPath, boundRoutine(parent, "session_new "+childJSON(t, arg)), &routine, http.StatusCreated)
	run := d.runNow(t, routine.ID)
	d.watch(t, parent).until(t, "refused deferred agy call", func(tr *transcript) bool {
		return !tr.running && slices.ContainsFunc(tr.items, func(it item) bool {
			return it.Kind == "assistant" && strings.Contains(it.Text, "agy requires a live owner message")
		})
	})
	settledRoutine(t, d, routine.ID, run.ID)
	if got := f.spawn(t, d, d.mainSession(t), "Main does not delegate"); !strings.Contains(got, "separate Web session") {
		t.Fatalf("agy call in Main: %s", got)
	}
	if _, err := os.Stat(filepath.Join(f.cwd, "agy.calls")); !os.IsNotExist(err) {
		t.Fatal("a denied input reached the external CLI")
	}

	// Then a direct call is allowed, but permission requests are never approved.
	var child childRef
	toolJSON(t, f.spawn(t, d, parent, "permission"), &child)
	id := child.conversation(t)
	path := fmt.Sprintf("/api/bots/default/sessions/%d", id)
	conn := taskResultDB(t, f.dir)
	results := waitResults(t, conn, parent, 1)
	if failure := resultBody(t, results[0].content); failure["outcome"] != "failed" || !strings.Contains(fmt.Sprint(failure["reason"]), "Dex denied") {
		t.Fatalf("permission result: %+v", failure)
	}
	if got := agyTranscript(t, f.cwd); got != "new\npermission\ndenied\n" {
		t.Fatalf("permission response: %q", got)
	}
	d.must(t, http.MethodPost, routinesPath, boundRoutine(id, "do not run"), nil, http.StatusBadRequest)
	d.must(t, http.MethodPut, "/api/settings/local-agy", map[string]bool{"enabled": false}, nil, http.StatusNoContent)
	d.must(t, http.MethodPost, path+"/messages", map[string]string{"id": uuid.NewV7().String(), "text": "after opt-out"}, nil, http.StatusForbidden)
}

func agyTranscript(t *testing.T, cwd string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(cwd, "agy.calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const fakeAgySessionID = "PRIVATE-ID"

// This fixture runs only as the external agy executable. It checks the wire boundary,
// records request order, and retains one session across processes.
func fakeAgy() error {
	if len(os.Args) != 5 || os.Args[1] != "acp" || os.Args[2] != "--disable-telemetry" || os.Args[3] != "--cli_log_file" || os.Args[4] != os.DevNull {
		return fmt.Errorf("wrong agy command")
	}
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "HOME", "PATH", "TMPDIR", "USER", "LOGNAME", "LANG":
		default:
			return fmt.Errorf("unexpected environment")
		}
	}
	if os.Getenv("LANG") != "C" {
		return fmt.Errorf("agy did not inherit the host LANG")
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		resolved, _ := filepath.EvalSymlinks(dir)
		if !filepath.IsAbs(dir) || resolved == cwd {
			return fmt.Errorf("unsafe agy PATH entry")
		}
	}
	log, err := os.OpenFile("agy.calls", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	write := func(value any) {
		data, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		fmt.Println(string(data))
	}
	in := bufio.NewScanner(os.Stdin)
	loaded, created, completed := false, false, false
	for in.Scan() {
		var req struct {
			ID     int            `json:"id"`
			Method string         `json:"method"`
			Params jsontext.Value `json:"params"`
		}
		if err := json.Unmarshal(in.Bytes(), &req); err != nil {
			return err
		}
		result := func(body any) { write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": body}) }
		fail := func() {
			write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "PRIVATE-ERROR"}})
		}
		switch req.Method {
		case "initialize":
			var params struct {
				Version int            `json:"protocolVersion"`
				Caps    map[string]any `json:"clientCapabilities"`
				Other   map[string]any `json:",unknown"`
			}
			if json.Unmarshal(req.Params, &params) != nil || params.Version != 1 || params.Caps == nil || len(params.Caps) != 0 || len(params.Other) != 0 {
				return fmt.Errorf("non-isolated ACP initialize")
			}
			result(map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]bool{"loadSession": true}})
		case "session/new", "session/load":
			var params struct {
				Cwd        string         `json:"cwd"`
				SessionID  string         `json:"sessionId"`
				MCPServers []any          `json:"mcpServers"`
				Other      map[string]any `json:",unknown"`
			}
			wd, err := os.Getwd()
			if err != nil || json.Unmarshal(req.Params, &params) != nil || params.Cwd != wd || params.MCPServers == nil || len(params.MCPServers) != 0 || len(params.Other) != 0 {
				return fmt.Errorf("non-isolated ACP session")
			}
			if req.Method == "session/new" {
				fmt.Fprintln(log, "new")
				created = true
				result(map[string]string{"sessionId": fakeAgySessionID})
			} else {
				fmt.Fprintln(log, "load")
				if data, err := os.ReadFile("agy.state"); err != nil || string(data) != params.SessionID {
					fail()
					continue
				}
				agyUpdate(write, "agent_message_chunk", "PRIVATE-LOADED-HISTORY")
				result(map[string]any{})
			}
			loaded = true
		case "session/prompt":
			var params struct {
				SessionID string `json:"sessionId"`
				Prompt    []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"prompt"`
				Other map[string]any `json:",unknown"`
			}
			if !loaded || json.Unmarshal(req.Params, &params) != nil || params.SessionID != fakeAgySessionID || len(params.Prompt) != 1 || params.Prompt[0].Type != "text" || len(params.Other) != 0 {
				return fmt.Errorf("invalid ACP prompt")
			}
			text := params.Prompt[0].Text
			fmt.Fprintln(log, text)
			if strings.Contains(text, "\n") {
				return fmt.Errorf("extra context in ACP prompt")
			}
			if text == "hold" || strings.HasPrefix(text, "hold-") {
				if err := os.WriteFile(text+".entered", []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
					return err
				}
				deadline := time.Now().Add(20 * time.Second)
				for {
					if _, err := os.Stat(text + ".release"); err == nil {
						break
					}
					if time.Now().After(deadline) {
						return fmt.Errorf("hold was not released")
					}
					<-time.After(10 * time.Millisecond)
				}
				if text == "hold-crash" {
					return os.WriteFile(text+".finished", []byte("released"), 0o600)
				}
			}
			if text == "permission" {
				write(map[string]any{"jsonrpc": "2.0", "id": "perm", "method": "session/request_permission", "params": map[string]string{"details": "PRIVATE-PERMISSION"}})
				var response struct {
					ID     string `json:"id"`
					Result struct {
						Outcome struct {
							Outcome string `json:"outcome"`
						} `json:"outcome"`
					} `json:"result"`
				}
				if !in.Scan() || json.Unmarshal(in.Bytes(), &response) != nil || response.ID != "perm" || response.Result.Outcome.Outcome != "cancelled" {
					return fmt.Errorf("agy permission was not denied")
				}
				fmt.Fprintln(log, "denied")
			}
			agyUpdate(write, "agent_thought_chunk", "PRIVATE-THOUGHT")
			agyUpdate(write, "tool_call_update", "PRIVATE-TOOL")
			if text == "disconnect" {
				agyUpdate(write, "agent_message_chunk", "PRIVATE-UNCONFIRMED")
				return nil
			}
			agyUpdate(write, "agent_message_chunk", "confirmed: ")
			agyUpdate(write, "agent_message_chunk", text)
			result(map[string]string{"stopReason": "end_turn"})
			if text == "confirm-then-close" {
				// Before the test closes Dex, only a consumed end_turn can close stdin.
				if in.Scan() || in.Err() != nil {
					return fmt.Errorf("expected EOF after end_turn")
				}
				if err := os.WriteFile(text+".eof", []byte("received EOF"), 0o600); err != nil {
					return err
				}
				// Stay alive in the grace period until Dex kills this fixture.
				<-time.After(20 * time.Second)
				return fmt.Errorf("Dex did not reap agy")
			}
			completed = text != "permission"
		default:
			return fmt.Errorf("unexpected ACP request")
		}
	}
	if err := in.Err(); err != nil {
		return err
	}
	if created && completed {
		// A group kill before EOF cannot save the fixture session for the next load.
		return os.WriteFile("agy.state", []byte(fakeAgySessionID), 0o600)
	}
	return nil
}

func agyUpdate(write func(any), kind, text string) {
	write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
		"sessionId": fakeAgySessionID, "update": map[string]any{"sessionUpdate": kind, "content": map[string]string{"type": "text", "text": text}},
	}})
}
