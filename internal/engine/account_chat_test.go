package engine

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestUserChatsWithoutHostCapabilities(t *testing.T) {
	t.Parallel()
	bots := coreEngine(t, Config{ChatClient: func(context.Context, string, ModelRef, string) *http.Client { return http.DefaultClient }})
	ref := coreCreate(t, bots, "member", coreOptions("echo"))
	submitted, err := bots.Submit(t.Context(), ref, Input{Options: coreOptions("echo"), RequestID: "1", Kind: "message", Origin: "web", Content: "private", ChatGrant: "test-grant"})
	if err != nil {
		t.Fatal(err)
	}
	result := coreWait(t, submitted)
	if result.Answer != "echo: private" {
		t.Fatalf("chat: %+v", result)
	}
	options := coreOptions("echo")
	options.Cwd = "/"
	if _, err := bots.Submit(t.Context(), ref, Input{Options: options, RequestID: "2", Kind: "message", Origin: "web", Content: "again"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("host directory accepted: %v", err)
	}
}
