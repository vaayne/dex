package ai

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

// Operation specifies the endpoint contract. The zero value selects chat.
type Operation string

const (
	Transcription   Operation = "transcription"
	SpeechSynthesis Operation = "speech"
)

// Modalities returns the input and output of a dedicated operation.
// Chat models declare their own modalities.
func (op Operation) Modalities() (input, output string) {
	switch op {
	case ImageGeneration:
		return "text", "image"
	case ImageEdit, ImageGenerationAndEdit:
		return "image", "image"
	case Transcription:
		return "audio", "text"
	case SpeechSynthesis:
		return "text", "audio"
	default:
		return "", ""
	}
}

// AudioModels returns detached operation declarations for one directory provider.
// Select only entries supported by the configured endpoint before using them in ModelConfigs.
func (c *Catalog) AudioModels(provider string) map[string]ModelConfig {
	return c.operationModels(provider, Transcription, SpeechSynthesis)
}

func (c *Catalog) operationModels(provider string, operations ...Operation) map[string]ModelConfig {
	out := make(map[string]ModelConfig)
	if snap := c.snapshot(); snap != nil {
		for _, m := range snap.models {
			if m.Provider == provider && slices.Contains(operations, m.Operation) {
				out[m.ModelID] = ModelConfig{Operation: m.Operation}
			}
		}
	}
	return out
}

type TranscriptionInput struct {
	Name, Language string
	Audio          io.Reader
	MaxBytes       int64 // Defaults to 20 MiB.
}

type Audio struct {
	Usage  *Usage `json:"-"`
	Format string
	Data   []byte
}

// ErrAudioOutcomeUnknown marks a call that may have reached the provider: a transport failure,
// a 5xx response or an incomplete response body. Callers must not send it again automatically.
var ErrAudioOutcomeUnknown = errors.New("speech provider outcome unknown")

func (p ProviderConfig) checkAudio(model string, op Operation) error {
	cfg := p.ModelConfigs[model]
	if !p.SupportsSpeech() || strings.TrimSpace(model) == "" || cfg.Operation != op {
		return errors.New("unsupported audio operation for provider or model")
	}
	if err := ValidateModelConfig(cfg); err != nil {
		return err
	}
	return p.validateMediaEndpoint()
}

func (p ProviderConfig) validateMediaEndpoint() error {
	if err := p.ValidateCredentials(); err != nil {
		return err
	}
	if err := ValidateBaseURL(p.BaseURL); err != nil {
		return err
	}
	base, _ := url.Parse(p.BaseURL)
	loopback := base.Hostname() == "localhost" || base.Hostname() == "127.0.0.1" || base.Hostname() == "::1"
	if base.Scheme != "https" && !loopback {
		return errors.New("media requires an explicit HTTPS provider endpoint or loopback HTTP")
	}
	return nil
}

// Transcribe sends one audio file to the explicitly configured model.
func (p ProviderConfig) Transcribe(ctx context.Context, model string, in TranscriptionInput) (string, error) {
	text, _, err := p.TranscribeWithUsage(ctx, model, in)
	return text, err
}

