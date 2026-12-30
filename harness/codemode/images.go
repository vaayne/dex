package codemode

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
)

// GenerateImages is an opt-in ModelCall. Only IDs cross the trust boundary.
func GenerateImages(ctx context.Context, model, params ai.JSONObject, api durable.ToolExecutionAPI) (durable.ToolExecutionResult, error) {
	var empty durable.ToolExecutionResult
	provider, _ := model["provider"].(string)
	id, _ := model["id"].(string)
	if provider == "" || id == "" || len(model) != 2 {
		return empty, errors.New("expected only provider and id")
	}
	blocks, _ := params["input"].([]any)
	if len(params) != 1 || len(blocks) == 0 {
		return empty, errors.New("expected input blocks")
	}
	var texts []string
	in := durable.MediaInput{Operation: ai.ImageGeneration}
	for _, block := range blocks {
		b, _ := block.(map[string]any)
		switch b["type"] {
		case "text":
			text, ok := b["text"].(string)
			if !ok || len(b) != 2 {
				return empty, errors.New("invalid text block")
			}
			texts = append(texts, text)
		case "image":
			data, _ := b["data"].(string)
			if len(b) != 3 || b["mimeType"] != "image/png" || in.Data != nil || data == "" || len(data) > maxImageBlock {
				return empty, errors.New("expected one inline PNG within the script limit")
			}
			src, err := base64.StdEncoding.Strict().DecodeString(data)
			if err != nil || len(src) == 0 {
				return empty, errors.New("invalid base64 PNG")
			}
			in.Operation = ai.ImageEdit
			in.Data = src
		default:
			return empty, errors.New("expected text or PNG")
		}
	}
	in.Text = strings.Join(texts, "\n")
	if strings.TrimSpace(in.Text) == "" {
		return empty, errors.New("image prompt required")
	}
	result, err := api.Media(ctx, "generateImages", durable.ModelRef{Provider: provider, ModelID: id}, in)
	if err != nil {
		return empty, err
	}
	if base64.StdEncoding.EncodedLen(len(result.Image.Data)) > maxImageBlock {
		return empty, errors.New("PNG exceeds script output limit")
	}
	image := ai.JSONObject{"type": "image", "mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(result.Image.Data)}
	return durable.ToolExecutionResult{HasStructuredOutput: true, StructuredOutput: ai.JSONObject{"output": []any{image}, "provider": provider, "model": id, "stopReason": "stop"}}, nil
}

// Inline blocks also appear in nested receipts and sandbox replay. Raise this
// limit only when both support media references.
const maxImageBlock = 256 << 10

func journalArgs(call Call) []byte {
	if !call.Global || call.Name != "models.generateImages" {
		return call.Args
	}
	data, _ := json.Marshal(fmt.Sprintf("%x", sha256.Sum256(call.Args)))
	return data
}
