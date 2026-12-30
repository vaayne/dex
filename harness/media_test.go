package harness_test

import (
	"context"
	"errors"
	"testing"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

func TestMediaDisabled(t *testing.T) {
	h := taskDatabase(t.Context(), t, t.TempDir()+"/db", harness.CreateRegistry())
	_, err := h.Media(t.Context(), durable.ModelRef{Provider: "local", ModelID: "art"}, durable.MediaInput{Operation: ai.ImageGeneration, Text: "cat"})
	if !errors.Is(err, harness.ErrMediaDenied) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = h.Media(ctx, durable.ModelRef{}, durable.MediaInput{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
