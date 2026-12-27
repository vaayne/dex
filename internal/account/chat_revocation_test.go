package account

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/live"
)

func TestUserCannotRunQueuedInputWithAReplacementGrant(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"bot", "provider"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			checkReplacementGrant(t, kind)
		})
	}
}

func checkReplacementGrant(t *testing.T, kind string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	received, release := make(chan struct{}), make(chan struct{})
	var finish sync.Once
	var calls, backupCalls atomic.Int32
	var recovered atomic.Bool
	var inFlight atomic.Bool
	writeAnswer := func(w http.ResponseWriter, text string) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"test-api\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", text)
	}
	backup := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		backupCalls.Add(1)
		writeAnswer(w, "backup answer")
	}))
	defer backup.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch {
		case !recovered.Load():
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, "temporary primary failure")
		case inFlight.CompareAndSwap(false, true):
			w.Header().Set("Content-Type", "text/event-stream")
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Error(err)
			}
			close(received)
			select {
			case <-release:
				writeAnswer(w, "revoked answer")
			case <-r.Context().Done():
			}
		default:
			writeAnswer(w, "provider answer")
		}
	}))
	defer upstream.Close()
	defer finish.Do(func() { close(release) })
	owner := "member"
	if kind == "bot" {
		owner = "owner"
	}
	_, err = conn.ExecContext(ctx, `INSERT INTO users(id,name,role,default_bot_id,created_at) VALUES ('member','Member','user','private',1);
INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at,shareable) VALUES ('coder','Coder','','',?1,1,1);
INSERT INTO bots(id,name,model_provider,model_id,owner_id,created_at,fallback_provider,fallback_model_id) VALUES ('private','Private','','','member',1,'backup','test-api');
UPDATE bots SET fallback_provider='backup',fallback_model_id='test-api' WHERE id='coder' AND owner_id='member';
INSERT INTO providers(id,name,api,models,base_url,created_at,shareable,owner_id) VALUES ('sample','Sample','openai-completions','test-api',?2,1,1,'owner'), ('backup','Backup','openai-completions','test-api',?3,1,0,'member')`, owner, upstream.URL, backup.URL)
	if err != nil {
		t.Fatal(err)
	}
	grant := Grant{Actor: "owner", User: "member", Kind: "provider", ID: "sample"}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	if kind == "bot" {
		grant.Kind, grant.ID = "bot", "coder"
		if err = grant.Set(ctx, conn, true); err != nil {
			t.Fatal(err)
		}
	}
	chat, err := openChat(conn, root, "member", upstream.Client().Transport, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		finish.Do(func() { close(release) })
		_ = chat.Close(context.WithoutCancel(ctx))
	}()
	model := engine.ModelRef{Provider: "sample", ModelID: "test-api"}
	prior, err := chat.Send(ctx, "coder", "prior", "prior", model)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := prior.Wait(ctx); err != nil || result.Status != "done" || result.Answer != "backup answer" || calls.Load() < 1 || backupCalls.Load() != 1 {
		t.Fatalf("authorized backup did not answer after primary failure: %+v, %v, primary=%d backup=%d", result, err, calls.Load(), backupCalls.Load())
	}
	workingCalls := calls.Load()
	recovered.Store(true)
	watch, err := chat.Watch(ctx, "coder")
	if err != nil {
		t.Fatal(err)
	}
	body := live.OpenTranscript(ctx, watch, func(context.Context) error { return nil })
	defer body.Close()
	stream := bufio.NewReader(body)
	readFrame := func() string {
		t.Helper()
		var frame strings.Builder
		for {
			line, err := stream.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == "\n" {
				return frame.String()
			}
			frame.WriteString(line)
		}
	}
	if snapshot := readFrame(); !strings.Contains(snapshot, "snapshot") || !strings.Contains(snapshot, "backup answer") {
		t.Fatalf("missing prior answer in raw SSE snapshot: %s", snapshot)
	}
	first, err := chat.Send(ctx, "coder", "first", "first", model)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-received:
	case <-ctx.Done():
		t.Fatal("provider did not receive the initial input")
	}
	queued, err := chat.Send(ctx, "coder", "queued", "queued", model)
	if err != nil {
		t.Fatal(err)
	}
	if running, err := first.Running(ctx); err != nil || !running {
		t.Fatalf("first input %d is not in flight: %v, %v", first.ID, running, err)
	}
	if pending, err := queued.Queued(ctx); err != nil || !pending {
		t.Fatalf("second input %d is not queued: %v, %v", queued.ID, pending, err)
	}
	if err = grant.Set(ctx, conn, false); err != nil {
		t.Fatal(err)
	}
	if err = grant.Set(ctx, conn, true); err != nil {
		t.Fatal(err)
	}
	finish.Do(func() { close(release) })
	if first.ID == 0 || queued.ID == 0 || first.ID == queued.ID {
		t.Fatalf("invalid input IDs: active=%d queued=%d", first.ID, queued.ID)
	}
	for _, submitted := range []*engine.Submission{first, queued} {
		result, err := submitted.Wait(ctx)
		if err != nil || result.Status != "unanswered" || result.Reason != "model_error" || result.Answer != "" || result.AnswerID != 0 {
			t.Errorf("obsolete input %d: outcome=%+v wait=%v", submitted.ID, result, err)
		}
	}
	if calls.Load() != workingCalls+1 || backupCalls.Load() != 1 {
		t.Errorf("obsolete inputs made additional calls: primary=%d backup=%d", calls.Load(), backupCalls.Load())
	}
	history, err := chat.History(ctx, "coder", 1<<62, 100)
	if err != nil {
		t.Fatal(err)
	}
	var existingAnswer bool
	for _, item := range history.Items {
		existingAnswer = existingAnswer || item.Text == "backup answer"
		if item.Text == "revoked answer" || item.Text == "provider answer" {
			t.Errorf("obsolete answer in history: %+v", item)
		}
	}
	if !existingAnswer {
		t.Error("prior answer is missing from history")
	}
	fresh, err := chat.Send(ctx, "coder", "fresh", "fresh", model)
	if err != nil {
		t.Fatal(err)
	}
	result, err := fresh.Wait(ctx)
	if err != nil || result.Status != "done" || result.Answer != "provider answer" || calls.Load() != workingCalls+2 || backupCalls.Load() != 1 {
		t.Fatalf("new input could not use replacement grant: result=%+v primary=%d backup=%d err=%v", result, calls.Load(), backupCalls.Load(), err)
	}
	for {
		frame := readFrame()
		if strings.Contains(frame, "revoked answer") {
			t.Fatalf("revoked answer in raw SSE: %s", frame)
		}
		if strings.Contains(frame, "provider answer") {
			break
		}
	}
}
