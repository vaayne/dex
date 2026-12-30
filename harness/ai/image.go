package ai

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"image/png"
	"mime/multipart"
	"net/textproto"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	ImageGeneration        Operation = "image-generation"
	ImageEdit              Operation = "image-edit"
	ImageGenerationAndEdit Operation = "image-generation-and-edit"
	maxImageBytes                    = 16 << 20
)

// ImageModels returns dedicated models. Confirm endpoint support before enabling them.
func (c *Catalog) ImageModels(provider string) map[string]ModelConfig {
	return c.operationModels(provider, ImageGeneration, ImageEdit, ImageGenerationAndEdit)
}

func hasPNG(modalities []string) bool {
	return slices.Contains(modalities, "image") || slices.Contains(modalities, "image/png")
}

type Image struct {
	Usage  *Usage `json:"-"`
	Format string
	Data   []byte
}

var ErrImageOutcomeUnknown = errors.New("image provider outcome unknown")

func (p ProviderConfig) checkImage(model, prompt string, op Operation) error {
	if strings.TrimSpace(prompt) == "" || !utf8.ValidString(prompt) || utf8.RuneCountInString(prompt) > 32000 {
		return errors.New("invalid image prompt")
	}
	return p.ValidateMediaModel(model, op)
}

// ValidateMediaModel checks a configured operation without a network request.
func (p ProviderConfig) ValidateMediaModel(model string, op Operation) error {
	if op == Transcription || op == SpeechSynthesis {
		return p.checkAudio(model, op)
	}
	if op != ImageGeneration && op != ImageEdit {
		return errors.New("unsupported media operation")
	}
	cfg := p.ModelConfigs[model]
	if !p.supportsOpenAIMedia() || strings.TrimSpace(model) == "" || !utf8.ValidString(model) || (cfg.Operation != op && cfg.Operation != ImageGenerationAndEdit) {
		return errors.New("unsupported image operation for provider or model")
	}
	if err := ValidateModelConfig(cfg); err != nil {
		return err
	}
	return p.validateMediaEndpoint()
}

// GenerateImage requests one PNG from the selected model.
func (p ProviderConfig) GenerateImage(ctx context.Context, model, prompt string) (Image, error) {
	if err := p.checkImage(model, prompt, ImageGeneration); err != nil {
		return Image{}, err
	}
	body, err := json.Marshal(map[string]string{"model": model, "prompt": prompt})
	if err != nil {
		return Image{}, err
	}
	return p.requestImage(ctx, "generations", "application/json", bytes.NewBuffer(body))
}

// EditImage sends one PNG and a prompt to the selected model.
func (p ProviderConfig) EditImage(ctx context.Context, model, prompt string, src []byte) (Image, error) {
	if err := p.checkImage(model, prompt, ImageEdit); err != nil {
		return Image{}, err
	}
	if err := ctx.Err(); err != nil {
		return Image{}, err
	}
	if err := validatePNG(src); err != nil {
		return Image{}, err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", model); err != nil {
		return Image{}, err
	}
	if err := form.WriteField("prompt", prompt); err != nil {
		return Image{}, err
	}
	part, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image"; filename="image.png"`}, "Content-Type": {"image/png"}})
	if err != nil {
		return Image{}, err
	}
	if _, err = part.Write(src); err != nil {
		return Image{}, err
	}
	if err = form.Close(); err != nil {
		return Image{}, err
	}
	return p.requestImage(ctx, "edits", form.FormDataContentType(), &body)
}

func (p ProviderConfig) requestImage(ctx context.Context, path, contentType string, body *bytes.Buffer) (Image, error) {
	raw, err := p.postMedia(ctx, "images/"+path, contentType, body, 24<<20, ErrImageOutcomeUnknown)
	if err != nil {
		return Image{Usage: reportedMediaUsage(raw)}, err
	}
	var reply struct {
		Data [1]struct {
			Bytes []byte `json:"b64_json"`
			URL   string `json:"url"`
		} `json:"data"`
	}
	out := Image{Usage: reportedMediaUsage(raw)}
	if json.Unmarshal(raw, &reply) != nil {
		return out, errors.New("invalid image response: expected one base64 image")
	}
	item := reply.Data[0]
	if len(item.Bytes) == 0 && item.URL != "" {
		return out, errors.New("URL-only image response is unsupported")
	}
	if err := validatePNG(item.Bytes); err != nil {
		return out, err
	}
	out.Format, out.Data = "png", item.Bytes
	return out, nil
}

func validatePNG(data []byte) error {
	if len(data) == 0 || len(data) > maxImageBytes {
		return errors.New("expected a nonempty PNG up to 16 MiB")
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 4096 || cfg.Height > 4096 {
		return errors.New("invalid PNG or dimensions exceed 4096 pixels")
	}
	r := bytes.NewReader(data)
	if _, err := png.Decode(r); err != nil || r.Len() != 0 {
		return errors.New("corrupt PNG data")
	}
	return nil
}
