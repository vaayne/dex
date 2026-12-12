package wechat

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/channel"
)

func TestUserWeChatSendPreservesRetryAfter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, after string
		status      int
		date        bool
	}{
		{name: "rate limit seconds", status: http.StatusTooManyRequests, after: "60"},
		{name: "unavailable date", status: http.StatusServiceUnavailable, date: true},
		{name: "invalid header", status: http.StatusTooManyRequests, after: "not a delay"},
		{name: "expired date", status: http.StatusServiceUnavailable, after: "Wed, 21 Oct 2015 07:28:00 GMT"},
		{name: "no header", status: http.StatusServiceUnavailable},
		{name: "unrelated status", status: http.StatusBadRequest, after: "60"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			// Given an iLink response with an optional rate-limit wait.
			deadline := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/ilink/bot/sendmessage" {
					t.Errorf("unexpected path: %s", r.URL.Path)
				}
				if tc.date {
					w.Header().Set("Retry-After", deadline.Format(http.TimeFormat))
				} else if tc.after != "" {
					w.Header().Set("Retry-After", tc.after)
				}
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(server.Close)
			c := newClient(Options{HTTPClient: server.Client()})

			// When Dex tries the message send.
			before := time.Now()
			err := c.call(t.Context(), server.URL, "token", http.MethodPost, "sendmessage", map[string]any{}, nil, 10*time.Second)

			// Then valid waits on 429 and 503 preserve both the delay and status.
			api, ok := errors.AsType[*apiError](err)
			if !ok || api.HTTPStatus != tc.status {
				t.Fatalf("err=%T (%v); want HTTP status %d", err, err, tc.status)
			}
			retry, ok := errors.AsType[*channel.RetryError](err)
			switch {
			case tc.date:
				if !ok || retry.After < time.Until(deadline) || retry.After > deadline.Sub(before) {
					t.Fatalf("retry=%+v; want wait until %s", retry, deadline)
				}
			case tc.status == http.StatusTooManyRequests && tc.after == "60":
				if !ok || retry.After != time.Minute {
					t.Fatalf("retry=%+v; want 60s", retry)
				}
			case ok:
				t.Fatalf("unexpected retry delay %s", retry.After)
			}
		})
	}
}
