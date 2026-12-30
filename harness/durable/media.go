package durable

import (
	"context"

	"github.com/vaayne/dex/harness/ai"
)

// MediaAPI scopes each step to the current task. Use a new step for a new logical round.
type MediaAPI interface {
	Media(context.Context, string, ModelRef, MediaInput) (MediaResult, error)
}

type MediaInput struct {
	Operation ai.Operation
	Text      string
	Data      []byte
	Voice     string
	Language  string
}

type MediaReceipt struct {
	TaskID TaskID `json:"taskId"`
	Key    string `json:"key"`
}

type MediaResult struct {
	Receipt    MediaReceipt `json:"-"`
	Image      ai.Image     `json:"image,omitzero"`
	Audio      ai.Audio     `json:"audio,omitzero"`
	Transcript string       `json:"transcript,omitzero"`
	Usage      *ai.Usage    `json:"usage,omitzero"`
}
