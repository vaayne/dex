package session

import (
	"context"
	"errors"
	"testing"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

func TestUserPluginApprovalRequiresATrustedOwnerAnswer(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	id, call := taskParent(t, r)
	ctx := t.Context()
	checkGrant := func(context.Context, *sqlc.Queries) error { return nil }

	// Given a live input from an untrusted source, it cannot create an Owner question.
	if _, err := r.q.CreateSubmission(ctx, sqlc.CreateSubmissionParams{
		ID: "wake", SessionID: id, Source: db.SourceWake, Origin: "web",
		Content: "Run the plugin", Attachments: "null", CreatedAt: 1,
	}); err != nil {
		t.Fatal(err)
	}
	untrusted := call
	untrusted.SourceRequestID, untrusted.Key = "wake", "bot/wake-1"
	if ok, err := r.service.ApprovePluginTool(ctx, untrusted, "Run notes_read with arguments {}?", `"fixture"`, checkGrant); ok || !errors.Is(err, ErrQuestionInvalid) {
		t.Fatalf("untrusted request: approved=%t err=%v", ok, err)
	}

	// When an Owner asks to run the plugin, a plain reply with the approval text
	// cannot claim it. The Owner still sees the original question.
	if ok, err := r.service.ApprovePluginTool(ctx, call, "Run notes_read with arguments {}?", `"fixture"`, checkGrant); ok || err != nil {
		t.Fatalf("request: approved=%t err=%v", ok, err)
	}
	if err := answer(t, r, "", "web", approvePlugin); err != nil {
		t.Fatal(err)
	}
	plain := call
	plain.SourceRequestID, plain.Key = "answer-web-"+approvePlugin, "bot/plain-1"
	if ok, err := r.service.ApprovePluginTool(ctx, plain, "Run notes_read with arguments {}?", `"fixture"`, checkGrant); ok || !errors.Is(err, errQuestionOpen) {
		t.Fatalf("plain reply: approved=%t err=%v", ok, err)
	}
}
