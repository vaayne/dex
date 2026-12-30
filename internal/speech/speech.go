// Package speech enforces channel consent and transcription budgets.
package speech

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/vaayne/dex/harness/ai"
)

type Options struct {
	Enabled            bool   `json:"enabled"`
	AllowSending       bool   `json:"allowSending"`
	Provider           string `json:"provider,omitempty"`
	Model              string `json:"model,omitempty"`
	Language           string `json:"language,omitempty"`
	TimeoutSeconds     int    `json:"timeoutSeconds,omitzero"`
	MaxBytes           int64  `json:"maxBytes,omitzero"`
	MaxDurationSeconds int    `json:"maxDurationSeconds,omitzero"`
}

func (s Options) Budgets() Options {
	if s.TimeoutSeconds == 0 {
		s.TimeoutSeconds = 30
	}
	if s.MaxBytes == 0 {
		s.MaxBytes = 20 << 20
	}
	if s.MaxDurationSeconds == 0 {
		s.MaxDurationSeconds = 300
	}
	return s
}

// Endpoint is resolved at the call boundary. The key is never part of saved channel options.
type Endpoint struct {
	URL    string
	APIKey string
}
type Resolve func(context.Context, string) (Endpoint, error)

var ErrOutcomeUnknown = ai.ErrAudioOutcomeUnknown

// Transcribe returns a transcript. It does not retry or choose another provider.
// Errors that match ErrOutcomeUnknown leave the remote result unknown; other errors are definite failures.
func Transcribe(ctx context.Context, endpoint Endpoint, options Options, name string, audio io.Reader) (string, error) {
	if !options.Enabled || !options.AllowSending {
		return "", errors.New("speech is off or sending consent is missing")
	}
	options = options.Budgets()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(options.TimeoutSeconds)*time.Second)
	defer cancel()
	p := ai.ProviderConfig{API: ai.APIOpenAICompletions, BaseURL: endpoint.URL, APIKey: endpoint.APIKey,
		ModelConfigs: map[string]ai.ModelConfig{options.Model: {Operation: ai.Transcription}}}
	return p.Transcribe(ctx, options.Model, ai.TranscriptionInput{Name: name, Audio: audio, Language: options.Language, MaxBytes: options.MaxBytes})
}