func (p ProviderConfig) TranscribeWithUsage(ctx context.Context, model string, in TranscriptionInput) (string, *Usage, error) {
	if err := p.checkAudio(model, Transcription); err != nil {
		return "", nil, err
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	if in.MaxBytes == 0 {
		in.MaxBytes = 20 << 20
	}
	if in.MaxBytes < 1 || in.Audio == nil || strings.TrimSpace(in.Name) == "" || strings.ContainsAny(in.Name, "\r\n") {
		return "", nil, errors.New("invalid speech input")
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", model); err != nil {
		return "", nil, err
	}
	if in.Language != "" {
		if err := form.WriteField("language", in.Language); err != nil {
			return "", nil, err
		}
	}
	part, err := form.CreateFormFile("file", in.Name)
	if err != nil {
		return "", nil, err
	}
	n, err := io.Copy(part, io.LimitReader(in.Audio, in.MaxBytes+1))
	if err != nil {
		return "", nil, err
	}
	if n == 0 {
		return "", nil, errors.New("empty speech input")
	}
	if n > in.MaxBytes {
		return "", nil, errors.New("speech input exceeds configured byte budget")
	}
	if err := form.Close(); err != nil {
		return "", nil, err
	}
	payload, err := p.postAudio(ctx, "transcriptions", form.FormDataContentType(), &body, min(in.MaxBytes, 65536))
	if err != nil {
		return "", reportedMediaUsage(payload), err
	}
	var result struct {
		Text string `json:"text"`
	}
	usage := reportedMediaUsage(payload)
	if err := json.Unmarshal(payload, &result); err != nil {
		return "", usage, errors.New("speech provider returned an invalid transcript")
	}
	result.Text = strings.TrimSpace(result.Text)
	if result.Text == "" {
		return "", usage, errors.New("speech provider returned an empty transcript")
	}
	return result.Text, usage, nil
}

// Synthesize requests PCM audio in a WAV container.
func (p ProviderConfig) Synthesize(ctx context.Context, model, text, voice string) (Audio, error) {
	if err := p.checkAudio(model, SpeechSynthesis); err != nil {
		return Audio{}, err
	}
	if strings.TrimSpace(text) == "" || strings.TrimSpace(voice) == "" || !utf8.ValidString(text) || utf8.RuneCountInString(text) > 4096 || len(voice) > 256 {
		return Audio{}, errors.New("invalid speech text or voice")
	}
	body, err := json.Marshal(map[string]string{"model": model, "input": text, "voice": voice, "response_format": "wav"})
	if err != nil {
		return Audio{}, errors.New("invalid speech request")
	}
	data, err := p.postAudio(ctx, "speech", "application/json", bytes.NewReader(body), 32<<20)
	if err != nil {
		return Audio{Usage: reportedMediaUsage(data)}, err
	}
	if !ValidWAV(data) {
		return Audio{}, errors.New("invalid or truncated WAV response")
	}
	return Audio{Format: "wav", Data: data}, nil
}

// ValidWAV checks the PCM container and sample boundaries.
func ValidWAV(b []byte) bool {
	le := binary.LittleEndian
	if len(b) < 12 || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" || int64(le.Uint32(b[4:])) != int64(len(b)-8) {
		return false
	}
	var align uint16
	var samples bool
	for b = b[12:]; len(b) > 0; {
		if len(b) < 8 {
			return false
		}
		n := int64(le.Uint32(b[4:]))
		next := 8 + n + n%2
		if next > int64(len(b)) {
			return false
		}
		switch string(b[:4]) {
		case "fmt ":
			if n < 16 || le.Uint16(b[8:]) != 1 || le.Uint16(b[10:]) == 0 || le.Uint32(b[12:]) == 0 {
				return false
			}
			align = le.Uint16(b[20:])
			if align == 0 || uint32(align)*8 != uint32(le.Uint16(b[10:]))*uint32(le.Uint16(b[22:])) {
				return false
			}
		case "data":
			if align == 0 || n == 0 || n%int64(align) != 0 {
				return false
			}
			samples = true
		}
		b = b[next:]
	}
	return samples
}

func (p ProviderConfig) postAudio(ctx context.Context, path, contentType string, body io.Reader, limit int64) ([]byte, error) {
	return p.postMedia(ctx, "audio/"+path, contentType, body, limit, ErrAudioOutcomeUnknown)
}

func (p ProviderConfig) postMedia(ctx context.Context, path, contentType string, body io.Reader, limit int64, unknown error) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(p.BaseURL, "/")+"/"+path, body)
	if err != nil {
		return nil, errors.New("media request is invalid")
	}
	req.Header.Set("Content-Type", contentType)
	if p.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.APIKey)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return nil, errors.Join(unknown, ctx.Err())
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		// Keep the HTTP error independent of the provider's error schema.
		const maxError = 64 << 10
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, maxError+1))
		if readErr != nil || len(raw) > maxError {
			raw = nil
		}
		if response.StatusCode >= http.StatusInternalServerError {
			return raw, fmt.Errorf("HTTP %d: %w", response.StatusCode, unknown)
		}
		return raw, fmt.Errorf("media provider rejected the request: HTTP %d; automatic retry is disabled", response.StatusCode)
	}

	payload, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("incomplete response: %w", unknown), ctx.Err())
	}
	if int64(len(payload)) > limit {
		return nil, errors.New("media response exceeds configured byte budget")
	}
	return payload, nil
}
