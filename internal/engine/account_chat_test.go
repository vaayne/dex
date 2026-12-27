package engine

import (
	"errors"
	"net/http"
	"testing"
)

func TestUserChatsWithoutHostCapabilities(t *testing.T) {
	t.Parallel()
	bots := coreEngine(t, Config{ChatClient: func(string, string) *http.Client { return http.DefaultClient }})
	ref := coreCreate(t, bots, "member", coreOptions("echo"))
	result := coreWait(t, coreSubmit(t, bots, ref, "1", "private", "echo"))
	if result.Answer != "echo: private" {
		t.Fatalf("chat: %+v", result)
	}
	options := coreOptions("echo")
	options.Cwd = "/"
	if _, err := bots.Submit(t.Context(), ref, Input{Options: options, RequestID: "2", Kind: "message", Origin: "web", Content: "again"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("host directory accepted: %v", err)
	}
}
