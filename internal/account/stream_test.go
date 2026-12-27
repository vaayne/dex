package account

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/live"
)

func TestUserLosesOpenTranscriptWhenIdentityExpires(t *testing.T) {
	for _, change := range []string{"disable", "revoke"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			root := t.TempDir()
			conn, err := db.Open(ctx, filepath.Join(root, "control.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			code, err := Create(ctx, conn, "owner", "Member", "user")
			if err != nil {
				t.Fatal(err)
			}
			token, err := Claim(ctx, conn, code)
			if err != nil {
				t.Fatal(err)
			}
			q := sqlc.New(conn)
			user, err := Authenticate(ctx, q, token)
			if err != nil {
				t.Fatal(err)
			}
			started, release := make(chan struct{}, 1), make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				select {
				case started <- struct{}{}:
				case <-r.Context().Done():
					return
				}
				select {
				case <-release:
				case <-r.Context().Done():
					return
				case <-ctx.Done():
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprint(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"model\":\"test-api\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"private reply\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			}))
			defer upstream.Close()
			if _, err = conn.ExecContext(ctx, `INSERT INTO providers(id,name,api,models,base_url,api_key,created_at,owner_id) VALUES('p','P','openai-completions','test-api',?,'sample',1,?)`, upstream.URL, user.ID); err != nil {
				t.Fatal(err)
			}
			chat, err := openChat(conn, root, user.ID, upstream.Client().Transport, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer chat.Close(ctx)
			submission, err := chat.Send(ctx, user.DefaultBotID, "request", "private question", engine.ModelRef{Provider: "p", ModelID: "test-api"})
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			verify := func(ctx context.Context) error { _, err := Authenticate(ctx, q, token); return err }
			watch, err := chat.Watch(ctx, user.DefaultBotID)
			if err != nil {
				t.Fatal(err)
			}
			stream := live.OpenTranscript(ctx, watch, verify)
			defer stream.Close()
			reader := bufio.NewReader(stream)
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					t.Fatal(err)
				}
				if line == "\n" {
					break
				}
			}
			partial := live.OpenTranscript(ctx, nil, verify)
			defer partial.Close()
			if n, err := partial.Read(make([]byte, 1)); n != 1 || err != nil {
				t.Fatalf("first snapshot byte: %d, %v", n, err)
			}
			if change == "disable" {
				disabled := true
				err = Update(ctx, conn, "owner", user.ID, "", &disabled)
			} else {
				_, err = conn.ExecContext(ctx, "UPDATE user_tokens SET revoked_at=1 WHERE user_id=?", user.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			close(release)
			if _, err := reader.ReadByte(); !errors.Is(err, ErrDenied) {
				t.Errorf("received stream data after %s: %v", change, err)
			}
			if n, err := partial.Read(make([]byte, 1024)); n != 0 || !errors.Is(err, ErrDenied) {
				t.Errorf("snapshot continued after %s: %d bytes, %v", change, n, err)
			}
			expired := live.OpenTranscript(ctx, nil, verify)
			defer expired.Close()
			if n, err := expired.Read(make([]byte, 1024)); n != 0 || !errors.Is(err, ErrDenied) {
				t.Errorf("snapshot after %s: %d bytes, %v", change, n, err)
			}
			result, err := submission.Wait(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if change == "disable" {
				if result.Status != "unanswered" || result.Reason != "model_error" || result.Answer != "" || result.AnswerID != 0 {
					t.Fatalf("disabled account completed its old input: %+v", result)
				}
			} else if result.Status != "done" || result.Answer != "private reply" {
				t.Fatalf("device revocation stopped an already admitted input: %+v", result)
			}
		})
	}
}
