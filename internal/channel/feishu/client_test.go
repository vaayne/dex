package feishu

import (
	"context"
	"encoding/json/v2"
	"errors"

	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/channel"
)

func TestUserFeishuRejectsInvalidWebSocketServiceID(t *testing.T) {
	for _, serviceID := range []string{"-1", "2147483648"} {
		t.Run(serviceID, func(t *testing.T) {
			// Given a platform that returns a service ID outside the allowed range.
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/callback/ws/endpoint" {
					t.Errorf("unexpected request to %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				_ = json.MarshalWrite(w, map[string]any{"code": 0, "data": map[string]string{
					"URL": "ws://" + r.Host + "/ws?service_id=" + serviceID,
				}})
			}))
			t.Cleanup(server.Close)

			// When Dex starts the listener and receives its first status.
			c := newClient(Config{AppID: "cli_fake", AppSecret: "fake", APIURL: server.URL})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var status error
			err := c.Listen(ctx, nil, func(err error) {
				status = err
				cancel()
			})

			// Then Dex reports an invalid service ID without starting a WebSocket handshake.
			if err != nil || status == nil || status.Error() != "feishu returned an invalid service ID" {
				t.Fatalf("listen error=%v, status=%v; want invalid service ID status", err, status)
			}
		})
	}
}

func TestUserFeishuReactionDoesNotReplayOnRedirect(t *testing.T) {
	// Given a platform that redirects a reaction mutation.
	var replays atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
		case "/open-apis/im/v1/messages/om_original/reactions":
			http.Redirect(w, r, "/replay", http.StatusTemporaryRedirect)
		case "/replay":
			replays.Add(1)
			_, _ = w.Write([]byte(`{"code":0,"data":{"reaction_id":"duplicate"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	bot := New(Config{AppID: "cli_fake", AppSecret: "fake", APIURL: server.URL}, nil, nil, nil)

	// When Dex adds a status reaction.
	id, err := bot.React(t.Context(), "feishu:owner", "om_original", "", channel.ReactionQueued)

	// Then the redirect must not cause another POST or produce a confirmed ID.
	if got := replays.Load(); got != 0 || id != "" || err == nil {
		t.Fatalf("redirected mutations=%d, reaction=%q, err=%v; want no replay or confirmation", got, id, err)
	}
}

func TestUserFeishuUnconfirmedCreateDoesNotSucceed(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"missing ID", `{"code":0,"data":null}`, http.StatusOK},
		{"error status with ID", `{"code":0,"data":{"message_id":"wrong"}}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Given a platform that responds without confirming a send.
			var creates atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
					return
				}
				creates.Add(1)
				var data map[string]string
				if err := json.UnmarshalRead(r.Body, &data); err != nil || data["uuid"] != "stable-id" || r.URL.Query().Get("receive_id_type") != "open_id" || r.Header.Get("Authorization") != "Bearer token" {
					t.Errorf("invalid message create: method=%s query=%s payload=%v err=%v", r.Method, r.URL.RawQuery, data, err)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(server.Close)

			// When Dex sends once with a stable UUID.
			c := newClient(Config{AppID: "cli_fake", AppSecret: "fake", APIURL: server.URL})
			id, err := c.Send(t.Context(), "owner", "interactive", "{}", "stable-id")

			// Then Dex does not report a platform confirmation or replay the send.
			if got := creates.Load(); got != 1 || id != "" || err == nil {
				t.Fatalf("creates=%d, message=%q, err=%v; want one attempt without confirmation", got, id, err)
			}
		})
	}
}

func TestUserFeishuSendPreservesRetryAfter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, after string
		attempts    int32
		date        bool
	}{
		{name: "seconds", after: "60", attempts: 1},
		{name: "HTTP date", date: true, attempts: 1},
		{name: "last attempt", after: "1", attempts: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given Feishu rate limits a message create.
			var creates atomic.Int32
			deadline := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"token","expire":7200}`))
					return
				}
				if r.URL.Path != "/open-apis/im/v1/messages" {
					t.Errorf("unexpected path: %s", r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if creates.Add(1) >= tc.attempts {
					after := tc.after
					if tc.date {
						after = deadline.Format(http.TimeFormat)
					}
					w.Header().Set("Retry-After", after)
				}
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"code":99991400}`))
			}))
			t.Cleanup(server.Close)
			c := newClient(Config{AppID: "cli_fake", AppSecret: "fake", APIURL: server.URL})

			// When Dex sends the frozen message.
			before := time.Now()
			id, err := c.Send(t.Context(), "owner", "interactive", "{}", "stable-id")

			// Then the sender receives the wait and the original status, without a confirmation.
			retry, ok := errors.AsType[*channel.RetryError](err)
			api, apiOK := errors.AsType[*apiError](err)
			if got := creates.Load(); got != tc.attempts || id != "" || !ok || !apiOK || api.Status != http.StatusTooManyRequests {
				t.Fatalf("creates=%d, ID=%q, err=%T (%v); want %d creates and a rate-limit retry", got, id, err, err, tc.attempts)
			}
			switch {
			case tc.date:
				if retry.After < time.Until(deadline) || retry.After > deadline.Sub(before) {
					t.Fatalf("retry after = %s, want wait until %s", retry.After, deadline)
				}
			case tc.attempts == 3:
				if retry.After != time.Second {
					t.Fatalf("retry after = %s, want 1s", retry.After)
				}
			default:
				if retry.After != time.Minute {
					t.Fatalf("retry after = %s, want 60s", retry.After)
				}
			}
		})
	}
}
